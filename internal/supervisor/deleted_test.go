package supervisor

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// later is a pass some time after the one before.
func (h *harness) later(t *testing.T, d time.Duration) {
	t.Helper()
	h.clock = h.clock.Add(d)
	h.pass(t)
}

// aListed is a title on the watchlist that its app had at the latest pass.
func aListed(t *testing.T, kind string) (*harness, *fakeArr) {
	t.Helper()
	f := &fakeArr{adds: true, single: map[string][]obj{"movie": {release("a", 50)}, "1": {release("a", 50, 1)}}}
	var h *harness
	if kind == kindFilm {
		f.titles = []obj{movie(1, obj{"title": "Signal Hill", "hasFile": true})}
		h = newHarness(t, f, nil, []string{"m1"}, nil)
	} else {
		f.titles, f.episodes = []obj{series(2, obj{"title": "Signal Hill"})}, []obj{episode(1, obj{"hasFile": true})}
		h = newHarness(t, nil, f, []string{"s2"}, nil)
	}
	f.onAdd = func(o obj) { o["isAvailable"] = true }
	h.pass(t)
	return h, f
}

func added(f *fakeArr) (n int) {
	for _, w := range f.writes {
		if w == "POST movie" || w == "POST series" {
			n++
		}
	}
	return n
}

func TestDoesntAddWhatWasDeletedInItsApp(t *testing.T) {
	t.Parallel()
	for kind, key := range map[string]string{kindFilm: "m1", kindShow: "s2"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			h, f := aListed(t, kind)
			f.titles = nil
			for range 3 {
				h.later(t, 5*time.Minute)
			}
			if added(f) != 0 || len(f.grabs) != 0 || len(f.searches) != 0 {
				t.Errorf("wrote %v, searched %v, grabbed %v", f.writes, f.searches, f.grabs)
			}
			if got := h.reasons(t); strings.Count(got, "not add: ") != 1 {
				t.Errorf("said %s", got)
			}
			h.restarts()
			h.later(t, 5*time.Minute)
			if added(f) != 0 {
				t.Errorf("after a restart: %v", f.writes)
			}
			// It's one title that leaves a watchlist of two, or that would look like a bad answer.
			if err := errors.Join(h.plex.AddToWatchlist(t.Context(), key[:1]+"5"), h.plex.RemoveFromWatchlist(t.Context(), key)); err != nil {
				t.Fatal(err)
			}
			h.later(t, 5*time.Minute)
			f.writes = nil
			if err := h.plex.AddToWatchlist(t.Context(), key); err != nil {
				t.Fatal(err)
			}
			h.later(t, 5*time.Minute)
			if added(f) != 1 {
				t.Errorf("once it's back on the watchlist: %v", f.writes)
			}
		})
	}
}

func TestAddsADeletedTitleThatIsAskedFor(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(2, obj{"title": "Two", "hasFile": true})}, adds: true}
	h := newHarness(t, r, nil, []string{"m2"}, nil)
	h.pass(t)
	r.titles = nil
	h.later(t, 5*time.Minute)
	if _, err := h.Request(t.Context(), kindFilm, 2); err != nil {
		t.Fatal(err)
	}
	h.later(t, 5*time.Minute)
	if added(r) != 1 {
		t.Errorf("wrote %v", r.writes)
	}
}

// The watchlist may be empty because of a bad answer from Plex, and stay so because nothing is on it.
func TestBelievesAnEmptyWatchlistInTime(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		passes, adds int
	}{"for a moment": {1, 0}, "for long": {15, 1}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, f := aListed(t, kindFilm)
			f.titles = nil
			h.later(t, 5*time.Minute)
			if err := h.plex.RemoveFromWatchlist(t.Context(), "m1"); err != nil {
				t.Fatal(err)
			}
			for range c.passes {
				h.later(t, 5*time.Minute)
			}
			if err := h.plex.AddToWatchlist(t.Context(), "m1"); err != nil {
				t.Fatal(err)
			}
			h.later(t, 5*time.Minute)
			h.later(t, 5*time.Minute)
			if got := added(f); got != c.adds {
				t.Errorf("added %d times", got)
			}
		})
	}
}

// An app that leaves out titles costs nothing, and they go on as before once it lists them.
func TestAPartialLibraryAddsNothing(t *testing.T) {
	t.Parallel()
	for name, left := range map[string]int{"empty": 0, "partial": 3} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var keys []string
			r := &fakeArr{adds: true, single: map[string][]obj{"movie": {release("a", 50)}}}
			for id := 1; id <= 15; id++ {
				keys, r.titles = append(keys, "m"+strconv.Itoa(id)), append(r.titles, movie(id, obj{"title": fmt.Sprint("M", id), "hasFile": id != 15}))
			}
			h := newHarness(t, r, nil, keys, nil)
			h.pass(t)
			equal(t, "grabs", r.grabs, []string{"a"})
			all := r.titles
			r.titles = slices.Clone(all[:left])
			for range 3 {
				h.later(t, 5*time.Minute)
			}
			if len(r.writes) != 0 || strings.Contains(h.reasons(t), "not add") {
				t.Errorf("wrote %v, said %s", r.writes, h.reasons(t))
			}
			r.titles = all
			h.later(t, 6*time.Hour)
			equal(t, "grabs once it's all there", r.grabs, []string{"a", "a"})
			if known, err := h.store.Known(t.Context()); err != nil || len(known) != 15 || slices.ContainsFunc(keys, func(k string) bool {
				id, _ := strconv.Atoi(k[1:])
				return known[store.TitleKey{Kind: kindFilm, ID: id}] != store.Known{}
			}) {
				t.Errorf("knows %v, %v", known, err)
			}
		})
	}
}

// supervisarr removes a title itself when it leaves the watchlist, and that isn't a deletion.
func TestAddsATitleAgainThatLeftTheWatchlist(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, obj{"hasFile": true}), movie(2, obj{"hasFile": true})}, adds: true}
	h := newHarness(t, r, nil, []string{"m1", "m2"}, nil)
	h.pass(t)
	if err := h.plex.RemoveFromWatchlist(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	h.later(t, 5*time.Minute)
	if err := h.plex.AddToWatchlist(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	h.later(t, 5*time.Minute)
	equal(t, "writes", r.writes, []string{"DELETE movie/1", "POST movie"})
}

// Radarr looks for the files of a title once it's added, and until then says that it has none.
func TestWaitsForTheFilesOfAnAddedTitle(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		after int // how many looks until it's done
		file  bool
		grabs []string
	}{
		"has its old file": {3, true, nil},
		"has none":         {3, false, []string{"a"}},
		"takes too long":   {1000, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := &fakeArr{adds: true, single: map[string][]obj{"movie": {release("a", 50)}}}
			looks := 0
			r.onAdd = func(o obj) {
				o["isAvailable"], o["added"] = true, testNow
				r.commands = []obj{{"name": "RefreshMovie", "status": "started", "body": obj{"movieIds": []int{7}}}}
			}
			r.onCommands = func() {
				if looks++; looks == c.after {
					r.commands, r.titles[0]["hasFile"] = nil, c.file
				}
			}
			h := newHarness(t, r, nil, []string{"m1"}, nil)
			h.pass(t)
			h.pass(t)
			equal(t, "grabs", r.grabs, c.grabs)
			if c.after == 1000 {
				h.later(t, 2*time.Hour)
				equal(t, "grabs in the end", r.grabs, []string{"a"})
			}
		})
	}
}

func TestLooksAgainForAFileBeforeAGrab(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {release("a", 50)}}}
	r.onSearch = func() { r.titles[0]["hasFile"] = true }
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	h.pass(t)
	equal(t, "grabs", r.grabs, nil)
}

func TestAnEmptyLibraryKeepsWhatIsFollowed(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(4, obj{"tags": []int{}, "monitored": false, "hasFile": true})}}
	h := newHarness(t, r, nil, []string{"m4"}, func(c *config.Config) { c.Watchlist.Follow = config.FollowOn })
	if err := h.store.SetFollow(t.Context(), "movie/4", store.Follow{Kind: kindFilm, ID: 4, Picked: true}); err != nil {
		t.Fatal(err)
	}
	all := r.titles
	for _, titles := range [][]obj{all, nil, all, nil} {
		r.titles = titles
		h.later(t, 40*time.Minute)
	}
	if len(r.writes) != 0 {
		t.Errorf("wrote %v", r.writes)
	}
	h.later(t, 2*time.Hour) // it really went
	if left, err := h.store.Follows(t.Context()); err != nil || len(left) != 0 {
		t.Errorf("still has %v, %v", left, err)
	}
}
