package supervisor

import (
	"context"
	"errors"
	"fmt"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

// unmonitor stops Radarr and Sonarr from fetching supervisarr's titles by themselves, from their feeds
// and searches. Those that supervisarr adds are unmonitored from the start, but one that was there
// before with the tag may not be. A kept title no longer has the tag, or is about to lose it.
func (s *Supervisor) unmonitor(ctx context.Context, lib *library) error {
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return err
	}
	ours := func(kind string, id int, d arr.Details, tags []int, tag int) bool {
		_, kept := keeps[s.key(s.forTitle(ctx, kind, d), kind, id)]
		return managed(tags, tag) && !kept
	}
	var films, shows []int // where they are in lib
	for i, m := range lib.movies {
		if m.Monitored && ours(kindFilm, m.ID, m.Details, m.Tags, lib.forMovies.Tag) {
			films = append(films, i)
		}
	}
	for i, sh := range lib.series {
		if sh.Monitored && ours(kindShow, sh.ID, sh.Details, sh.Tags, lib.forTV.Tag) {
			shows = append(shows, i)
		}
	}
	var errs []error
	if len(films) > 0 {
		errs = append(errs, s.unmonitorIn(ctx, "Radarr", kindFilm, films, s.radarr.Unmonitor,
			func(i int) (int, arr.Details) { return lib.movies[i].ID, lib.movies[i].Details }))
	}
	if len(shows) > 0 {
		errs = append(errs, s.unmonitorIn(ctx, "Sonarr", kindShow, shows, s.sonarr.Unmonitor,
			func(i int) (int, arr.Details) { return lib.series[i].ID, lib.series[i].Details }))
	}
	return errors.Join(errs...)
}

// unmonitorIn does so in one app, with one call for all of its titles.
func (s *Supervisor) unmonitorIn(ctx context.Context, app, kind string, found []int, do func(context.Context, []int) error, about func(int) (int, arr.Details)) error {
	var ids []int
	for _, i := range found {
		if id, d := about(i); !s.dry(s.forTitle(ctx, kind, d)) {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		if err := do(serverWide(ctx), ids); err != nil {
			return fmt.Errorf("%s: %w", app, err)
		}
	}
	for _, i := range found {
		_, d := about(i)
		if err := s.act(s.forTitle(ctx, kind, d), "unmonitor", kind, d.Title, "it was monitored in "+app+", so "+app+" could download for it without supervisarr", nil); err != nil {
			return err
		}
	}
	return nil
}
