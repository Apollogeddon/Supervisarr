package supervisor

import (
	"context"
	"errors"
	"fmt"
)

// unmonitor stops Radarr and Sonarr from fetching supervisarr's titles by themselves, from their feeds
// and searches. Those that supervisarr adds are unmonitored from the start, but one that was there
// before with the tag may not be. A kept title no longer has the tag, or is about to lose it.
func (s *Supervisor) unmonitor(ctx context.Context, lib *library) error {
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return err
	}
	ours := func(kind string, id int, tags []int, tag int) bool {
		_, kept := keeps[s.key(kind, id)]
		return managed(tags, tag) && !kept
	}
	var films, shows []int // where they are in lib
	for i, m := range lib.movies {
		if m.Monitored && ours(kindFilm, m.ID, m.Tags, lib.forMovies.Tag) {
			films = append(films, i)
		}
	}
	for i, sh := range lib.series {
		if sh.Monitored && ours(kindShow, sh.ID, sh.Tags, lib.forTV.Tag) {
			shows = append(shows, i)
		}
	}
	var errs []error
	if len(films) > 0 {
		errs = append(errs, s.unmonitorIn(ctx, "Radarr", kindFilm, films, s.radarr.Unmonitor,
			func(i int) (int, string) { return lib.movies[i].ID, lib.movies[i].Title }))
	}
	if len(shows) > 0 {
		errs = append(errs, s.unmonitorIn(ctx, "Sonarr", kindShow, shows, s.sonarr.Unmonitor,
			func(i int) (int, string) { return lib.series[i].ID, lib.series[i].Title }))
	}
	return errors.Join(errs...)
}

// unmonitorIn does so in one app, with one call for all of its titles.
func (s *Supervisor) unmonitorIn(ctx context.Context, app, kind string, found []int, do func(context.Context, []int) error, title func(int) (int, string)) error {
	var ids []int
	for _, i := range found {
		id, _ := title(i)
		ids = append(ids, id)
	}
	if !s.cfg.DryRun {
		if err := do(ctx, ids); err != nil {
			return fmt.Errorf("%s: %w", app, err)
		}
	}
	for _, i := range found {
		_, name := title(i)
		if err := s.act(ctx, "unmonitor", kind, name, "it was monitored in "+app+", so "+app+" could download for it without supervisarr", nil); err != nil {
			return err
		}
	}
	return nil
}
