package supervisor

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// Without a full view of the library, a pass must change nothing at all.
func TestUnreadableLibraryStopsThePass(t *testing.T) {
	t.Parallel()
	for _, call := range []string{"GET movie", "GET series", "GET tag", "GET qualityprofile", "GET rootfolder"} {
		t.Run(call, func(t *testing.T) {
			broken := map[string]bool{call: true}
			r := &fakeArr{titles: []obj{movie(1, nil), movie(2, nil)}, broken: broken, single: map[string][]obj{"movie": {release("a", 50)}}}
			s := &fakeArr{titles: []obj{series(1, nil), series(2, nil)}, broken: broken}
			if err := newHarness(t, r, s, []string{"m1", "s1", "m3"}, nil).Pass(context.Background()); err == nil {
				t.Error("no error")
			}
			for _, f := range []*fakeArr{r, s} {
				equal(t, "writes", f.writes, nil)
				equal(t, "grabs", f.grabs, nil)
			}
		})
	}
}

func TestOneAppFailingDoesNotStopTheOther(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil)}, broken: map[string]bool{"GET queue": true}}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil)}, single: map[string][]obj{"1": {release("e1", 50, 1)}}}
	if err := newHarness(t, r, s, []string{"m1", "s1"}, nil).Pass(context.Background()); err == nil {
		t.Error("no error, so the health check would not notice")
	}
	equal(t, "grabs", s.grabs, []string{"e1"})
}

func TestFailedAddIsTriedAgain(t *testing.T) {
	t.Parallel()
	r := &fakeArr{broken: map[string]bool{"POST movie": true}}
	h := newHarness(t, r, nil, []string{"m1", "m2"}, nil)
	h.pass(t)
	equal(t, "writes", r.writes, nil)
	r.broken = nil
	h.pass(t)
	equal(t, "writes once back", r.writes, []string{"POST movie", "POST movie"})
}

func TestShowThatSonarrDoesNotKnow(t *testing.T) {
	t.Parallel()
	s := &fakeArr{unknown: true}
	h := newHarness(t, nil, s, []string{"s1"}, nil)
	h.pass(t)
	equal(t, "writes", s.writes, nil)
}

// A search that went wrong is due again long before one that found nothing.
func TestRetriesSoonAfterAFailure(t *testing.T) {
	t.Parallel()
	good := map[string][]obj{"movie": {release("a", 50)}, "1": {release("e1", 50, 1)}}
	for name, calls := range map[string][]string{
		"history": {"GET history/movie", "GET history/series"},
		"search":  {"GET release"},
		"grab":    {"POST release"},
	} {
		t.Run(name, func(t *testing.T) {
			broken := map[string]bool{}
			for _, b := range calls {
				broken[b] = true
			}
			r := &fakeArr{titles: []obj{movie(1, nil)}, single: good, broken: broken}
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil)}, single: good, broken: broken}
			h := newHarness(t, r, s, []string{"m1", "s1"}, nil)
			h.pass(t)
			equal(t, "movie grabs while down", r.grabs, nil)
			equal(t, "episode grabs while down", s.grabs, nil)

			r.broken, s.broken = nil, nil
			h.clock = h.clock.Add(retryFailed)
			h.pass(t)
			equal(t, "movie grabs", r.grabs, []string{"a"})
			equal(t, "episode grabs", s.grabs, []string{"e1"})
		})
	}
}

// A search that is too slow asks every indexer again each time, so it isn't tried again soon.
func TestLeavesASearchThatIsTooSlow(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil, &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil)}}, []string{"s1"}, nil)
	h.Supervisor.sonarr.SearchTimeout = 30 * time.Millisecond
	var searches atomic.Int32 // as the app is still at it when the test goes on
	h.sonarr.onSearch = func() {
		searches.Add(1)
		time.Sleep(60 * time.Millisecond)
	}
	_ = h.Pass(t.Context()) // which says so
	tries := searches.Load()
	h.clock = h.clock.Add(2 * retryFailed)
	h.pass(t)
	if tries == 0 || searches.Load() != tries {
		t.Errorf("searched %d times, and %d after a while", tries, searches.Load())
	}
}

func TestStoppingMidSearchDoesNotCostTheWait(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {release("a", 50)}}}
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	r.onSearch = cancel
	if err := h.Pass(ctx); err == nil {
		t.Error("no error from a pass that was stopped")
	}
	equal(t, "grabs", r.grabs, nil)
	r.onSearch = nil
	h.clock = h.clock.Add(retryFailed)
	h.pass(t)
	equal(t, "grabs after a restart", r.grabs, []string{"a"})
}

func TestBrokenDatabaseGrabsNothing(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil), movie(2, nil)}, single: map[string][]obj{"movie": {release("a", 50)}}}
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	// Without its record of searches it would search for everything on every pass.
	if err := h.Pass(context.Background()); err == nil {
		t.Error("no error")
	}
	equal(t, "searches", r.searches, nil)
	equal(t, "writes", r.writes, nil)
}

func TestSearchBudgetLeavesTheRestDue(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil), movie(2, nil), movie(3, nil)}}
	h := newHarness(t, r, nil, []string{"m1", "m2", "m3"}, nil)
	r.onSearch = func() { h.clock = h.clock.Add(searchBudget / 2) }
	h.pass(t)
	equal(t, "first pass", r.searches, []string{"movieId=1", "movieId=2"})
	h.pass(t)
	equal(t, "second pass", r.searches[2:], []string{"movieId=3"})
}

func TestGivesUpOnATitleAfterAFewFailedGrabs(t *testing.T) {
	t.Parallel()
	r := &fakeArr{
		titles: []obj{movie(1, nil)},
		single: map[string][]obj{"movie": {release("a", 50), release("b", 50), release("c", 50), release("d", 50)}},
		refuse: map[string]bool{"a": true, "b": true, "c": true, "d": true},
	}
	newHarness(t, r, nil, []string{"m1"}, nil).pass(t)
	equal(t, "grabs", r.grabs, []string{"a", "b", "c"})
}

func TestIgnoresWhatTheAppsInUseCannotHandle(t *testing.T) {
	t.Parallel()
	r := &fakeArr{}
	newHarness(t, r, nil, []string{"s5", "m1"}, func(c *config.Config) { c.Sonarr = config.Arr{} }).pass(t)
	equal(t, "writes", r.writes, []string{"POST movie"})
}

func TestOldDecisionsArePruned(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {release("a", 50)}}}
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	h.pass(t)
	r.titles = []obj{movie(1, obj{"hasFile": true})}
	h.clock = h.clock.Add(keepDecisions + time.Hour)
	h.pass(t)
	left, err := h.store.Decisions(context.Background(), 10)
	if err != nil || len(left) > 0 {
		t.Errorf("left %v, error %v", left, err)
	}
}
