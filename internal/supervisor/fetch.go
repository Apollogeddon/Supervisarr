package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// fetch finds releases for managed titles that are missing files, newest title first.
func (s *Supervisor) fetch(ctx context.Context, lib *library) error {
	deadline := s.now().Add(searchBudget)
	// Those that are only tried out mustn't take the time of the rest.
	groups := []bool{s.cfg.DryRun}
	if s.limits().On {
		groups = []bool{false, true}
	}
	// A problem with one app doesn't hold up the other.
	var errs []error
	for _, dry := range groups {
		if s.radarr != nil && !lib.forMovies.full {
			if err := s.fetchMovies(ctx, lib, dry, deadline); err != nil {
				errs = append(errs, fmt.Errorf("radarr: %w", err))
			}
		}
		if s.sonarr != nil && !lib.forTV.full {
			if err := s.fetchShows(ctx, lib, dry, deadline); err != nil {
				errs = append(errs, fmt.Errorf("sonarr: %w", err))
			}
		}
	}
	// After the streams, as someone may be waiting for those.
	if err := s.findSeasons(ctx, lib, deadline); err != nil {
		errs = append(errs, fmt.Errorf("sonarr: %w", err))
	}
	return errors.Join(errs...)
}

func (s *Supervisor) fetchMovies(ctx context.Context, lib *library, dry bool, deadline time.Time) (err error) {
	movies := slices.DeleteFunc(slices.Clone(lib.movies), func(m arr.Movie) bool {
		return !managed(m.Tags, lib.forMovies.Tag) || m.HasFile || !m.IsAvailable || s.dry(s.forTitle(ctx, kindFilm, m.Details)) != dry
	})
	if len(movies) == 0 {
		return nil
	}
	slices.SortStableFunc(movies, func(a, b arr.Movie) int { return b.Added.Compare(a.Added) })
	if s.delay, err = s.radarr.Delay(ctx, lib.forMovies.Tag); err != nil {
		return err
	}
	queued, err := s.radarr.QueuedMovies(ctx)
	if err != nil {
		return err
	}
	for _, m := range movies {
		s.swapsInPass(ctx)
		if !s.now().Before(deadline) {
			return nil
		}
		ctx := s.forTitle(ctx, kindFilm, m.Details)
		if off, err := s.turningOff(ctx, kindFilm, m.ID); err != nil || off {
			continue
		}
		if seen, err := s.filmSeen(ctx, m); err != nil || seen {
			if err != nil {
				s.log.Error("could not tell whether a film was watched", "title", m.Title, "err", err)
			}
			continue
		}
		if wait, err := s.fromCollection(ctx, m); err != nil || wait {
			if err != nil {
				s.log.Error("could not get a film from a collection", "title", m.Title, "err", err)
			}
			continue
		}
		if queued.Has(m.ID) {
			continue
		}
		if swapping, err := s.swappingNow(ctx, kindFilm, m.ID); err != nil || swapping[0] {
			continue
		}
		if known, err := s.filesKnown(ctx, &s.radarr.Client, m.ID, m.Added); err != nil || !known {
			s.notYet(m.Title, err)
			continue
		}
		if err := s.fetchMovie(ctx, m); err != nil {
			s.log.Error("could not search", "title", m.Title, "err", err)
		}
	}
	return ctx.Err()
}

const (
	// scanWait is how many seconds an app gets to look for the files of a new title, before the next pass asks again.
	scanWait = 30
	// scanFor is how old a title is that it surely did that for.
	scanFor = time.Hour
)

// filesKnown reports whether an app knows by now which files it has of a title. One that is put back on the watchlist has
// its old ones, and would be downloaded over them.
func (s *Supervisor) filesKnown(ctx context.Context, c *arr.Client, id int, added time.Time) (bool, error) {
	if s.now().Sub(added) >= scanFor {
		return true, nil
	}
	for try := 0; ; try++ {
		scanning, err := c.Scanning(ctx, id)
		if err != nil || !scanning || try == scanWait {
			return !scanning, err
		}
		if err := s.sleep(ctx, time.Second); err != nil {
			return false, err
		}
	}
}

func (s *Supervisor) notYet(title string, err error) {
	if err != nil {
		s.log.Error("could not see whether a new title has files already", "title", title, "err", err)
		return
	}
	s.log.Info("its app is still looking for the files of a new title, searching for it later", "title", title)
}

func (s *Supervisor) fetchMovie(ctx context.Context, m arr.Movie) (err error) {
	key := s.key(ctx, "movie", m.ID)
	if due, err := s.due(ctx, key, nil); err != nil || !due {
		return err
	}
	if err := s.store.SetSearched(ctx, key, s.now()); err != nil {
		return err
	}
	defer func() {
		if err != nil && !errors.Is(err, arr.ErrTooSlow) {
			s.retrySoon(ctx, key, nil)
		}
	}()
	since, err := s.store.WantedAgain(ctx, key)
	if err != nil {
		return err
	}
	deleted, err := s.radarr.MovieHadFile(ctx, m.ID, since)
	if err != nil {
		return err
	}
	if deleted {
		return nil
	}
	target := store.Target{Kind: kindFilm, ID: m.ID, Title: m.Title}
	found, without, err := s.search(ctx, kindFilm, func() ([]arr.Release, error) { return s.searchMovie(ctx, m.ID, m.Profile) })
	if err != nil {
		s.logSearch(ctx, target, nil, 0, 0, err)
		return err
	}
	if found, err = s.withoutSwapped(ctx, kindFilm, m.ID, found); err != nil {
		return err
	}
	if found, err = s.collections(ctx, m, found); err != nil {
		return err
	}
	ranked := rank(found, s.cfg.Releases.MinSeeders)
	if len(ranked) > 0 {
		// A search can take minutes, and the library was read before it.
		if m, err = s.radarr.Movie(ctx, m.ID); err != nil || m.HasFile {
			return err
		}
	}
	failed := 0
	for _, r := range ranked {
		if failed == maxFailedGrabs {
			break
		}
		if s.lacks(ctx, target, r) {
			continue
		}
		err := s.grab(ctx, &s.radarr.Client, target, r, "")
		if err == nil {
			s.logSearch(ctx, target, found, 1, failed, nil)
			return nil
		}
		failed++
		if errors.Is(err, errUnheard) {
			// Another would be a second copy.
			s.logSearch(ctx, target, found, 0, failed, nil)
			s.retrySoon(ctx, key, nil)
			return s.act(ctx, "wait", kindFilm, m.Title, "Radarr didn't answer, so "+r.Title+" may be on its way", nil)
		}
	}
	s.logSearch(ctx, target, found, 0, failed, nil)
	if failed > 0 {
		s.retrySoon(ctx, key, nil)
	}
	s.noteWithout(key, kindFilm, without)
	return s.nothing(ctx, kindFilm, m.Title, len(found), failed)
}

func (s *Supervisor) fetchShows(ctx context.Context, lib *library, dry bool, deadline time.Time) (err error) {
	shows := slices.DeleteFunc(slices.Clone(lib.series), func(sh arr.Series) bool {
		return !managed(sh.Tags, lib.forTV.Tag) || lib.letGo[titleKey{kindShow, sh.ID}] || s.dry(s.forTitle(ctx, kindShow, sh.Details)) != dry
	})
	if len(shows) == 0 {
		return nil
	}
	slices.SortStableFunc(shows, func(a, b arr.Series) int { return b.Added.Compare(a.Added) })
	if s.delay, err = s.sonarr.Delay(ctx, lib.forTV.Tag); err != nil {
		return err
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return err
	}
	for _, sh := range shows {
		s.swapsInPass(ctx)
		if !s.now().Before(deadline) {
			return nil
		}
		if off, err := s.turningOff(s.forTitle(ctx, kindShow, sh.Details), kindShow, sh.ID); err != nil || off {
			continue
		}
		if known, err := s.filesKnown(ctx, &s.sonarr.Client, sh.ID, sh.Added); err != nil || !known {
			s.notYet(sh.Title, err)
			continue
		}
		if err := s.fetchShow(s.forTitle(ctx, kindShow, sh.Details), sh, queued, deadline); err != nil {
			s.log.Error("could not search", "title", sh.Title, "err", err)
		}
	}
	return ctx.Err()
}

func (s *Supervisor) fetchShow(ctx context.Context, sh arr.Series, queued arr.Queue, deadline time.Time) error {
	episodes, err := s.sonarr.Episodes(ctx, sh.ID)
	if err != nil {
		return err
	}
	from, err := s.upTo(ctx, sh.ID)
	if err != nil {
		return err
	}
	asked, err := s.store.Asks(ctx, s.key(ctx, kindShow, sh.ID))
	if err != nil {
		return err
	}
	seen, err := s.seen(ctx, sh.ID)
	if err != nil {
		return err
	}
	missing := s.plan(episodes, nil, asked, seen, from).missing
	s.logProgress(sh.Title, from, missing)
	// The history only matters when something is missing, which for most shows nothing is.
	if len(missing) == 0 {
		return nil
	}
	had, asked, err := s.hadAndAsked(ctx, sh.ID)
	if err != nil {
		return err
	}
	p := s.plan(episodes, had, asked, seen, from)

	// By season, in the order they're watched.
	var order []int
	due := map[int][]arr.Episode{}
	first := map[int]bool{} // seasons with an episode that hasn't been searched for before
	need := map[int]bool{}
	swapping, err := s.swappingNow(ctx, kindShow, sh.ID)
	if err != nil {
		return err
	}
	for _, e := range p.missing {
		if !queued.Has(e.ID) && !swapping[e.ID] {
			need[e.ID] = true
		}
	}
	if err := s.recallPacks(ctx, sh, episodes, queued, need); err != nil {
		s.log.Warn("could not look for packs from before", "title", sh.Title, "err", err)
	}
	if err := s.fromPacks(ctx, sh, p.missing, need); err != nil {
		return err
	}
	for _, e := range p.missing {
		if !need[e.ID] {
			continue
		}
		ok, err := s.due(ctx, s.key(ctx, "episode", e.ID), e.Aired)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if len(due[e.Season]) == 0 {
			order = append(order, e.Season)
		}
		due[e.Season] = append(due[e.Season], e)
		last, err := s.store.LastSearch(ctx, s.key(ctx, "episode", e.ID))
		if err != nil {
			return err
		}
		first[e.Season] = first[e.Season] || last.IsZero()
	}
	packs, unheard := map[string]arr.Release{}, map[int]bool{}
	defer func() {
		for _, e := range p.missing {
			if unheard[e.ID] {
				s.retrySoon(ctx, s.key(ctx, "episode", e.ID), e.Aired)
			}
		}
	}()
	for _, n := range order {
		if !s.now().Before(deadline) {
			return nil
		}
		// A series pack for an earlier season may have covered some of this one.
		episodes := slices.DeleteFunc(due[n], func(e arr.Episode) bool { return !need[e.ID] })
		if len(episodes) == 0 {
			continue
		}
		want := season{
			wanted: map[int]bool{}, deleted: p.deleted, packs: s.worthIt(len(episodes), p.aired[n]), need: need, found: packs, unheard: unheard,
			part:   s.ahead() > 0 && len(episodes) < p.aired[n],
			choosy: s.ahead() > 0 && first[n],
			choose: s.torrents != nil, min: s.cfg.Releases.MinSeeders,
			// A season that is still airing is hardly ever in a pack, and is searched every week.
			whole:    len(episodes) > 1 || s.torrents != nil && p.aired[n] > 1 && !p.airing[n],
			packOnly: s.torrents != nil && p.aired[n] > 1 && !p.airing[n],
		}
		if err := s.fetchSeason(ctx, sh, n, episodes, want, deadline); err != nil {
			return err
		}
	}
	return nil
}

// logProgress notes where the user is up to in a show and what that leaves to get, once until it changes.
func (s *Supervisor) logProgress(title string, from store.Place, missing []arr.Episode) {
	if s.ahead() == 0 {
		return
	}
	at := "the start"
	if from.Season > 0 {
		at = fmt.Sprintf("S%02dE%02d", from.Season, from.Episode)
		if from.Seen {
			at = "after " + at
		}
	}
	var get []string
	for _, e := range missing {
		get = append(get, fmt.Sprintf("S%02dE%02d", e.Season, e.Number))
	}
	next := cmp.Or(strings.Join(get, " "), "nothing")
	if state := at + ", " + next; s.progress[title] != state {
		s.progress[title] = state
		s.log.Info("show progress", "title", title, "from", at, "missing", next)
	}
}

func (s *Supervisor) plan(episodes []arr.Episode, had map[int]bool, asked map[int]time.Time, seen map[int]bool, from store.Place) plan {
	return planEpisodes(episodes, had, asked, seen, from, s.ahead(), s.now())
}

func (s *Supervisor) fetchSeason(ctx context.Context, sh arr.Series, n int, episodes []arr.Episode, want season, deadline time.Time) error {
	left, failed := map[int]bool{}, map[string]bool{}
	var without []string
	for _, e := range episodes {
		want.wanted[e.ID], left[e.ID] = true, true
	}
	if want.whole {
		target := store.Target{Kind: kindShow, ID: sh.ID, Title: sh.Title, Season: n}
		releases, off, err := s.search(ctx, kindShow, func() ([]arr.Release, error) { return s.searchSeason(ctx, sh.ID, n, sh.Profile) })
		// Sonarr searches an airing anime season episode by episode, which can run too long;
		// each episode is then searched for below.
		if err != nil && (!errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil) {
			s.logSearch(ctx, target, nil, 0, 0, err)
			return err
		}
		searched := err
		without = off
		if releases, err = s.usable(ctx, sh.ID, want.need, want.withPacks(releases)); err != nil {
			return err
		}
		// A search for each episode is too much for a whole season that was asked for.
		few := len(episodes) <= s.ahead()
		if few && (want.needsSpare(releases, left, s.cfg.Releases.MinSeeders) || want.disliked(releases, left, s.cfg.Releases.MinSeeders)) {
			return s.fetchFew(ctx, target, sh.Profile, episodes, want, left, releases, without)
		}
		grabbed := s.grabSeason(ctx, target, want, left, failed, releases)
		s.logSearch(ctx, target, releases, grabbed, len(failed), searched)
	}
	for _, e := range episodes {
		key := s.key(ctx, "episode", e.ID)
		if !left[e.ID] {
			if err := s.store.SetSearched(ctx, key, s.now()); err != nil {
				return err
			}
			continue
		}
		if want.packOnly {
			if err := s.waitForPack(ctx, sh.Title, e, len(failed) > 0); err != nil {
				return err
			}
			s.noteWithout(key, kindShow, without)
			continue
		}
		if !s.now().Before(deadline) {
			continue // not searched for on its own yet, so it stays due
		}
		if err := s.store.SetSearched(ctx, key, s.now()); err != nil {
			return err
		}
		target := store.Target{Kind: kindShow, ID: sh.ID, Title: sh.Title, Season: n, Episode: e.Number}
		releases, off, err := s.search(ctx, kindShow, func() ([]arr.Release, error) { return s.searchEpisode(ctx, e.ID, sh.Profile) })
		if err != nil {
			s.logSearch(ctx, target, nil, 0, 0, err)
			if !errors.Is(err, arr.ErrTooSlow) {
				s.retrySoon(ctx, key, e.Aired)
			}
			return err
		}
		if releases, err = s.usable(ctx, sh.ID, want.need, want.withPacks(releases)); err != nil {
			return err
		}
		before := len(failed)
		grabbed := s.grabSeason(ctx, target, want, left, failed, releases)
		s.logSearch(ctx, target, releases, grabbed, len(failed)-before, nil)
		if left[e.ID] {
			if len(failed) > 0 {
				s.retrySoon(ctx, key, e.Aired)
			}
			s.noteWithout(key, kindShow, union(without, off))
			if err := s.nothing(ctx, kindShow, episodeName(sh.Title, e), len(releases), len(failed)); err != nil {
				return err
			}
		}
	}
	return nil
}

// waitForPack notes that no pack had an episode of a season that is over.
func (s *Supervisor) waitForPack(ctx context.Context, title string, e arr.Episode, failed bool) error {
	why := "no usable pack has it, and single episodes are only taken while a season airs"
	if failed {
		why = "the packs with it could not be grabbed, or had the wrong files"
	}
	if err := s.searched(ctx, []arr.Episode{e}, failed); err != nil {
		return err
	}
	return s.act(ctx, "wait", kindShow, episodeName(title, e), why, nil)
}

// fetchFew gets episodes of a season whose own search left some of them to a pack with spare episodes,
// or to a release that Sonarr scores below zero, which is often all it finds that way. It searches for each episode before
// choosing, and takes the pack only when one of them has no release with enough seeders.
// It finishes even when the pass is out of time, as stopping would mean doing the same searches again.
func (s *Supervisor) fetchFew(ctx context.Context, t store.Target, profile int, episodes []arr.Episode, want season, left map[int]bool, releases []arr.Release, without []string) error {
	for _, e := range episodes {
		found, off, err := s.search(ctx, kindShow, func() ([]arr.Release, error) { return s.searchEpisode(ctx, e.ID, profile) })
		if err != nil {
			s.logSearch(ctx, t, nil, 0, 0, err)
			return errors.Join(err, s.searched(ctx, episodes, !errors.Is(err, arr.ErrTooSlow)))
		}
		without = union(without, off)
		for _, r := range found {
			i := slices.IndexFunc(releases, func(have arr.Release) bool { return have.GUID == r.GUID })
			switch {
			case i < 0:
				releases = append(releases, r)
			case !releases[i].Approved:
				releases[i] = r
			}
		}
	}
	// Each search came in the app's order, but not all of them together.
	slices.SortStableFunc(releases, func(a, b arr.Release) int { return arr.Rank(b, a) })
	releases, err := s.usable(ctx, t.ID, want.need, releases)
	if err != nil {
		return err
	}
	want.settled = !want.covered(releases, left, s.cfg.Releases.MinSeeders)
	failed := map[string]bool{}
	grabbed := s.grabSeason(ctx, t, want, left, failed, releases)
	s.logSearch(ctx, t, releases, grabbed, len(failed), nil)
	for _, e := range episodes {
		if left[e.ID] {
			s.noteWithout(s.key(ctx, "episode", e.ID), kindShow, without)
			if err := s.nothing(ctx, kindShow, episodeName(t.Title, e), len(releases), len(failed)); err != nil {
				return err
			}
		}
	}
	return s.searched(ctx, episodes, len(left) > 0 && len(failed) > 0)
}

// searched notes that episodes were searched for, and with again that they should be tried again soon.
func (s *Supervisor) searched(ctx context.Context, episodes []arr.Episode, again bool) error {
	for _, e := range episodes {
		key := s.key(ctx, "episode", e.ID)
		if err := s.store.SetSearched(ctx, key, s.now()); err != nil {
			return err
		}
		if again {
			s.retrySoon(ctx, key, e.Aired)
		}
	}
	return nil
}

// grabSeason grabs releases, best first, and takes the episodes they cover out of left. It adds
// those that fail to failed, so that a later search doesn't try them again, and returns how many
// it grabbed.
func (s *Supervisor) grabSeason(ctx context.Context, t store.Target, want season, left map[int]bool, failed map[string]bool, releases []arr.Release) int {
	grabbed := 0
	ranked := rank(releases, s.cfg.Releases.MinSeeders)
	if want.choose {
		ranked = want.packsFirst(ranked, left)
	}
	for len(left) > 0 && len(failed) < maxFailedGrabs {
		r, ok := want.next(ranked, left, s.cfg.Releases.MinSeeders, failed)
		if !ok {
			break
		}
		if s.lacks(ctx, t, r) {
			ranked = slices.DeleteFunc(ranked, func(x arr.Release) bool { return x.GUID == r.GUID })
			continue
		}
		because := ""
		switch {
		case s.ahead() == 0 || !want.extra(r):
		case want.packOnly || want.chosen(r):
			because = "best pack with enough seeders"
		default:
			because = "pack, as not every episode has a release of its own with enough seeders"
		}
		if err := s.grab(ctx, &s.sonarr.Client, t, r, because); err != nil {
			failed[r.GUID] = true
			if !errors.Is(err, errUnheard) {
				continue
			}
			// Another would be a second copy, so what it has waits as if it was grabbed.
			for _, e := range r.Episodes {
				want.unheard[e.ID] = true
			}
		} else {
			grabbed++
		}
		if r.Wanted != nil {
			s.cover(ctx, r.Wanted, left, want.need)
			continue
		}
		for _, e := range r.Episodes {
			delete(left, e.ID)
			delete(want.need, e.ID)
		}
	}
	return grabbed
}

func (s *Supervisor) grab(ctx context.Context, c *arr.Client, t store.Target, r arr.Release, because string) error {
	why := cmp.Or(because, "best release with enough seeders")
	if r.Seeders < s.cfg.Releases.MinSeeders && because != youChose {
		why = "most seeders, as no release has enough"
	}
	send := func() error { return c.Grab(ctx, r) }
	switch {
	case r.Films:
		why = "a collection with it, as it has no release of its own with enough seeders"
		send = func() error { return s.grabFilms(ctx, t, r) }
	case r.Wanted != nil:
		why += fmt.Sprintf(", for %d of its %d episodes", len(r.Wanted), len(r.Episodes))
		send = func() error { return s.sonarr.GrabWanted(ctx, r, t.ID) }
	}
	do := send
	if because != youChose { // a swap looks for its download by itself
		do = func() error { return s.grabOnce(ctx, t.Kind, t.ID, r, send) }
	}
	var had func(string) bool
	err := func() error {
		// Nothing removes an old copy between a look at what the client has and the grab of it.
		s.useLock.Lock()
		defer s.useLock.Unlock()
		if going, err := s.beingRemoved(ctx, t.Kind, t.ID); err != nil || going {
			return cmp.Or(err, errRemoved)
		}
		if !s.dry(ctx) && s.torrents != nil && r.Protocol != "usenet" {
			if had = s.before(ctx, r); r.Hash != "" {
				if err := s.noteTorrent(ctx, r.Hash, had(r.Hash)); err != nil {
					return err
				}
			}
		}
		return s.act(ctx, "grab", t.Kind, t.Title, fmt.Sprintf("%s: %s (%d seeders)", why, r.Title, r.Seeders), do)
	}()
	if err != nil || s.dry(ctx) {
		return err
	}
	s.logGrab(ctx, t, r)
	return s.settle(ctx, t, r, had)
}

// tooNew is why a release that the app's delay profile holds back is turned down.
const tooNew = "Posted too recently for your delay profile"

// search runs a search of a pass.
func (s *Supervisor) search(ctx context.Context, kind string, do func() ([]arr.Release, error)) ([]arr.Release, []string, error) {
	return s.searchWith(ctx, kind, s.delay, do)
}

// searchWith runs a search once enough time has passed since the one before, whoever asked for that. without is the
// indexers that it went without, so what it didn't find may still be there.
func (s *Supervisor) searchWith(ctx context.Context, kind string, delay arr.Delay, do func() ([]arr.Release, error)) (releases []arr.Release, without []string, err error) {
	select {
	case s.searching <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() { <-s.searching }()
	if wait := s.cfg.Releases.SearchGap - s.now().Sub(s.searchedAt); wait > 0 {
		if err := s.sleep(ctx, wait); err != nil {
			return nil, nil, err
		}
	}
	defer func() { s.searchedAt = s.now() }()
	before, pausedErr := s.readPaused(ctx, kind)
	if releases, err = do(); err != nil {
		return nil, nil, err
	}
	// The search itself can have one paused.
	after, afterErr := s.readPaused(ctx, kind)
	if without = union(before, after); pausedErr != nil || afterErr != nil {
		s.log.Debug("could not see whether an indexer is paused", "err", errors.Join(pausedErr, afterErr))
	}
	for i, r := range releases {
		// The app leaves this to whoever asked for the search.
		if delay.Holds(r) {
			releases[i].Approved = false
			releases[i].Rejections = append([]string{tooNew}, r.Rejections...)
		}
	}
	return releases, without, nil
}

// sleep waits for d, or until ctx is done.
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// nothing records that a search came to nothing.
func (s *Supervisor) nothing(ctx context.Context, kind, name string, found, failed int) error {
	reason := fmt.Sprintf("no usable release among %d found", found)
	if failed > 0 {
		reason = fmt.Sprintf("%d of the %d releases found could not be grabbed, or had the wrong files", failed, found)
	}
	return s.act(ctx, "wait", kind, name, reason, nil)
}

// key names a search. A dry run keeps its own, so it doesn't delay the first real search.
func (s *Supervisor) key(ctx context.Context, kind string, id int) string {
	if s.dry(ctx) {
		kind = "dry-run/" + kind
	}
	return fmt.Sprintf("%s/%d", kind, id)
}

// due reports whether it's time to search for key again. aired is nil for a movie.
func (s *Supervisor) due(ctx context.Context, key string, aired *time.Time) (bool, error) {
	last, err := s.store.LastSearch(ctx, key)
	if err != nil {
		return false, err
	}
	since := s.now().Sub(last)
	if p, ok := s.waitsFor(key); ok && since >= retryFailed && s.back(ctx, p.kind, p.without) {
		s.noteWithout(key, p.kind, nil)
		return true, nil
	}
	return since >= s.wait(aired), nil
}

// wait is how long to leave between searches.
func (s *Supervisor) wait(aired *time.Time) time.Duration {
	if aired != nil && s.now().Sub(*aired) < newFor {
		return s.cfg.Releases.RetryNew
	}
	return s.cfg.Releases.RetryAfter
}

// retrySoon makes a search due again after retryFailed, because it went wrong rather than came
// to nothing. It still saves when ctx is done, as a restart would otherwise cost the full wait.
func (s *Supervisor) retrySoon(ctx context.Context, key string, aired *time.Time) {
	at := s.now().Add(retryFailed - s.wait(aired))
	if err := s.store.SetSearched(context.WithoutCancel(ctx), key, at); err != nil {
		s.log.Error("could not save a retry", "search", key, "err", err)
	}
}
