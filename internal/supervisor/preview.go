package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// readPreview is when what a page about a title says is out of date.
const readPreview = 24 * time.Hour

// Preview is what there is to know about a title before it's added.
type Preview struct {
	Overview      string
	Genres        []string
	Score         float64 // out of 10, or 0 without one
	Certification string
	Runtime       int      // in minutes, or 0
	Seasons       []Season // of a show, whose episodes are Unaired or Later. None when they can't be read.
	On            string   // the ID that Plex has a show by, to ask about its episodes with
}

// Suggestion is everything about a title of the feed.
type Suggestion struct {
	feed.Pick
	Preview
	NotLive         bool       // watchlist.only leaves it out
	Mark            store.Mark // how it was answered, or ""
	Finished        bool       // it's there to watch again
	Streams, DryRun bool
	Limits          Limits
}

// Suggestion returns what there is to know about a title of the latest feed.
func (s *Supervisor) Suggestion(ctx context.Context, kind, id string) (Suggestion, error) {
	out := Suggestion{Streams: s.cfg.Watchlist.Mode == config.Stream, DryRun: s.cfg.DryRun, Limits: s.limits()}
	saved, _, err := s.savedFeed(ctx)
	if err != nil {
		return out, err
	}
	key := feed.Key{Kind: kind, ID: id}
	for _, row := range saved.all() {
		if i := slices.IndexFunc(row.Picks, func(p feed.Pick) bool { return p.Key == key }); i >= 0 {
			out.Pick, out.Finished = row.Picks[i], row.Heading == feed.WatchAgain
			break
		}
	}
	if out.ID == "" {
		return out, ErrUnknownTitle
	}
	marked, err := s.marked(ctx)
	if err != nil {
		return out, err
	}
	out.Mark = marked[key].Mark
	if out.Limits.On && !out.Ready {
		tmdb, tvdb, err := s.knownIDs(ctx, id)
		if err != nil {
			return out, err
		}
		out.NotLive = s.leftOut(s.forTitle(ctx, kind, arr.Details{Title: out.Name, TMDB: tmdb, TVDB: tvdb}))
	}
	out.Preview, err = s.preview(ctx, key)
	return out, err
}

// Result is everything about a title that a search turned up.
type Result struct {
	Offer
	Preview
	Ours            bool // it's one of supervisarr's by now, by its ID
	Seen            bool // it was marked as watched here
	Streams, DryRun bool
	Limits          Limits
}

// Result returns what there is to know about a title that a search turned up.
func (s *Supervisor) Result(ctx context.Context, kind string, tmdb int) (Result, error) {
	out := Result{Streams: s.cfg.Watchlist.Mode == config.Stream, DryRun: s.cfg.DryRun, Limits: s.limits()}
	f, err := s.LookUp(ctx, kind, tmdb)
	if err != nil {
		return out, err
	}
	kept, err := s.readShelves(ctx, kind)
	if err != nil {
		return out, err
	}
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return out, err
	}
	if out.Offer, out.Ours = s.offerOf(ctx, kept, keeps, f); out.Ours {
		return out, nil
	}
	out.Preview = PreviewOf(f.Details)
	// Sonarr only has the episodes of a show once it's added. The page does without them.
	id, err := s.onPlex(ctx, f)
	if err == nil {
		out.On = id
		var marks map[feed.Key]store.Marked
		if marks, err = s.marked(ctx); err != nil {
			return out, err
		}
		out.Seen = marks[feed.Key{Kind: kind, ID: id}].Mark == store.Seen
	}
	if err == nil && kind == kindShow {
		var p Preview
		p, err = s.preview(ctx, feed.Key{Kind: kind, ID: id})
		out.Seasons, out.On = p.Seasons, p.On
		out.Overview, out.Score = cmp.Or(out.Overview, p.Overview), cmp.Or(p.Score, out.Score)
	}
	if err != nil && !errors.Is(err, ErrNotOnPlex) {
		s.log.Warn("could not find a title in Plex", "title", f.Title, "err", err)
	}
	return out, nil
}

// EpisodeInfo is what there is to know about an episode.
type EpisodeInfo struct {
	Overview string
	Score    float64 // out of 10, or 0
}

// EpisodeInfo returns what an episode is about, from Sonarr, and its rating, which only Plex has.
func (s *Supervisor) EpisodeInfo(ctx context.Context, series, episode int) (EpisodeInfo, error) {
	var out EpisodeInfo
	if s.sonarr == nil {
		return out, ErrUnknownTitle
	}
	episodes, err := s.sonarr.Episodes(ctx, series)
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(episodes, func(e arr.Episode) bool { return e.ID == episode })
	if i < 0 {
		return out, ErrUnknownTitle
	}
	e := episodes[i]
	out.Overview = e.Overview
	shows, err := s.sonarr.Series(ctx)
	if err != nil {
		return out, err
	}
	i = slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == series })
	if i < 0 {
		return out, ErrUnknownTitle
	}
	about := shows[i].Details
	on, err := cachedFor(ctx, s, fmt.Sprintf("show %d", about.TVDB), readPreview, func() ([]plex.Episode, error) {
		id, err := s.onPlex(ctx, Found{Kind: kindShow, Details: about})
		if err != nil {
			return nil, err
		}
		return s.catalogue.Episodes(ctx, id)
	})
	if err != nil {
		if !errors.Is(err, ErrNotOnPlex) {
			s.log.Warn("could not read the rating of an episode from Plex", "title", about.Title, "err", err)
		}
		return out, nil
	}
	for _, p := range on {
		if p.Season == e.Season && p.Number == e.Number {
			out.Overview, out.Score = cmp.Or(out.Overview, p.Summary), p.AnyScore()
		}
	}
	return out, nil
}

// PlexEpisodeInfo is EpisodeInfo for a show that Sonarr doesn't have, by its ID on Plex.
func (s *Supervisor) PlexEpisodeInfo(ctx context.Context, id string, season, number int) (EpisodeInfo, error) {
	on, err := s.episodesOf(ctx, id)
	if err != nil {
		return EpisodeInfo{}, err
	}
	i := slices.IndexFunc(on, func(e plex.Episode) bool { return e.Season == season && e.Number == number })
	if i < 0 {
		return EpisodeInfo{}, ErrUnknownTitle
	}
	return EpisodeInfo{on[i].Summary, on[i].AnyScore()}, nil
}

// episodesOf returns the episodes that Plex lists of a show.
func (s *Supervisor) episodesOf(ctx context.Context, id string) ([]plex.Episode, error) {
	return cachedFor(ctx, s, "episodes "+id, readPreview, func() ([]plex.Episode, error) { return s.catalogue.Episodes(ctx, id) })
}

// PreviewOf is what Radarr or Sonarr knows about a title.
func PreviewOf(d arr.Details) Preview {
	return Preview{Overview: d.Overview, Genres: sameNames(d.Genres), Score: float64(d.Score), Certification: d.Certification, Runtime: d.Runtime}
}

// preview reads about a title on Plex.
func (s *Supervisor) preview(ctx context.Context, key feed.Key) (Preview, error) {
	// Apart from what the feed read, which may be a month old.
	a, err := cachedFor(ctx, s, "page "+key.ID, readPreview, func() (plex.About, error) { return s.catalogue.About(ctx, key.ID) })
	if err != nil {
		return Preview{}, err
	}
	var episodes []plex.Episode
	if key.Kind == kindShow {
		episodes, err = s.episodesOf(ctx, key.ID)
		if err != nil { // the rest is worth showing without them
			s.log.Warn("could not read the episodes of a show from Plex", "title", a.Title, "err", err)
		}
	}
	return Preview{
		Overview: a.Summary, Genres: sameNames(a.GenreNames()), Score: a.AnyScore(), Certification: a.Suits(),
		Runtime: int(time.Duration(a.Duration) * time.Millisecond / time.Minute), Seasons: seasonsOf(episodes, s.now()), On: key.ID,
	}, nil
}

// sameNames gives genres the names that For You has them by.
func sameNames(genres []string) []string {
	var out []string
	for _, g := range genres {
		for _, name := range genreNames(g) { // Plex gives a show both Fantasy and Sci-Fi & Fantasy
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// seasonsOf puts episodes in their seasons, without the specials, which are never fetched.
func seasonsOf(episodes []plex.Episode, now time.Time) []Season {
	episodes = slices.DeleteFunc(slices.Clone(episodes), func(e plex.Episode) bool { return e.Season < 1 || e.Number < 1 })
	slices.SortStableFunc(episodes, func(a, b plex.Episode) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Number, b.Number))
	})
	var out []Season
	for _, e := range episodes {
		if len(out) == 0 || out[len(out)-1].Number != e.Season {
			out = append(out, Season{Number: e.Season})
		}
		one := Episode{Number: e.Number, Title: e.Title, State: Unaired}
		if at := e.Date(); !at.IsZero() {
			one.Aired = &at
			if !at.After(now) {
				one.State = Later
			}
		}
		last := &out[len(out)-1]
		last.Episodes = append(last.Episodes, one)
	}
	return out
}
