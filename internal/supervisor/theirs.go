package supervisor

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// What differs for a title that its app looks after: its downloads can be in a client of their own, and the
// app picks its releases by itself, so it has to be told to leave alone what the user picked.

type theirsKey struct{}

// forTheirs returns the context for what is done about a title that its app looks after.
func forTheirs(ctx context.Context, theirs bool) context.Context {
	return context.WithValue(ctx, theirsKey{}, theirs)
}

func isTheirs(ctx context.Context) bool {
	theirs, _ := ctx.Value(theirsKey{}).(bool)
	return theirs
}

// torrentsOf returns the client that has the downloads of the title that ctx is for, or nil.
func (s *Supervisor) torrentsOf(ctx context.Context) *qbit.Client {
	if isTheirs(ctx) {
		return s.keepsFrom
	}
	return s.torrents
}

// newKey and hadKey are where it's noted when a torrent was grabbed, by whether the client had it before. Two
// clients can have the same torrent.
func (s *Supervisor) newKey(ctx context.Context, hash string) string {
	return "torrent/new/" + s.inClient(ctx) + strings.ToLower(hash)
}

func (s *Supervisor) hadKey(ctx context.Context, hash string) string {
	return "torrent/had/" + s.inClient(ctx) + strings.ToLower(hash)
}

func (s *Supervisor) inClient(ctx context.Context) string {
	if isTheirs(ctx) && s.keepsFrom != s.torrents {
		return "permanent/"
	}
	return ""
}

// inTheirClient returns whether the client of a title that its app looks after has a torrent, so that it can go.
func (s *Supervisor) inTheirClient(ctx context.Context) func(hash string) bool {
	if !isTheirs(ctx) {
		return func(string) bool { return true }
	}
	var hashes []string
	if client := s.torrentsOf(ctx); client != nil {
		var err error
		if hashes, err = client.Hashes(ctx); err != nil {
			s.log.Warn("could not see what the client of your downloads has", "err", err)
		}
	}
	return func(hash string) bool {
		return slices.ContainsFunc(hashes, func(h string) bool { return strings.EqualFold(h, hash) })
	}
}

// broughtAt returns when a torrent was added for a title, or the zero time when the client had it before or
// nobody knows. An app also says what it grabbed by itself.
func (s *Supervisor) broughtAt(ctx context.Context, past arr.Past, hash string) (time.Time, error) {
	at, err := s.store.LastSearch(ctx, s.newKey(ctx, hash))
	if err != nil || !at.IsZero() || !isTheirs(ctx) {
		return at, err
	}
	if had, err := s.store.LastSearch(ctx, s.hadKey(ctx, hash)); err != nil || !had.IsZero() {
		return time.Time{}, err
	}
	return past.GrabbedAt(hash), nil
}

// leaveAlone has an app keep the copy that the user picked, which it may think less of than of another.
func (m *mover) leaveAlone(ctx context.Context, u store.Moving) error {
	if m.swap.Kind == kindFilm {
		// Or being on the watchlist would undo it.
		if err := m.store.SetFollow(ctx, m.Supervisor.key(ctx, kindFilm, m.swap.ID), store.Follow{Kind: kindFilm, ID: m.swap.ID, Picked: true}); err != nil {
			return err
		}
		return m.radarr.Unmonitor(ctx, []int{m.swap.ID})
	}
	return m.sonarr.MonitorEpisodes(ctx, []int{u.Episode}, false)
}

// ErrNoRoom means that there isn't enough free space for another copy.
var ErrNoRoom = errors.New("not enough free space")

// fits reports whether the disk that a title is on has room for another copy beside the old one.
func (s *Supervisor) fits(ctx context.Context, kind, folder string, size int64) (bool, error) {
	roots, err := s.client(kind).RootFolders(ctx)
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(roots, func(r arr.RootFolder) bool {
		in, ok := strings.CutPrefix(folder, strings.TrimRight(r.Path, `/\`))
		return ok && in != "" && strings.ContainsRune(`/\`, rune(in[0]))
	})
	return i < 0 || roots[i].FreeSpace == nil || *roots[i].FreeSpace > size, nil
}

// getMissing has an app find what the user deleted of a title that it looks after, and what else it is set to
// download.
func (s *Supervisor) getMissing(ctx context.Context, kind string, id int) error {
	of, err := s.subject(ctx, kind, id)
	if err != nil {
		return err
	}
	if ctx, err = s.picked(ctx, kind, of.Details); err != nil {
		return err
	}
	if kind == kindFilm {
		if of.hasFile {
			return ErrNothingToGet
		}
		return s.act(ctx, "get again", kind, of.Title, "you asked for it", func() error { return s.radarr.GetBest(ctx, id) })
	}
	shows, err := s.sonarr.Series(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == id })
	if i < 0 {
		return ErrUnknownTitle
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		return err
	}
	missing, err := s.missing(ctx, shows[i], episodes)
	if err != nil {
		return err
	}
	if len(missing) == 0 {
		return ErrNothingToGet
	}
	return s.act(ctx, "get again", kind, of.Title, "you asked for "+countOf(len(missing), "episode"), func() error {
		return s.fetchEpisodes(ctx, shows[i], episodes, missing)
	})
}

// missing returns the episodes of a show that is looked after which are out and not there: those that it once
// had, and those that Sonarr is set to download.
func (s *Supervisor) missing(ctx context.Context, sh arr.Series, episodes []arr.Episode) ([]int, error) {
	had, err := s.sonarr.EpisodesThatHadFiles(ctx, sh.ID, time.Time{})
	if err != nil {
		return nil, err
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range episodes {
		if _, ok := had[e.ID]; e.Season != 0 && !e.HasFile && !queued.Has(e.ID) && s.isOut(e) && (ok || e.Monitored && sh.Monitored) {
			out = append(out, e.ID)
		}
	}
	return out, nil
}

// fetchEpisodes has Sonarr download some episodes, and leaves the rest of the show as it was.
func (s *Supervisor) fetchEpisodes(ctx context.Context, sh arr.Series, episodes []arr.Episode, ids []int) error {
	if !sh.Monitored {
		// The episodes of a show that is off can still be on, and would all come along.
		m := arr.Monitoring{On: ids, Seasons: map[int]bool{}}
		for _, e := range episodes {
			m.Seasons[e.Season] = false
			if !slices.Contains(ids, e.ID) {
				m.Off = append(m.Off, e.ID)
			}
		}
		if err := s.sonarr.Monitor(ctx, sh.ID, m); err != nil {
			return err
		}
	} else if err := s.sonarr.MonitorEpisodes(ctx, ids, true); err != nil {
		return err
	}
	return s.searchByApp(ctx, sh.ID, episodes, ids)
}

// searchByApp has Sonarr look for some episodes. It only takes a pack when it's asked for the season, which it
// then looks for better copies of too, so not for one that has a copy that the user picked.
func (s *Supervisor) searchByApp(ctx context.Context, series int, episodes []arr.Episode, ids []int) error {
	want, picked := map[int][]int{}, map[int]bool{}
	for _, e := range slices.SortedFunc(slices.Values(episodes), inOrder) {
		if slices.Contains(ids, e.ID) {
			want[e.Season] = append(want[e.Season], e.ID)
		} else if e.HasFile && !e.Monitored {
			picked[e.Season] = true
		}
	}
	var single []int
	for _, season := range slices.Sorted(maps.Keys(want)) {
		if len(want[season]) == 1 || picked[season] {
			single = append(single, want[season]...)
		} else if err := s.sonarr.StartSeasonSearch(ctx, series, season); err != nil {
			return err
		}
	}
	if len(single) == 0 {
		return nil
	}
	return s.sonarr.StartEpisodeSearch(ctx, single)
}

// findAgainByApp has the app look for what a swap left without a copy.
func (m *mover) findAgainByApp(ctx context.Context, units []store.Moving) error {
	if len(units) == 0 {
		return nil
	}
	if m.swap.Kind == kindFilm {
		return m.radarr.GetBest(ctx, m.swap.ID)
	}
	var ids []int
	for _, u := range units {
		ids = append(ids, u.Episode)
	}
	if err := m.sonarr.MonitorEpisodes(ctx, ids, true); err != nil {
		return err
	}
	episodes, err := m.sonarr.Episodes(ctx, m.swap.ID)
	if err != nil {
		return err
	}
	return m.searchByApp(ctx, m.swap.ID, episodes, ids)
}
