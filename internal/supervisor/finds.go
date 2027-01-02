package supervisor

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Sonarr's own search leaves out the indexers that are only for searches by hand. So supervisarr looks for the seasons
// of a download itself, and sends Sonarr the best pack. Sonarr looks for a season that has some episodes, or no pack.

// findLater notes the seasons of a download that the next pass is to look for.
func (s *Supervisor) findLater(ctx context.Context, show int, seasons []int) error {
	for _, n := range seasons {
		if err := s.store.AddFind(ctx, store.Find{Show: show, Season: n}); err != nil {
			return err
		}
	}
	return nil
}

// findSeasons looks for the seasons that were noted, for as long as a pass may search, but for one at least.
func (s *Supervisor) findSeasons(ctx context.Context, lib *library, deadline time.Time) error {
	finds, err := s.store.Finds(ctx)
	if err != nil || len(finds) == 0 || s.sonarr == nil {
		return err
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return err
	}
	searched := false
	for _, f := range finds {
		if searched && !s.now().Before(deadline) {
			return nil
		}
		s.swapsInPass(ctx)
		i := slices.IndexFunc(lib.series, func(sh arr.Series) bool { return sh.ID == f.Show })
		if i >= 0 && !managed(lib.series[i].Tags, lib.forTV.Tag) {
			sh := lib.series[i]
			ctx := s.forTitle(ctx, kindShow, sh.Details)
			if s.dry(ctx) {
				continue
			}
			// It may have been turned on since the pass read them.
			var did bool
			key := s.findKey(ctx, sh.ID, f.Season)
			if p, ok := s.waitsFor(key); ok {
				if !s.back(ctx, p.kind, p.without) {
					continue
				}
				s.noteWithout(key, p.kind, nil)
			}
			fresh, err := s.sonarr.One(ctx, sh.ID)
			if err == nil {
				did, err = s.findSeason(ctx, fresh, f.Season, queued)
			}
			if searched = searched || did; err != nil {
				s.log.Error("could not look for a season, trying again later", "title", sh.Title, "season", f.Season, "err", err)
				continue
			}
			if _, ok := s.waitsFor(key); ok {
				continue // once more when they are back
			}
		}
		if err := s.store.DropFind(ctx, f); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// findSeason gets what is missing of a season, and reports whether it searched for that itself.
func (s *Supervisor) findSeason(ctx context.Context, sh arr.Series, n int, queued arr.Queue) (searched bool, err error) {
	episodes, err := s.sonarr.Episodes(ctx, sh.ID)
	if err != nil {
		return false, err
	}
	need, whole := map[int]bool{}, true
	var without []string
	for _, e := range episodes {
		if e.Season != n {
			continue
		}
		wanted := s.isOut(e) && !e.HasFile && e.Monitored && sh.Monitored && !queued.Has(e.ID)
		if wanted {
			need[e.ID] = true
		}
		whole = whole && wanted
	}
	if len(need) == 0 {
		return false, nil
	}
	// A pack for part of a season would bring back what was deleted, or is there.
	if whole && len(need) > 1 {
		searched = true
		var done bool
		if done, without, err = s.findPack(ctx, sh, n, need); err != nil || done {
			return true, err
		}
	}
	// Sonarr's own search goes without them too.
	if off, err := s.lately(ctx, kindShow); err == nil {
		without = union(without, off)
	}
	s.noteWithout(s.findKey(ctx, sh.ID, n), kindShow, without)
	return searched, s.sonarr.StartSeasonSearch(ctx, sh.ID, n)
}

func (s *Supervisor) findKey(ctx context.Context, show, season int) string {
	return s.key(ctx, "find/"+strconv.Itoa(season), show)
}

// findPack grabs the best pack of a season, and reports whether there is nothing more to do for it.
func (s *Supervisor) findPack(ctx context.Context, sh arr.Series, n int, need map[int]bool) (done bool, without []string, err error) {
	target := store.Target{Kind: kindShow, ID: sh.ID, Title: sh.Title, Season: n}
	delay, err := s.sonarr.DelayFor(ctx, sh.Tags)
	if err != nil {
		return false, nil, err
	}
	found, without, err := s.searchWith(ctx, kindShow, delay, func() ([]arr.Release, error) { return s.searchFor(ctx, kindShow, sh.ID, n, 0) })
	if err == nil {
		found, err = s.withoutSwapped(ctx, kindShow, sh.ID, found)
	}
	if err != nil {
		s.logSearch(ctx, target, nil, 0, 0, err)
		s.log.Warn("could not search for a season, leaving it to Sonarr", "title", sh.Title, "season", n, "err", err)
		return false, without, ctx.Err()
	}
	packs := packsOf(found, need, s.cfg.Releases.MinSeeders)
	if len(packs) > 0 {
		// A search can take minutes, in which Sonarr may have found some by itself.
		queued, err := s.sonarr.QueuedEpisodes(ctx)
		if err != nil {
			return false, nil, err
		}
		for id := range need {
			if queued.Has(id) {
				return false, without, nil
			}
		}
	}
	failed := 0
	for _, r := range packs {
		if failed == maxFailedGrabs {
			break
		}
		err := s.sendPack(ctx, target, r)
		if err == nil || errors.Is(err, errUnheard) { // another would be a second copy
			s.logSearch(ctx, target, found, 1, failed, nil)
			return true, nil, nil
		}
		if errors.Is(err, errRemoved) {
			return true, nil, nil
		}
		failed++
	}
	s.logSearch(ctx, target, found, 0, failed, nil)
	return false, without, ctx.Err()
}

// packsOf returns the packs that Sonarr approves of with just the episodes in need: those with enough seeders first, and
// then by quality, score and seeders.
func packsOf(found []arr.Release, need map[int]bool, minSeeders int) []arr.Release {
	packs := slices.DeleteFunc(slices.Clone(found), func(r arr.Release) bool {
		has := map[int]bool{}
		for _, e := range r.Episodes {
			if !need[e.ID] {
				return true
			}
			has[e.ID] = true
		}
		return !r.Approved || !r.FullSeason || len(has) < len(need)
	})
	enough := func(r arr.Release) int {
		if r.Seeders >= minSeeders {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(packs, func(a, b arr.Release) int { return cmp.Or(cmp.Compare(enough(b), enough(a)), betterFirst(a, b)) })
	return packs
}

// sendPack has Sonarr grab a pack, which is Sonarr's to look after from there on.
func (s *Supervisor) sendPack(ctx context.Context, t store.Target, r arr.Release) error {
	s.useLock.Lock()
	defer s.useLock.Unlock()
	if going, err := s.beingRemoved(ctx, t.Kind, t.ID); err != nil || going {
		return cmp.Or(err, errRemoved)
	}
	why := "best pack of season " + strconv.Itoa(t.Season) + ": " + r.Title + " (" + strconv.Itoa(r.Seeders) + " seeders)"
	err := s.act(ctx, "grab", t.Kind, t.Title, why, func() error {
		return s.grabOnce(ctx, t.Kind, t.ID, r, func() error { return s.sonarr.Grab(ctx, r) })
	})
	if err == nil {
		s.logGrab(ctx, t, r)
	}
	return err
}
