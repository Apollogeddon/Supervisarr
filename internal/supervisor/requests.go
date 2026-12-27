package supervisor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// Why a request is refused.
var (
	ErrDryRun    = errors.New("a dry run changes nothing")
	ErrHaveIt    = errors.New("the title is there already")
	ErrNotOnPlex = errors.New("Plex doesn't know the title") //nolint:staticcheck,revive // Plex is a name
)

// maxRemembered is ample for the titles that anyone looks for before they pick one.
const maxRemembered = 1000

// Found is a title that a search turned up.
type Found struct {
	Kind string // movie or series
	arr.Details
	// Have is whether Radarr or Sonarr has a file for it, managed by supervisarr or not.
	Have bool
}

// Find returns the films and shows that match what someone typed, best first within each kind.
func (s *Supervisor) Find(ctx context.Context, term string) ([]Found, error) {
	var films, shows []Found
	var filmErr, showErr error
	var wg sync.WaitGroup
	if s.radarr != nil {
		wg.Go(func() { films, filmErr = s.findFilms(ctx, term) })
	}
	if s.sonarr != nil {
		wg.Go(func() { shows, showErr = s.findShows(ctx, term) })
	}
	wg.Wait()
	// One that is only a suggestion is still to be asked for.
	picks, pickErr := s.picks(ctx)
	for _, found := range [][]Found{films, shows} {
		for i, f := range found {
			if _, ok := picks[titleKey{f.Kind, appID(f.Kind, f.Details)}]; ok {
				found[i].Have = false
			}
		}
	}
	s.remember(films, shows)
	// Taking turns, as either could be what was meant.
	var out []Found
	for i := range max(len(films), len(shows)) {
		if i < len(films) {
			out = append(out, films[i])
		}
		if i < len(shows) {
			out = append(out, shows[i])
		}
	}
	return out, errors.Join(filmErr, showErr, pickErr)
}

func (s *Supervisor) findFilms(ctx context.Context, term string) ([]Found, error) {
	found, err := s.radarr.Find(ctx, term)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	movies, err := s.radarr.Movies(ctx)
	if err != nil {
		return nil, err
	}
	have := map[int]bool{}
	for _, m := range movies {
		have[m.TMDB] = m.HasFile
	}
	var out []Found
	for _, d := range found {
		out = append(out, Found{kindFilm, d, have[d.TMDB]})
	}
	return out, nil
}

func (s *Supervisor) findShows(ctx context.Context, term string) ([]Found, error) {
	found, err := s.sonarr.Find(ctx, term)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	series, err := s.sonarr.Series(ctx)
	if err != nil {
		return nil, err
	}
	have := map[int]bool{}
	for _, sh := range series {
		have[sh.TVDB] = sh.Statistics.Files > 0
	}
	var out []Found
	for _, d := range found {
		if d.TMDB == 0 {
			continue // nobody could ask for it
		}
		out = append(out, Found{kindShow, d, have[d.TVDB]})
	}
	return out, nil
}

func (s *Supervisor) remember(lists ...[]Found) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.found) > maxRemembered {
		clear(s.found)
	}
	for _, list := range lists {
		for _, f := range list {
			s.found[titleKey{f.Kind, f.TMDB}] = f.Details
		}
	}
}

// LookUp returns a title by its TMDB ID. Sonarr can't look a show up by that, so a show must be in
// Sonarr or have turned up in a search.
func (s *Supervisor) LookUp(ctx context.Context, kind string, tmdb int) (Found, error) {
	f, err := s.lookUp(ctx, kind, tmdb)
	if err != nil {
		return f, err
	}
	picks, err := s.picks(ctx)
	if _, ok := picks[titleKey{kind, appID(kind, f.Details)}]; ok {
		f.Have = false // only a suggestion so far
	}
	return f, err
}

func (s *Supervisor) lookUp(ctx context.Context, kind string, tmdb int) (Found, error) {
	switch {
	case kind == kindFilm && s.radarr != nil:
		have, err := s.radarr.Movies(ctx)
		if err != nil {
			return Found{}, err
		}
		if i := slices.IndexFunc(have, func(m arr.Movie) bool { return m.TMDB == tmdb }); i >= 0 {
			return Found{kindFilm, have[i].Details, have[i].HasFile}, nil
		}
		d, err := s.radarr.LookUp(ctx, tmdb)
		var status *arr.StatusError
		if errors.As(err, &status) && status.Code < 500 || err == nil && d.TMDB == 0 {
			err = ErrUnknownTitle
		}
		return Found{Kind: kindFilm, Details: d}, err
	case kind == kindShow && s.sonarr != nil:
		have, err := s.sonarr.Series(ctx)
		if err != nil {
			return Found{}, err
		}
		if i := slices.IndexFunc(have, func(sh arr.Series) bool { return sh.TMDB == tmdb }); i >= 0 {
			return Found{kindShow, have[i].Details, have[i].Statistics.Files > 0}, nil
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if d, ok := s.found[titleKey{kindShow, tmdb}]; ok {
			return Found{Kind: kindShow, Details: d}, nil
		}
	}
	return Found{}, ErrUnknownTitle
}

// Request puts a title on the Plex watchlist, for the next pass to add. A title that is there but
// was deleted is fetched again instead.
func (s *Supervisor) Request(ctx context.Context, kind string, tmdb int) (Found, error) {
	return s.request(ctx, kind, tmdb, "asked for through the API")
}

func (s *Supervisor) request(ctx context.Context, kind string, tmdb int, why string) (Found, error) {
	if s.cfg.DryRun {
		return Found{}, ErrDryRun
	}
	f, err := s.LookUp(ctx, kind, tmdb)
	if err != nil {
		return f, err
	}
	if ctx, err = s.picked(ctx, kind, f.Details); err != nil {
		return f, err
	}
	if ok, err := s.wantPick(ctx, f, why); err != nil || ok {
		return f, err
	}
	id, err := s.idOf(ctx, f)
	if err != nil {
		return f, err
	}
	if id != 0 {
		t, err := s.Details(ctx, kind, id)
		if errors.Is(err, ErrUnknownTitle) || err == nil && t.State != Deleted {
			err = ErrHaveIt
		}
		if err != nil {
			return f, err
		}
		return f, s.GetAgain(ctx, kind, id)
	}
	key, err := s.onPlex(ctx, f)
	if err != nil {
		return f, err
	}
	return f, s.act(ctx, "request", kind, f.Title, why, func() error { return s.plex.AddToWatchlist(ctx, key) })
}

// idOf returns the ID that Radarr or Sonarr has a title by, or 0 when it isn't there.
func (s *Supervisor) idOf(ctx context.Context, f Found) (int, error) {
	if f.Kind == kindFilm {
		have, err := s.radarr.Movies(ctx)
		for _, m := range have {
			if m.TMDB == f.TMDB {
				return m.ID, err
			}
		}
		return 0, err
	}
	have, err := s.sonarr.Series(ctx)
	for _, sh := range have {
		if sh.TVDB == f.TVDB {
			return sh.ID, err
		}
	}
	return 0, err
}

// onPlex returns Plex's key for a title. Names repeat, so it's only a match if the IDs agree.
func (s *Supervisor) onPlex(ctx context.Context, f Found) (string, error) {
	kind := plexTypeOf(f.Kind)
	items, err := s.plex.Find(ctx, kind, f.Title)
	if err != nil {
		return "", fmt.Errorf("search Plex: %w", err)
	}
	for _, item := range items {
		tmdb, tvdb, err := s.plexIDs(ctx, item.RatingKey)
		if err != nil {
			return "", fmt.Errorf("read IDs from Plex: %w", err)
		}
		// Shows are added to Sonarr by their TVDB ID, so that's the one that has to be right.
		if kind == plex.Movie && tmdb == f.TMDB || kind == plex.Show && tvdb != 0 && tvdb == f.TVDB {
			return item.RatingKey, nil
		}
	}
	return "", ErrNotOnPlex
}
