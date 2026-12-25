package supervisor

import (
	"context"
	"slices"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// maxRemovals is how much smaller than the library the watchlist may be before that looks like
// a bad reply from Plex rather than titles the user removed.
const maxRemovals = 10

// title is a watchlist item with the ID its app knows it by, 0 when that is unknown.
type title struct {
	plex.Item
	id int
}

// resolve finds each item's TMDB or TVDB ID, for the apps in use.
func (s *Supervisor) resolve(ctx context.Context, items []plex.Item) []title {
	var out []title
	for _, item := range items {
		if item.Type == plex.Movie && s.radarr == nil || item.Type == plex.Show && s.sonarr == nil {
			continue
		}
		if item.Type != plex.Movie && item.Type != plex.Show {
			continue
		}
		tmdb, tvdb, err := s.plexIDs(ctx, item.RatingKey)
		if err != nil {
			s.log.Error("could not read IDs from Plex", "title", item.Title, "err", err)
		}
		t := title{Item: item, id: tmdb}
		if item.Type == plex.Show {
			t.id = tvdb
		}
		out = append(out, t)
	}
	return out
}

func (s *Supervisor) plexIDs(ctx context.Context, ratingKey string) (tmdb, tvdb int, err error) {
	tmdb, tvdb, ok, err := s.store.PlexIDs(ctx, ratingKey)
	if ok || err != nil {
		return tmdb, tvdb, err
	}
	if tmdb, tvdb, err = s.plex.IDs(ctx, ratingKey); err != nil || tmdb == 0 && tvdb == 0 {
		return tmdb, tvdb, err
	}
	return tmdb, tvdb, s.store.SavePlexIDs(ctx, ratingKey, tmdb, tvdb)
}

// add adds the titles that Radarr and Sonarr don't have. One they have is left alone, tagged or
// not, so a title in the permanent library stays there.
func (s *Supervisor) add(ctx context.Context, titles []title, lib *library) {
	have := map[string]map[int]bool{plex.Movie: {}, plex.Show: {}}
	for _, m := range lib.movies {
		have[plex.Movie][m.TMDB] = true
	}
	for _, sh := range lib.series {
		have[plex.Show][sh.TVDB] = true
	}
	for _, t := range titles {
		if t.id == 0 {
			s.log.Warn("no TMDB or TVDB ID yet", "title", t.Title, "type", t.Type)
			continue
		}
		if have[t.Type][t.id] {
			continue
		}
		have[t.Type][t.id] = true
		to := lib.forMovies.Placement
		if t.Type == plex.Show {
			to = lib.forTV.Placement
		}
		reason := "on the watchlist"
		on, ok, err := s.choose(ctx, t)
		if err != nil {
			s.log.Error("could not look up which library a title goes in", "title", t.Title, "err", err)
			continue
		}
		if ok {
			to.Root = on.root
			reason += "; goes in " + on.Name
		}
		// Errors are logged by act, and the next pass tries again.
		kind := kindFilm
		if t.Type == plex.Show {
			kind = kindShow
		}
		_ = s.act(ctx, "add "+t.Type, kind, t.Title, reason, func() error {
			if t.Type == plex.Movie {
				return s.radarr.AddMovie(ctx, t.id, t.Title, t.Year, to)
			}
			return s.sonarr.AddSeries(ctx, t.id, to)
		})
	}
}

// remove takes titles that left the watchlist out of Radarr and Sonarr, and out of lib, so that a
// dry run doesn't go on to fetch them. Their files stay.
func (s *Supervisor) remove(ctx context.Context, titles []title, lib *library) {
	wanted := map[string]map[int]bool{plex.Movie: {}, plex.Show: {}}
	for _, t := range titles {
		if t.id == 0 {
			s.log.Warn("not removing anything: a title on the watchlist has no ID, so it would look removed", "title", t.Title)
			return
		}
		wanted[t.Type][t.id] = true
	}

	var movies []arr.Movie
	for _, m := range lib.movies {
		if managed(m.Tags, lib.forMovies.Tag) {
			movies = append(movies, m)
		}
	}
	var series []arr.Series
	for _, sh := range lib.series {
		if managed(sh.Tags, lib.forTV.Tag) {
			series = append(series, sh)
		}
	}
	tracked := len(movies) + len(series)
	if tracked > 0 && len(titles) == 0 || tracked-len(titles) > maxRemovals {
		s.log.Warn("not removing anything: the watchlist is suspiciously short", "watchlist", len(titles), "managed", tracked)
		return
	}

	const reason = "no longer on the watchlist; files kept"
	gone := map[string]map[int]bool{plex.Movie: {}, plex.Show: {}}
	for _, m := range movies {
		if !wanted[plex.Movie][m.TMDB] {
			gone[plex.Movie][m.ID] = true
			_ = s.act(ctx, "remove movie", kindFilm, m.Title, reason, func() error { return s.radarr.RemoveMovie(ctx, m.ID) })
		}
	}
	for _, sh := range series {
		if !wanted[plex.Show][sh.TVDB] {
			gone[plex.Show][sh.ID] = true
			_ = s.act(ctx, "remove show", kindShow, sh.Title, reason, func() error { return s.sonarr.RemoveSeries(ctx, sh.ID) })
		}
	}
	lib.movies = slices.DeleteFunc(lib.movies, func(m arr.Movie) bool { return gone[plex.Movie][m.ID] })
	lib.series = slices.DeleteFunc(lib.series, func(sh arr.Series) bool { return gone[plex.Show][sh.ID] })
}
