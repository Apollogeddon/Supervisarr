package supervisor

import (
	"context"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Metrics describe what really happened, so a dry run records none. Failing to save one is only
// logged, as it must not hold up the work it describes.

// logSearch records how a search ended. grabbed and failed count the releases tried.
func (s *Supervisor) logSearch(ctx context.Context, t store.Target, releases []arr.Release, grabbed, failed int, err error) {
	// A search cut short by a shutdown says nothing about the title.
	if s.dry(ctx) || ctx.Err() != nil {
		return
	}
	// These are about the user's own titles.
	if try := trialOf(ctx); try != nil {
		try.searched = true
		try.grabbed += grabbed
		try.trouble = try.trouble || err != nil || grabbed == 0 && failed > 0
		return
	}
	e := store.Search{Target: t, At: s.now(), Found: len(releases)}
	reasons := map[string]int{}
	for _, r := range releases {
		if r.Approved {
			e.Approved++
			continue
		}
		for _, why := range r.Rejections {
			reasons[why]++
			if n := reasons[why]; n > reasons[e.Reason] || e.Reason == "" {
				e.Reason = why
			}
		}
	}
	switch {
	case err != nil:
		e.Outcome = store.Broken
	case grabbed > 0:
		e.Outcome = store.Grabbed
	case failed > 0:
		e.Outcome = store.Refused
	case e.Found == 0:
		e.Outcome = store.Empty
	case e.Approved == 0:
		e.Outcome = store.Rejected
	default:
		e.Outcome = store.Unwanted
	}
	if err := s.store.LogSearch(ctx, e); err != nil {
		s.log.Error("could not record a search", "title", t.Title, "err", err)
	}
}

func (s *Supervisor) logGrab(ctx context.Context, t store.Target, r arr.Release) {
	if s.dry(ctx) {
		return
	}
	err := s.store.LogGrab(ctx, store.Grab{
		Target: t, At: s.now(), Release: r.Title, Quality: r.Quality.Quality.Name, Indexer: r.Indexer,
		Seeders: r.Seeders, EnoughSeeds: r.Seeders >= s.cfg.Releases.MinSeeders, Pack: r.FullSeason,
	})
	if err != nil {
		s.log.Error("could not record a grab", "title", t.Title, "err", err)
	}
}

// wanted is a managed title, as far as its wait goes.
type wanted struct {
	kind   string
	id     int
	title  string
	added  time.Time
	out    bool // released or aired
	ready  bool
	fileAt func() (time.Time, error)
	tmdb   int // of a movie
	tvdb   int // of a show
}

// logWaits records how long titles take from being added until they can be watched. One that isn't
// out yet starts waiting when it is, or it would look as if it had been hard to find.
func (s *Supervisor) logWaits(ctx context.Context, lib *library) {
	if s.cfg.DryRun {
		return
	}
	var titles []wanted
	for _, m := range lib.movies {
		if managed(m.Tags, lib.forMovies.Tag) {
			titles = append(titles, wanted{
				kindFilm, m.ID, m.Title, m.Added, m.IsAvailable, m.HasFile,
				func() (time.Time, error) { return m.File.Added, nil }, m.TMDB, 0,
			})
		}
	}
	for _, sh := range lib.series {
		if managed(sh.Tags, lib.forTV.Tag) {
			aired := sh.FirstAired != nil && !sh.FirstAired.After(s.now())
			titles = append(titles, wanted{
				kindShow, sh.ID, sh.Title, sh.Added, aired, sh.Statistics.Files > 0,
				func() (time.Time, error) { return s.sonarr.FirstFile(ctx, sh.ID) }, 0, sh.TVDB,
			})
		}
	}
	waits, err := s.store.Waits(ctx)
	if err != nil {
		s.log.Error("could not read the waits", "err", err)
		return
	}
	for _, t := range titles {
		// Only one of the IDs is set.
		ctx := s.forID(ctx, t.kind, t.tmdb+t.tvdb, t.title)
		if s.dry(ctx) {
			continue
		}
		wait, known := waits[s.key(ctx, t.kind, t.id)]
		if !wait.Ready.IsZero() {
			continue
		}
		if err := s.logWait(ctx, t, known); err != nil {
			s.log.Error("could not record a wait", "title", t.title, "err", err)
		}
	}
}

func (s *Supervisor) logWait(ctx context.Context, t wanted, known bool) error {
	key := s.key(ctx, t.kind, t.id)
	switch {
	case t.ready && !known:
		return nil // it was here before anyone waited for it
	case t.ready:
		at, err := t.fileAt()
		if err != nil {
			return err
		}
		if at.IsZero() {
			at = s.now()
		}
		// Before the wait ends, as it only does once.
		if s.cfg.HomeAssistant.URL != "" {
			err := s.store.Announce(ctx, store.Event{
				At: s.now(), Key: key, What: eventReady, Kind: t.kind, Title: t.title, Message: "Ready to watch", TMDB: t.tmdb, TVDB: t.tvdb,
			})
			if err != nil {
				return err
			}
		}
		return s.store.EndWait(ctx, key, at)
	case !t.out || !known && t.added.IsZero():
		return s.store.StartWait(ctx, key, t.title, s.now())
	case !known:
		return s.store.StartWait(ctx, key, t.title, t.added)
	}
	return nil
}
