package supervisor

import (
	"context"
	"errors"
	"slices"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Radarr and Sonarr go on with a download for as long as it's on the watchlist: with new episodes, and with
// better copies if its profile takes those. Only coming onto the watchlist and leaving it change anything, so
// that what the user sets in between stays. Files are never touched.

// ErrNotFollowed means that a title isn't one to stop following.
var ErrNotFollowed = errors.New("the title isn't followed")

type previewKey struct{}

// following returns the context for what is done to follow a title, which a preview is a dry run of.
func (s *Supervisor) following(ctx context.Context, kind string, d arr.Details) context.Context {
	return context.WithValue(s.forTitle(ctx, kind, d), previewKey{}, s.cfg.Watchlist.Follow == config.FollowPreview)
}

// download is a title that its app looks after.
type download struct {
	arr.Details
	kind      string
	id        int
	monitored bool
	files     bool
	show      arr.Series
}

func (l *library) downloads() []download {
	var out []download
	for _, m := range l.movies {
		if !managed(m.Tags, l.forMovies.Tag) {
			out = append(out, download{Details: m.Details, kind: kindFilm, id: m.ID, monitored: m.Monitored, files: m.HasFile})
		}
	}
	for _, sh := range l.series {
		if !managed(sh.Tags, l.forTV.Tag) {
			out = append(out, download{Details: sh.Details, kind: kindShow, id: sh.ID, monitored: sh.Monitored, files: sh.Statistics.Files > 0, show: sh})
		}
	}
	return out
}

// followWatchlist starts and stops following downloads, by what is on the watchlist.
func (s *Supervisor) followWatchlist(ctx context.Context, titles []title, lib *library) error {
	if s.cfg.Watchlist.Follow == config.FollowOff {
		return nil
	}
	follows, err := s.store.Follows(ctx)
	if err != nil {
		return err
	}
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return err
	}
	wanted, unknown := map[titleKey]bool{}, len(titles) == 0
	for _, t := range titles {
		kind := kindFilm
		if t.Type == plex.Show {
			kind = kindShow
		}
		wanted[titleKey{kind, t.id}] = true
		unknown = unknown || t.id == 0
	}
	there := map[titleKey]bool{}
	var left []download
	for _, d := range lib.downloads() {
		there[titleKey{d.kind, d.id}] = true
		real := s.key(s.forTitle(ctx, d.kind, d.Details), d.kind, d.id)
		if _, moving := keeps[real]; moving || follows[real].Picked {
			continue
		}
		if off, err := s.turningOff(s.forTitle(ctx, d.kind, d.Details), d.kind, d.id); err != nil || off {
			continue
		}
		ctx := s.following(ctx, d.kind, d.Details)
		key := s.key(ctx, d.kind, d.id)
		f, known := follows[key]
		id := appID(d.kind, d.Details)
		on := id != 0 && wanted[titleKey{d.kind, id}]
		switch {
		case on && !known:
			if err := s.startFollowing(ctx, key, d); err != nil {
				s.log.Error("could not follow a title, trying again later", "title", d.Title, "err", err)
			}
		case on && f.Finished:
			f.Finished = false
			err = s.store.SetFollow(ctx, key, f)
		case !on && f.Stopped:
			err = s.store.DropFollow(ctx, key)
		case !on && known && !f.Finished:
			left = append(left, d)
		}
		if err != nil {
			return err
		}
	}
	for key, f := range follows {
		since, missed := s.unfollowed[key]
		switch {
		case there[titleKey{f.Kind, f.ID}]:
			delete(s.unfollowed, key)
		case !missed:
			s.unfollowed[key] = s.now()
		case s.now().Sub(since) >= offFor:
			delete(s.unfollowed, key)
			if err := s.store.DropFollow(ctx, key); err != nil {
				return err
			}
		}
	}
	if len(left) == 0 {
		return nil
	}
	if unknown || len(left) > maxRemovals {
		s.log.Warn("not stopping to follow anything: the watchlist is suspiciously short, or has a title without an ID", "watchlist", len(titles), "left", len(left))
		return nil
	}
	return s.leftWatchlist(ctx, left, follows)
}

// startFollowing has an app go on with a title from now on. What was missing before stays so.
func (s *Supervisor) startFollowing(ctx context.Context, key string, d download) error {
	reason := "on the watchlist, and " + appName(d.kind) + " looks after it already"
	var do func() error
	switch {
	case d.monitored && d.kind == kindFilm:
	case d.monitored:
		// Sonarr can look after a show and still have the episodes to come turned off.
		episodes, err := s.sonarr.Episodes(ctx, d.id)
		if err != nil {
			return err
		}
		if d.show.NewItems != "none" && !slices.ContainsFunc(episodes, func(e arr.Episode) bool {
			return e.Season != 0 && !e.HasFile && !e.Monitored && !s.isOut(e)
		}) {
			break
		}
		m, _ := s.fromNowOn(episodes, true)
		reason = "on the watchlist; Sonarr gets new episodes, which were turned off"
		do = func() error { return s.sonarr.Monitor(ctx, d.id, m) }
	case !d.files: // it was deleted, or never wanted
		return nil
	case d.kind == kindFilm:
		reason = "on the watchlist; Radarr gets a better copy if its profile takes one"
		do = func() error { return s.radarr.Monitor(ctx, d.id) }
	default:
		episodes, err := s.sonarr.Episodes(ctx, d.id)
		if err != nil {
			return err
		}
		m, gaps := s.fromNowOn(episodes, false)
		reason = "on the watchlist; Sonarr gets new episodes"
		if gaps > 0 {
			reason += ", but not the " + countOf(gaps, "episode") + " missing from before"
		}
		do = func() error { return s.sonarr.Monitor(ctx, d.id, m) }
	}
	if err := s.act(ctx, "follow", d.kind, d.Title, reason, do); err != nil {
		return err
	}
	return s.store.SetFollow(ctx, key, store.Follow{Kind: d.kind, ID: d.id, At: s.now()})
}

// fromNowOn has Sonarr get what isn't out yet, and leaves what there is as it was. gaps is how many are out
// and not there. asked keeps those of them that Sonarr looks for.
func (s *Supervisor) fromNowOn(episodes []arr.Episode, asked bool) (m arr.Monitoring, gaps int) {
	m = arr.Monitoring{New: true, Seasons: map[int]bool{}}
	last := 0
	for _, e := range episodes {
		last = max(last, e.Season)
	}
	for _, e := range episodes {
		on := e.Season != 0 && (!s.isOut(e) || asked && e.Monitored)
		if e.HasFile {
			on = e.Monitored // off when the user picked its copy
		} else if e.Season != 0 && !on {
			gaps++
		}
		if on {
			m.On = append(m.On, e.ID)
		} else {
			m.Off = append(m.Off, e.ID)
		}
		if e.Season != 0 {
			m.Seasons[e.Season] = e.Season == last || m.Seasons[e.Season] || !s.isOut(e) && !e.HasFile || asked && on
		}
	}
	return m, gaps
}

// leftWatchlist stops following titles, but not a show that the user has seen all of: Plex can take that off
// the watchlist by itself, and they'd miss its next season.
func (s *Supervisor) leftWatchlist(ctx context.Context, left []download, follows map[string]store.Follow) error {
	seen, err := s.seenInPlex(ctx)
	if err != nil {
		s.log.Warn("not stopping to follow shows: could not read what you watched from Plex", "err", err)
	}
	for _, d := range left {
		ctx := s.following(ctx, d.kind, d.Details)
		key := s.key(ctx, d.kind, d.id)
		f := follows[key]
		if d.kind == kindShow && (d.monitored || s.dry(ctx)) {
			if err != nil {
				continue // the next pass asks again
			}
			if seen[d.TVDB] {
				f.Finished = true
				if err := s.act(ctx, "go on following", d.kind, d.Title, "it left the watchlist, but you've seen all of it", nil); err != nil {
					return err
				}
				if err := s.store.SetFollow(ctx, key, f); err != nil {
					return err
				}
				continue
			}
		}
		if d.kind == kindFilm && !d.files && d.monitored {
			continue // the user asked for it, so only once it's here
		}
		if err := s.stopFollowing(ctx, d, "no longer on the watchlist; files kept"); err != nil {
			s.log.Error("could not stop following a title, trying again later", "title", d.Title, "err", err)
			continue
		}
		if err := s.store.DropFollow(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// stopFollowing has an app get nothing more of a title, except for what the user asked for that isn't here yet.
func (s *Supervisor) stopFollowing(ctx context.Context, d download, reason string) error {
	if !d.monitored && !s.dry(ctx) {
		return nil
	}
	if d.kind == kindFilm {
		return s.act(ctx, "stop following", d.kind, d.Title, reason, func() error { return s.radarr.Unmonitor(ctx, []int{d.id}) })
	}
	episodes, err := s.sonarr.Episodes(ctx, d.id)
	if err != nil {
		return err
	}
	m, asked := arr.Monitoring{Seasons: map[int]bool{}}, 0
	for _, e := range episodes {
		missing := e.Season != 0 && e.Monitored && d.monitored && !e.HasFile && s.isOut(e)
		if missing {
			asked++
		}
		if missing || e.HasFile && e.Monitored {
			m.On = append(m.On, e.ID)
		} else {
			m.Off = append(m.Off, e.ID)
		}
		if e.Season != 0 {
			m.Seasons[e.Season] = false
		}
	}
	if asked == 0 {
		// The episodes keep what they say, for when it's followed again.
		return s.act(ctx, "stop following", d.kind, d.Title, reason, func() error { return s.sonarr.Unmonitor(ctx, []int{d.id}) })
	}
	reason += "; Sonarr still looks for " + countOf(asked, "episode") + " that you asked for"
	return s.act(ctx, "stop following", d.kind, d.Title, reason, func() error { return s.sonarr.Monitor(ctx, d.id, m) })
}

// seenInPlex returns whether each show on the server was watched to the end, by its TVDB ID.
func (s *Supervisor) seenInPlex(ctx context.Context) (map[int]bool, error) {
	out := map[int]bool{}
	if s.cfg.Plex.URL == "" {
		return out, nil
	}
	server := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token)
	libraries, err := server.Libraries(ctx)
	if err != nil {
		return nil, err
	}
	for _, l := range libraries {
		if l.Type != plex.Show {
			continue
		}
		held, err := server.Contents(ctx, l)
		if err != nil {
			return nil, err
		}
		for _, h := range held {
			// It can be in two libraries, of which the user only watches one.
			if _, tvdb := h.IDs(); tvdb != 0 {
				out[tvdb] = out[tvdb] || h.Episodes > 0 && h.Viewed >= h.Episodes
			}
		}
	}
	return out, nil
}

// followed returns how a download is followed, or nil when it isn't.
func (s *Supervisor) followed(ctx context.Context, kind string, id int, d arr.Details) (*store.Follow, error) {
	if s.cfg.Watchlist.Follow != config.FollowOn {
		return nil, nil
	}
	return s.followRecord(ctx, kind, id, d)
}

// followRecord is followed, but also for what a preview would follow.
func (s *Supervisor) followRecord(ctx context.Context, kind string, id int, d arr.Details) (*store.Follow, error) {
	follows, err := s.store.Follows(ctx)
	f, ok := follows[s.key(s.following(ctx, kind, d), kind, id)]
	if err != nil || !ok || f.Picked || f.Stopped {
		return nil, err
	}
	return &f, nil
}

// StopFollowing ends it for a title at the user's request, until it's put on the watchlist again.
func (s *Supervisor) StopFollowing(ctx context.Context, kind string, id int) error {
	if s.client(kind) == nil {
		return ErrUnknownTitle
	}
	lib, err := s.library(ctx, nil)
	if err != nil {
		return err
	}
	all := lib.downloads()
	i := slices.IndexFunc(all, func(d download) bool { return d.kind == kind && d.id == id })
	if i < 0 {
		return ErrUnknownTitle
	}
	d := all[i]
	if ctx, err = s.picked(ctx, kind, d.Details); err != nil {
		return err
	}
	f, err := s.followed(ctx, kind, id, d.Details)
	if err != nil {
		return err
	}
	if f == nil {
		return ErrNotFollowed
	}
	if err := s.stopFollowing(ctx, d, "you asked to; files kept"); err != nil || s.dry(ctx) {
		return err
	}
	f.Stopped = true // the next pass forgets it when it isn't on the watchlist
	return s.store.SetFollow(ctx, s.key(ctx, kind, id), *f)
}

func appName(kind string) string {
	return map[string]string{kindFilm: "Radarr", kindShow: "Sonarr"}[kind]
}
