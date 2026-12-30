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
// that what the user sets in between stays. What is missing of a show is searched for once, as it comes onto the
// watchlist. Files are never touched.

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
	searched := false // one show at a time, as each can take many searches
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
			did, err := s.startFollowing(ctx, key, d, !searched || s.dry(ctx))
			if searched = searched || did; err != nil {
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

// startFollowing has an app go on with a title, and get what is missing of it. It reports whether that takes
// searches, for which a title waits its turn unless it may search.
func (s *Supervisor) startFollowing(ctx context.Context, key string, d download, may bool) (searched bool, err error) {
	f := store.Follow{Kind: d.kind, ID: d.id, At: s.now()}
	reason := "on the watchlist, and " + appName(d.kind) + " looks after it already"
	var do func() error
	switch {
	case !d.monitored && !d.files: // it was deleted, or never wanted
		return false, nil
	case d.kind == kindFilm && d.monitored:
	case d.kind == kindFilm:
		reason = "on the watchlist; Radarr gets a better copy if its profile takes one"
		do = func() error { return s.radarr.Monitor(ctx, d.id) }
	default:
		p, err := s.planFollowing(ctx, d)
		if err != nil {
			return false, err
		}
		if !p.changes && len(p.seasons) == 0 {
			break
		}
		if searched = len(p.seasons) > 0; searched && !may {
			return false, nil
		}
		reason, f.Asked = p.reason(), p.asked
		do = func() error {
			if err := s.sonarr.Monitor(ctx, d.id, p.Monitoring); err != nil {
				return err
			}
			for _, n := range p.seasons {
				if err := s.sonarr.StartSeasonSearch(ctx, d.id, n); err != nil {
					return err
				}
			}
			return nil
		}
	}
	if err := s.act(ctx, "follow", d.kind, d.Title, reason, do); err != nil {
		return searched, err
	}
	return searched, s.store.SetFollow(ctx, key, f)
}

// followPlan is what following a show changes in Sonarr.
type followPlan struct {
	arr.Monitoring
	changes bool
	seasons []int // those with missing episodes to search for
	missing int   // how many episodes that is
	asked   []int // those of them that Sonarr didn't look for before
	gone    int   // how many are missing that the user doesn't want back
}

func (p followPlan) reason() string {
	out := "on the watchlist; Sonarr gets new episodes"
	if p.missing > 0 {
		out += " and the " + countOf(p.missing, "missing episode")
	}
	if p.gone > 0 {
		out += ", but not the " + countOf(p.gone, "episode") + " you deleted or watched"
	}
	return out
}

// planFollowing has Sonarr get what isn't out yet and what is missing, except for what the user deleted or
// has watched. What there is stays as it was.
func (s *Supervisor) planFollowing(ctx context.Context, d download) (followPlan, error) {
	p := followPlan{Monitoring: arr.Monitoring{New: true, Seasons: map[int]bool{}}, changes: !d.monitored || d.show.NewItems == "none"}
	episodes, err := s.sonarr.Episodes(ctx, d.id)
	if err != nil {
		return p, err
	}
	// A preview goes by what was really watched.
	had, err := s.had(context.WithValue(ctx, previewKey{}, false), d.id)
	if err != nil {
		return p, err
	}
	last := 0
	for _, e := range episodes {
		last = max(last, e.Season)
	}
	for _, e := range slices.SortedFunc(slices.Values(episodes), inOrder) {
		on, wanted := e.Season != 0, d.monitored && e.Monitored
		switch {
		case e.HasFile:
			on = e.Monitored // off when the user picked its copy
		case !on || !s.isOut(e):
		case had[e.ID] && !wanted:
			on = false
			p.gone++
		default:
			p.missing++
			if !slices.Contains(p.seasons, e.Season) {
				p.seasons = append(p.seasons, e.Season)
			}
			if !wanted {
				p.asked = append(p.asked, e.ID)
			}
		}
		if on {
			p.On = append(p.On, e.ID)
		} else {
			p.Off = append(p.Off, e.ID)
		}
		p.changes = p.changes || on && !e.Monitored
		if e.Season != 0 {
			p.Seasons[e.Season] = p.Seasons[e.Season] || e.Season == last || on && !e.HasFile
		}
	}
	return p, nil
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
		if err := s.stopFollowing(ctx, d, f, "no longer on the watchlist; files kept"); err != nil {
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
// What following it asked for ends with it.
func (s *Supervisor) stopFollowing(ctx context.Context, d download, f store.Follow, reason string) error {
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
		missing := e.Season != 0 && e.Monitored && d.monitored && !e.HasFile && s.isOut(e) && !slices.Contains(f.Asked, e.ID)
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
	if err := s.stopFollowing(ctx, d, *f, "you asked to; files kept"); err != nil || s.dry(ctx) {
		return err
	}
	f.Stopped = true // the next pass forgets it when it isn't on the watchlist
	return s.store.SetFollow(ctx, s.key(ctx, kind, id), *f)
}

func appName(kind string) string {
	return map[string]string{kindFilm: "Radarr", kindShow: "Sonarr"}[kind]
}
