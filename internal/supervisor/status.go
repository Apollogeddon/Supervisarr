package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// recentDecisions is how many decisions are read to explain titles.
const recentDecisions = 1000

// ErrUnknownTitle means that a title isn't one supervisarr manages.
var ErrUnknownTitle = errors.New("not a title supervisarr manages")

// State is where a title or episode is up to.
type State string

// The states. Later is an episode that download mode doesn't want yet.
const (
	Looking  State = "looking"
	Coming   State = "coming"
	Ready    State = "ready"
	Unaired  State = "unaired"
	Deleted  State = "deleted"
	Later    State = "later"
	kindFilm       = "movie"
	kindShow       = "series"
)

// LastPass is how the latest pass went. At is zero before the first one ends.
type LastPass struct {
	At   time.Time
	Full bool // too little free space to download
	Err  error
}

// Season is the state of each aired episode of a season, in order.
type Season struct {
	Number   int
	Episodes []State
}

// TitleStatus is a managed title.
type TitleStatus struct {
	Kind    string // movie or series
	ID      int
	Title   string
	State   State
	Seasons []Season // of a show
	Reason  string   // why the last search came to nothing
	Next    time.Time
	added   time.Time
}

// Count returns how many episodes are in a state.
func (t TitleStatus) Count(state State) int {
	n := 0
	for _, season := range t.Seasons {
		for _, e := range season.Episodes {
			if e == state {
				n++
			}
		}
	}
	return n
}

// CanGetAgain reports whether the title has something the user deleted.
func (t TitleStatus) CanGetAgain() bool { return t.State == Deleted || t.Count(Deleted) > 0 }

// CanSearch reports whether the title is waiting for a search.
func (t TitleStatus) CanSearch() bool { return t.State == Looking || t.Count(Looking) > 0 }

// Status is what the web page shows.
type Status struct {
	DryRun   bool
	Last     LastPass
	Titles   []TitleStatus // newest first
	Problems []error       // apps that could not be read
}

// Status reads where every managed title is up to. It's safe to call during a pass.
func (s *Supervisor) Status(ctx context.Context) (Status, error) {
	s.mu.Lock()
	out := Status{DryRun: s.cfg.DryRun, Last: s.last}
	s.mu.Unlock()
	decisions, err := s.Decisions(ctx, recentDecisions)
	if err != nil {
		return out, err
	}
	reasons := waitReasons(decisions)
	if s.radarr != nil {
		movies, err := s.movieStatuses(ctx, reasons)
		if err != nil {
			out.Problems = append(out.Problems, fmt.Errorf("radarr: %w", err))
		}
		out.Titles = append(out.Titles, movies...)
	}
	if s.sonarr != nil {
		shows, err := s.showStatuses(ctx, reasons)
		if err != nil {
			out.Problems = append(out.Problems, fmt.Errorf("sonarr: %w", err))
		}
		out.Titles = append(out.Titles, shows...)
	}
	slices.SortStableFunc(out.Titles, func(a, b TitleStatus) int { return b.added.Compare(a.added) })
	return out, nil
}

// Decisions returns the latest decisions, newest first.
func (s *Supervisor) Decisions(ctx context.Context, limit int) ([]store.Decision, error) {
	return s.store.Decisions(ctx, limit)
}

var episodeSuffix = regexp.MustCompile(` S\d+E\d+$`)

// waitReasons maps a title to why its latest search came to nothing. Decisions are newest first.
func waitReasons(decisions []store.Decision) map[string]string {
	out := map[string]string{}
	for _, d := range decisions {
		name := d.Title
		if d.Action == "wait" {
			name = episodeSuffix.ReplaceAllString(name, "")
		}
		if _, seen := out[name]; seen {
			continue
		}
		out[name] = ""
		if d.Action == "wait" {
			out[name] = d.Reason
		}
	}
	return out
}

func (s *Supervisor) movieStatuses(ctx context.Context, reasons map[string]string) ([]TitleStatus, error) {
	movies, err := s.managedMovies(ctx)
	if err != nil || len(movies) == 0 {
		return nil, err
	}
	queued, err := s.radarr.QueuedMovies(ctx)
	if err != nil {
		return nil, err
	}
	var out []TitleStatus
	for _, m := range movies {
		t := TitleStatus{Kind: kindFilm, ID: m.ID, Title: m.Title, State: Looking, added: m.Added}
		switch {
		case m.HasFile:
			t.State = Ready
		case queued[m.ID]:
			t.State = Coming
		case !m.IsAvailable:
			t.State = Unaired
		default:
			key := s.key(kindFilm, m.ID)
			since, err := s.store.WantedAgain(ctx, key)
			if err != nil {
				return out, err
			}
			deleted, err := s.radarr.MovieHadFile(ctx, m.ID, since)
			if err != nil {
				return out, err
			}
			if deleted {
				t.State = Deleted
				break
			}
			t.Reason = reasons[m.Title]
			if t.Next, err = s.next(ctx, key, nil); err != nil {
				return out, err
			}
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *Supervisor) showStatuses(ctx context.Context, reasons map[string]string) ([]TitleStatus, error) {
	shows, err := s.managedShows(ctx)
	if err != nil || len(shows) == 0 {
		return nil, err
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return nil, err
	}
	var out []TitleStatus
	for _, sh := range shows {
		t, err := s.showStatus(ctx, sh, queued)
		if err != nil {
			return out, err
		}
		if t.CanSearch() {
			t.Reason = reasons[sh.Title]
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *Supervisor) showStatus(ctx context.Context, sh arr.Series, queued map[int]bool) (TitleStatus, error) {
	t := TitleStatus{Kind: kindShow, ID: sh.ID, Title: sh.Title, State: Unaired, added: sh.Added}
	episodes, err := s.sonarr.Episodes(ctx, sh.ID)
	if err != nil {
		return t, err
	}
	since, err := s.store.WantedAgain(ctx, s.key(kindShow, sh.ID))
	if err != nil {
		return t, err
	}
	had, err := s.sonarr.EpisodesThatHadFiles(ctx, sh.ID, since)
	if err != nil {
		return t, err
	}
	p := s.plan(episodes, had)
	missing := map[int]bool{}
	for _, e := range p.missing {
		missing[e.ID] = true
		if queued[e.ID] {
			continue
		}
		next, err := s.next(ctx, s.key("episode", e.ID), e.Aired)
		if err != nil {
			return t, err
		}
		if t.Next.IsZero() || next.Before(t.Next) {
			t.Next = next
		}
	}
	slices.SortFunc(episodes, func(a, b arr.Episode) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Number, b.Number))
	})
	for _, e := range episodes {
		if e.Season == 0 || e.Aired == nil || e.Aired.After(s.now()) {
			continue
		}
		state := Later
		switch {
		case e.HasFile:
			state = Ready
		case queued[e.ID]:
			state = Coming
		case p.deleted[e.ID]:
			state = Deleted
		case missing[e.ID]:
			state = Looking
		}
		if n := len(t.Seasons); n == 0 || t.Seasons[n-1].Number != e.Season {
			t.Seasons = append(t.Seasons, Season{Number: e.Season})
		}
		last := &t.Seasons[len(t.Seasons)-1]
		last.Episodes = append(last.Episodes, state)
	}
	// What still needs doing says most about a show.
	for _, state := range []State{Coming, Looking, Ready, Deleted} {
		if t.Count(state) > 0 {
			t.State = state
			break
		}
	}
	return t, nil
}

// next is when key is due for a search, which is in the past when it's due now.
func (s *Supervisor) next(ctx context.Context, key string, aired *time.Time) (time.Time, error) {
	last, err := s.store.LastSearch(ctx, key)
	if err != nil {
		return time.Time{}, err
	}
	return last.Add(s.wait(aired)), nil
}

func (s *Supervisor) managedMovies(ctx context.Context) ([]arr.Movie, error) {
	tag, err := s.radarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return nil, err
	}
	movies, err := s.radarr.Movies(ctx)
	return slices.DeleteFunc(movies, func(m arr.Movie) bool { return !managed(m.Tags, tag) }), err
}

func (s *Supervisor) managedShows(ctx context.Context) ([]arr.Series, error) {
	tag, err := s.sonarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return nil, err
	}
	shows, err := s.sonarr.Series(ctx)
	return slices.DeleteFunc(shows, func(sh arr.Series) bool { return !managed(sh.Tags, tag) }), err
}

// SearchNow makes a title due, so that the next pass searches for what it lacks.
func (s *Supervisor) SearchNow(ctx context.Context, kind string, id int) error {
	switch {
	case kind == kindFilm && s.radarr != nil:
		movies, err := s.managedMovies(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(movies, func(m arr.Movie) bool { return m.ID == id }) {
			return ErrUnknownTitle
		}
		return s.store.ForgetSearches(ctx, s.key(kindFilm, id))
	case kind == kindShow && s.sonarr != nil:
		shows, err := s.managedShows(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(shows, func(sh arr.Series) bool { return sh.ID == id }) {
			return ErrUnknownTitle
		}
		episodes, err := s.sonarr.Episodes(ctx, id)
		if err != nil {
			return err
		}
		var keys []string
		for _, e := range episodes {
			keys = append(keys, s.key("episode", e.ID))
		}
		return s.store.ForgetSearches(ctx, keys...)
	}
	return ErrUnknownTitle
}

// GetAgain forgets that the user deleted a title or any of its episodes, and makes it due.
func (s *Supervisor) GetAgain(ctx context.Context, kind string, id int) error {
	if err := s.SearchNow(ctx, kind, id); err != nil {
		return err
	}
	return s.store.WantAgain(ctx, s.key(kind, id), s.now())
}
