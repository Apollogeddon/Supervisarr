package supervisor

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// ahead is how many episodes of a show to have ready, or 0 for all of them.
func (s *Supervisor) ahead() int {
	if s.cfg.Watchlist.Mode == config.Download {
		return s.cfg.Download.Ahead
	}
	return s.cfg.Stream.Ahead
}

// upTo is where the user is up to in a show.
func (s *Supervisor) upTo(ctx context.Context, series int) (store.Place, error) {
	return s.store.Place(ctx, s.key(ctx, kindShow, series))
}

// followProgress notes the latest episode that the user watched of each show. The latest rather than
// the furthest, so that watching a show again starts it over.
func (s *Supervisor) followProgress(ctx context.Context, lib *library) error {
	shows := slices.DeleteFunc(slices.Clone(lib.series), func(sh arr.Series) bool { return !managed(sh.Tags, lib.forTV.Tag) })
	if s.cfg.Plex.URL == "" || s.ahead() == 0 || len(shows) == 0 {
		return nil
	}
	server := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token)
	// All of it the first time, as a show may have been watched years before it was added.
	views, err := server.History(ctx, s.viewsUntil)
	if err != nil {
		return err
	}
	for _, v := range views {
		if v.Type != plex.Movie && v.Season > 0 {
			if s.views == nil {
				s.views = map[viewKey]plex.Watched{}
			}
			of := viewKey{v.RatingKey, v.Title}
			if last, ok := s.views[of]; !ok || later(v, last) {
				s.views[of] = v
			}
		}
		if !v.At.Before(s.viewsUntil) {
			s.viewsUntil = v.At.Add(time.Second)
		}
	}
	names, err := s.showsInPlex(ctx, server)
	if err != nil {
		return err
	}
	latest := map[int]plex.Watched{}
	for _, v := range s.views {
		for _, sh := range shows {
			// A show whose files are all gone has only its name left in the history.
			tvdb, there := names[v.RatingKey]
			if there && tvdb != sh.TVDB || !there && plain(v.Title) != plain(sh.Title) {
				continue
			}
			last, ok := latest[sh.ID]
			if !ok || later(v, last) {
				latest[sh.ID] = v
			}
		}
	}
	for _, sh := range shows {
		v, ok := latest[sh.ID]
		if !ok {
			continue
		}
		if err := s.store.SetPlace(ctx, s.key(s.forTitle(ctx, kindShow, sh.Details), kindShow, sh.ID), store.Place{Season: v.Season, Episode: v.Number, Seen: true, At: v.At}); err != nil {
			return err
		}
	}
	return nil
}

// viewKey is what the history says of the show that an episode is of.
type viewKey struct{ key, title string }

// later compares two episodes that were watched. Those marked as watched together have the same time.
func later(a, b plex.Watched) bool {
	return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Season, b.Season), cmp.Compare(a.Number, b.Number)) > 0
}

// showsInPlex returns the TVDB ID of each show on the server, by its key there.
func (s *Supervisor) showsInPlex(ctx context.Context, server *plex.Client) (map[string]int, error) {
	libraries, err := server.Libraries(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, l := range libraries {
		if l.Type != plex.Show {
			continue
		}
		held, err := server.Contents(ctx, l)
		if err != nil {
			return nil, err
		}
		for _, h := range held {
			if _, tvdb := h.IDs(); tvdb != 0 {
				out[h.RatingKey] = tvdb
			}
		}
	}
	return out, nil
}

// StartFrom has a show fetched from an episode on, whatever was watched or deleted before.
func (s *Supervisor) StartFrom(ctx context.Context, kind string, id, episode int) error {
	if kind != kindShow {
		return ErrUnknownTitle
	}
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	if err := s.SearchNow(ctx, kind, id); err != nil {
		return err
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(episodes, func(e arr.Episode) bool { return e.ID == episode })
	if i < 0 {
		return ErrUnknownTitle
	}
	from := store.Place{Season: episodes[i].Season, Episode: episodes[i].Number, At: s.now()}
	for _, e := range episodes {
		if !from.Past(e.Season, e.Number) {
			if err := s.store.WantAgain(ctx, s.key(ctx, "episode", e.ID), s.now()); err != nil {
				return err
			}
		}
	}
	return s.store.SetPlace(ctx, s.key(ctx, kindShow, id), from)
}

// ErrNothingToGet means that there is no more of a show or season to ask for.
var ErrNothingToGet = errors.New("nothing to get")

// GetAll has every episode of a season that is out fetched, or of the whole show when season is 0, on
// top of the next few. Where the user is up to stays the same.
func (s *Supervisor) GetAll(ctx context.Context, kind string, id, season int) error {
	if kind != kindShow {
		return ErrUnknownTitle
	}
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	if err := s.SearchNow(ctx, kind, id); err != nil {
		return err
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		return err
	}
	episodes = slices.DeleteFunc(episodes, func(e arr.Episode) bool {
		return e.Season == 0 || season != 0 && e.Season != season || e.HasFile || e.Aired == nil || e.Aired.After(s.now())
	})
	if len(episodes) == 0 || s.ahead() == 0 {
		return ErrNothingToGet
	}
	for _, e := range episodes {
		if err := s.store.Ask(ctx, s.key(ctx, kind, id), e.ID, s.now()); err != nil {
			return err
		}
		if err := s.store.WantAgain(ctx, s.key(ctx, "episode", e.ID), s.now()); err != nil {
			return err
		}
		// A pack from before may have it, whatever was tried lately.
		if err := s.store.ForgetSearches(ctx, s.key(ctx, "import", e.ID), s.key(ctx, "arriving", e.ID)); err != nil {
			return err
		}
	}
	return nil
}

// askedFor returns the episodes that the user asked for and when. One that has had a file since is
// done, so that deleting it is the end of it.
func (s *Supervisor) askedFor(ctx context.Context, series int) (map[int]time.Time, error) {
	asks, err := s.store.Asks(ctx, s.key(ctx, kindShow, series))
	if err != nil || len(asks) == 0 {
		return nil, err
	}
	last, err := s.sonarr.EpisodesThatHadFiles(ctx, series, time.Time{})
	if err != nil {
		return nil, err
	}
	return stillAsked(asks, last), nil
}

func stillAsked(asks, last map[int]time.Time) map[int]time.Time {
	maps.DeleteFunc(asks, func(episode int, at time.Time) bool {
		had, ok := last[episode]
		return ok && !had.Before(at)
	})
	return asks
}

// startAt goes back to an episode that the user asked for, if they are past it.
func (s *Supervisor) startAt(ctx context.Context, series int, e arr.Episode, now time.Time) error {
	from, err := s.upTo(ctx, series)
	if err != nil || !from.Past(e.Season, e.Number) {
		return err
	}
	return s.store.SetPlace(ctx, s.key(ctx, kindShow, series), store.Place{Season: e.Season, Episode: e.Number, At: now})
}

// startAtDeleted goes back to the first episode that the user deleted, as they want it again.
func (s *Supervisor) startAtDeleted(ctx context.Context, series int) error {
	had, err := s.had(ctx, series)
	if err != nil {
		return err
	}
	episodes, err := s.sonarr.Episodes(ctx, series)
	if err != nil {
		return err
	}
	var first *arr.Episode
	for _, e := range episodes {
		if e.Season > 0 && !e.HasFile && had[e.ID] && (first == nil || cmp.Or(cmp.Compare(e.Season, first.Season), cmp.Compare(e.Number, first.Number)) < 0) {
			first = &e
		}
	}
	if first == nil {
		return nil
	}
	return s.startAt(ctx, series, *first, s.now())
}
