package supervisor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// KeptTitle is a title of the user's that Radarr or Sonarr looks after, and not supervisarr.
type KeptTitle struct {
	Kind  string
	ID    int
	Title string
	Added time.Time
	// State is Ready with a file, Coming with a download, Unaired before it's out, and Looking otherwise.
	State State
	// Next is when a movie comes out or the next episode airs, or nil.
	Next *time.Time
	// Missing is how many episodes a show lacks of those that Sonarr is to have.
	Missing int
	Keeping bool // the user asked to keep it, and nothing has been downloaded for good yet
	Idle    bool // its app doesn't look for it
}

// noteWatchlist remembers what is on the watchlist, by the IDs that TMDB and TVDB have it under.
func (s *Supervisor) noteWatchlist(titles []title) {
	on := map[titleKey]bool{}
	for _, t := range titles {
		kind := kindFilm
		if t.Type == plex.Show {
			kind = kindShow
		}
		if t.id != 0 {
			on[titleKey{kind, t.id}] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watchlist = on
}

// KeptTitles returns the titles on the watchlist, or that the user asked to keep, that aren't
// supervisarr's. Until the first pass has read the watchlist it knows only the second. It may return
// some along with an error, as when only one of the apps answers.
func (s *Supervisor) KeptTitles(ctx context.Context) ([]KeptTitle, error) {
	s.mu.Lock()
	on := s.watchlist
	s.mu.Unlock()
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return nil, err
	}
	decisions, err := s.Decisions(ctx, recentDecisions)
	if err != nil {
		return nil, err
	}
	picks, err := s.picks(ctx)
	if err != nil {
		return nil, err
	}
	asked := map[about]bool{}
	for _, d := range decisions {
		if d.Action == "keep" && !d.DryRun {
			asked[about{d.Kind, d.Title}] = true
		}
	}
	// wanted reports whether a title is one of the user's, and isn't supervisarr's.
	wanted := func(kind string, d arr.Details, ours bool) bool {
		known := d.TMDB
		if kind == kindShow {
			known = d.TVDB
		}
		if _, ok := picks[titleKey{kind, known}]; ok {
			return false // only a suggestion so far
		}
		return !ours && (on[titleKey{kind, known}] || asked[about{kind, d.Title}])
	}
	var out []KeptTitle
	var errs []error
	if s.radarr != nil {
		films, err := s.keptFilms(ctx, wanted, keeps)
		if err != nil {
			errs = append(errs, fmt.Errorf("radarr: %w", err))
		}
		out = append(out, films...)
	}
	if s.sonarr != nil {
		shows, err := s.keptShows(ctx, wanted, keeps)
		if err != nil {
			errs = append(errs, fmt.Errorf("sonarr: %w", err))
		}
		out = append(out, shows...)
	}
	slices.SortStableFunc(out, func(a, b KeptTitle) int { return b.Added.Compare(a.Added) })
	return out, errors.Join(errs...)
}

type wants func(kind string, d arr.Details, ours bool) bool

func (s *Supervisor) keptFilms(ctx context.Context, wanted wants, keeps map[string]store.Keep) ([]KeptTitle, error) {
	tag, err := s.radarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return nil, err
	}
	movies, err := s.radarr.Movies(ctx)
	if err != nil {
		return nil, err
	}
	movies = slices.DeleteFunc(movies, func(m arr.Movie) bool {
		return !wanted(kindFilm, m.Details, managed(m.Tags, tag))
	})
	var queued arr.Queue
	if slices.ContainsFunc(movies, func(m arr.Movie) bool { return !m.HasFile }) {
		if queued, err = s.radarr.QueuedMovies(ctx); err != nil {
			return nil, err
		}
	}
	var out []KeptTitle
	for _, m := range movies {
		t := KeptTitle{Kind: kindFilm, ID: m.ID, Title: m.Title, Added: m.Added, State: Looking, Idle: !m.Monitored}
		// Until it's handed over, any file is its stream.
		_, t.Keeping = keeps[s.key(s.forTitle(ctx, kindFilm, m.Details), kindFilm, m.ID)]
		switch {
		case m.HasFile:
			t.State = Ready
		case queued.Has(m.ID):
			t.State = Coming
		case !m.IsAvailable:
			t.State = Unaired
			if u := s.release(m); u != nil {
				t.Next = &u.At
			}
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *Supervisor) keptShows(ctx context.Context, wanted wants, keeps map[string]store.Keep) ([]KeptTitle, error) {
	tag, err := s.sonarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return nil, err
	}
	shows, err := s.sonarr.Series(ctx)
	if err != nil {
		return nil, err
	}
	shows = slices.DeleteFunc(shows, func(sh arr.Series) bool {
		return !wanted(kindShow, sh.Details, managed(sh.Tags, tag))
	})
	missing := func(sh arr.Series) int { return max(sh.Statistics.Wanted-sh.Statistics.Files, 0) }
	coming := map[int]bool{}
	if slices.ContainsFunc(shows, func(sh arr.Series) bool { return missing(sh) > 0 }) {
		queued, err := s.sonarr.QueuedEpisodes(ctx)
		if err != nil {
			return nil, err
		}
		for _, d := range queued {
			coming[d.Series] = true
		}
	}
	var out []KeptTitle
	for _, sh := range shows {
		t := KeptTitle{Kind: kindShow, ID: sh.ID, Title: sh.Title, Added: sh.Added, State: Unaired, Missing: missing(sh), Idle: !sh.Monitored}
		_, t.Keeping = keeps[s.key(s.forTitle(ctx, kindShow, sh.Details), kindShow, sh.ID)]
		if at := sh.NextAiring; at != nil && at.After(s.now()) {
			t.Next = at
		}
		switch {
		case coming[sh.ID]:
			t.State = Coming
		case sh.Statistics.Files > 0:
			t.State = Ready
		case t.Missing > 0:
			t.State = Looking
		}
		out = append(out, t)
	}
	return out, nil
}
