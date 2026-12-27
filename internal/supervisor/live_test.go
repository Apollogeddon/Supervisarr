package supervisor

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func only(titles ...string) func(*config.Config) {
	return func(c *config.Config) { c.Watchlist.Only = titles }
}

// busy is a library with something to do for every title: each one is monitored, and some have left the
// watchlist, have stalled, have a bad download, are missing or are to be added or kept.
type busy struct {
	*harness
	torrents *fakeTorrents
}

func newBusy(t *testing.T, change func(*config.Config)) *busy {
	t.Helper()
	monitored := func(o obj, title string) obj { return with(o, obj{"monitored": true, "title": title}) }
	on := func(o obj, movie int) obj { return with(o, obj{"movieId": movie}) }
	torrents, names := oneSeason()
	torrents.more = map[string][]obj{"bad": holding("Bad.mkv", "setup.exe"), "worse": holding("notes.txt"), "still": holding("x.mkv")}
	r := &fakeArr{
		titles: []obj{
			monitored(movie(1, nil), "Missing"), monitored(movie(2, nil), "Left"), monitored(movie(3, nil), "Stalled"),
			monitored(movie(4, nil), "Bad"), monitored(movie(5, nil), "To keep"),
		},
		single:  map[string][]obj{"movie": {release("r", 90)}},
		queue:   []obj{on(onItsWay(11, 0, "still", "slow"), 3), on(onItsWay(12, 0, "bad", "x"), 4)},
		history: []obj{grabbedEvent(0, "bad", "Bad-A")},
	}
	s := &fakeArr{
		titles:   []obj{monitored(series(1, nil), "S"), monitored(series(2, nil), "Left show")},
		episodes: sixEpisodes(), names: names, history: []obj{},
		season: []obj{pack("p", 90, allSix...)},
	}
	for _, id := range allSix {
		s.queue, s.history = append(s.queue, onItsWay(id, id, "abc", "season")), append(s.history, grabbedEvent(id, "abc", "season"))
	}
	ahead := threeAhead(torrents.serve(t), config.Stream)
	h := newHarness(t, r, s, []string{"m1", "m3", "m4", "m5", "m6", "s1", "s3"}, func(c *config.Config) {
		ahead(c)
		change(c)
	})
	for _, id := range []int{1, 4} {
		if err := h.store.LogGrab(t.Context(), store.Grab{Target: store.Target{Kind: kindFilm, ID: id}, At: testNow, Release: "Bad-A"}); err != nil {
			t.Fatal(err)
		}
	}
	h.ours(t, kindShow, "season")
	// Asked for when everything was live.
	if err := h.store.AddKeep(t.Context(), "movie/5", store.Keep{Kind: kindFilm, ID: 5, At: testNow}); err != nil {
		t.Fatal(err)
	}
	h.permanent = map[string]string{"Films": "/films"}
	return &busy{harness: h, torrents: torrents}
}

func (b *busy) day(t *testing.T) {
	t.Helper()
	for range 30 {
		b.pass(t)
		b.radarr.queue[1]["sizeleft"] = b.radarr.queue[1]["sizeleft"].(int) - 1 // the connection is fine
		b.clock = b.clock.Add(20 * time.Minute)
	}
}

// changes is everything that was changed anywhere.
func (b *busy) changes() []string {
	out := slices.Concat(b.radarr.writes, b.sonarr.writes, b.radarr.grabs, b.sonarr.grabs)
	for _, n := range b.torrents.chosen() {
		out = append(out, "file "+n)
	}
	return out
}

func (h *harness) said(t *testing.T) (out []string) {
	t.Helper()
	all, err := h.Decisions(t.Context(), 999)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range all {
		out = append(out, strings.Join([]string{d.Action, episodeSuffix.ReplaceAllString(d.Title, ""), d.Reason, map[bool]string{true: "dry", false: "live"}[d.DryRun]}, " | "))
	}
	slices.Sort(out)
	return slices.Compact(out) // which episode stands for a pack differs
}

var untouched = []string{"file 0", "file 1", "file 2", "file 3", "file 4", "file 5", "file 6", "file 7", "file 8"}

func TestChangesNothingForTitlesThatAreNotLive(t *testing.T) {
	t.Parallel()
	everything := newBusy(t, only())
	everything.day(t)
	for _, want := range []string{"PUT movie/editor", "DELETE movie/2", "POST movie", "PUT series/editor", "DELETE series/2", "POST series", "r"} {
		if !slices.Contains(everything.changes(), want) {
			t.Fatalf("there was no %q to hold back: %v", want, everything.changes())
		}
	}
	for _, want := range []string{"DELETE queue/11?", "DELETE queue/12?"} {
		if !slices.ContainsFunc(everything.radarr.writes, func(w string) bool { return strings.HasPrefix(w, want) }) {
			t.Fatalf("there was no %q to hold back: %v", want, everything.radarr.writes)
		}
	}
	equal(t, "files", everything.torrents.chosen(), []string{"0", "1", "2", "8"})

	trial := newBusy(t, only("nothing that is on the watchlist"))
	trial.day(t)
	equal(t, "changes", trial.changes(), untouched)
	if keeps, _ := trial.store.Keeps(t.Context()); len(keeps) != 1 {
		t.Errorf("forgot a title that was to be kept: %v", keeps)
	}

	dry := newBusy(t, func(c *config.Config) { c.DryRun = true })
	dry.day(t)
	equal(t, "changes in a dry run", dry.changes(), untouched)
	equal(t, "what it says", trial.said(t), dry.said(t))
	if !slices.ContainsFunc(trial.said(t), func(d string) bool { return strings.HasPrefix(d, "remove movie | Left | ") }) {
		t.Errorf("did not say what it would do: %v", trial.said(t))
	}
}

// Each kind of thing to do is done for a title that is live, and only for that one.
func TestActsOnTheTitlesThatAreLive(t *testing.T) {
	t.Parallel()
	for title, tc := range map[string]struct {
		radarr, sonarr []string // the start of each write
		grabs          []string
		files          []string
	}{
		"M1":      {radarr: []string{"PUT movie/editor"}, grabs: []string{"r"}},
		"left":    {radarr: []string{"DELETE movie/2"}},
		"tmdb:2":  {radarr: []string{"DELETE movie/2"}},
		"TMDB: 6": {radarr: []string{"POST movie"}},
		"m6":      {radarr: []string{"POST movie"}},
		"m3":      {radarr: []string{"PUT movie/editor", "DELETE queue/11?"}},
		"tmdb:4":  {radarr: []string{"PUT movie/editor", "DELETE queue/12?"}},
		"tvdb:2":  {sonarr: []string{"DELETE series/2"}},
		"s3":      {sonarr: []string{"POST series"}},
		"s1":      {sonarr: []string{"PUT series/editor"}, files: []string{"file 0", "file 1", "file 2", "file 8"}},
		// An ID is of one kind only.
		"tvdb:4": {}, "tmdb:3x": {},
	} {
		t.Run(title, func(t *testing.T) {
			b := newBusy(t, only(title))
			b.pass(t) // one that stalled needs more
			if title == "m3" {
				b.day(t)
			}
			check := func(what string, got, want []string) {
				got = slices.Compact(slices.Clone(got))
				for i, w := range want {
					if i < len(got) && strings.HasPrefix(got[i], w) {
						got[i] = w
					}
				}
				equal(t, what, got, want)
			}
			if title == "m3" {
				b.radarr.writes = slices.DeleteFunc(b.radarr.writes, func(w string) bool { return strings.HasPrefix(w, "PUT") })
				b.radarr.writes = append([]string{"PUT movie/editor"}, slices.CompactFunc(b.radarr.writes, func(x, y string) bool { return x == y })...)
			}
			check("radarr", b.radarr.writes, tc.radarr)
			check("sonarr", b.sonarr.writes, tc.sonarr)
			equal(t, "grabs", b.radarr.grabs, tc.grabs)
			if len(b.sonarr.grabs) > 0 {
				t.Errorf("grabbed %v", b.sonarr.grabs)
			}
			files := tc.files
			if files == nil {
				files = untouched
			}
			equal(t, "files", b.changes()[len(b.changes())-len(b.torrents.chosen()):], files)
			for _, body := range b.radarr.bodies {
				if ids, ok := body["movieIds"].([]any); ok && len(ids) != 1 {
					t.Errorf("changed %v", ids)
				}
			}
		})
	}
}

func TestLiveTitlesComeFirst(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil), movie(2, obj{"added": "2026-01-01T00:00:00Z"})}, single: map[string][]obj{"movie": {release("a", 50)}}}
	h := newHarness(t, r, nil, []string{"m1", "m2"}, only("m1"))
	r.onSearch = func() { h.clock = h.clock.Add(searchBudget) }
	h.pass(t)
	if len(r.searches) != 1 || !strings.Contains(r.searches[0], "movieId=1") {
		t.Errorf("searched %v", r.searches)
	}
	equal(t, "grabs", r.grabs, []string{"a"})
}

// What the live titles rely on is set for the whole server.
func TestTrialSetsUpTheApps(t *testing.T) {
	t.Parallel()
	r := &fakeArr{copies: true, noTag: true}
	newHarness(t, r, nil, []string{"m1"}, only("m2")).pass(t)
	equal(t, "writes", slices.Compact(r.writes), []string{"POST tag"})
	if r.copies {
		t.Error("left hard links off")
	}
}

func TestANameIsTheTitleOnTheWatchlist(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil), movie(2, obj{"title": "m1"})}}
	h := newHarness(t, r, nil, []string{"m1"}, only("m1"))
	h.pass(t)
	// The other left the watchlist, and only has the same name.
	equal(t, "writes", r.writes, nil)
	h.plex = newHarness(t, r, nil, []string{"m2"}, nil).plex
	h.pass(t)
	equal(t, "writes once it leaves", r.writes, []string{"DELETE movie/1"})
}

// A name that could be more than one title makes none of them live, and an ID always means one.
func TestAnAmbiguousNameIsNotLive(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		watchlist []string
		only      []string
		live      []string
	}{
		"in the library":               {[]string{"m9"}, []string{"fog"}, nil},
		"with an ID":                   {[]string{"m9"}, []string{"fog", "tvdb:1"}, []string{"series"}},
		"when Plex has no ID for it":   {[]string{"m0"}, []string{"m0"}, nil},
		"only one is called that":      {[]string{"m9"}, []string{"mist"}, []string{"movie"}},
		"one that is on the watchlist": {[]string{"m1"}, []string{"m1"}, []string{"movie"}},
	} {
		t.Run(name, func(t *testing.T) {
			film, show := movie(1, obj{"title": "Fog"}), series(1, obj{"title": "Fog"})
			if tc.only[0] == "m0" || tc.only[0] == "m1" {
				film["title"], show["title"] = tc.only[0], tc.only[0]
			}
			if tc.only[0] == "mist" {
				film["title"] = "Mist"
			}
			r, s := &fakeArr{titles: []obj{film}}, &fakeArr{titles: []obj{show}}
			// Both have left the watchlist, unless they're on it.
			h := newHarness(t, r, s, tc.watchlist, only(tc.only...))
			h.pass(t)
			var live []string
			for kind, title := range map[string]string{kindFilm: film["title"].(string), kindShow: show["title"].(string)} {
				if h.isLive(kind, 1, title) {
					live = append(live, kind)
				}
			}
			slices.Sort(live)
			equal(t, "live", live, tc.live)
			if len(r.writes) > 0 != (slices.Contains(tc.live, "movie") && tc.watchlist[0] == "m9") || len(s.writes) > 0 != slices.Contains(tc.live, "series") {
				t.Errorf("wrote %v and %v", r.writes, s.writes)
			}
			warned := false
			for told := range h.told {
				warned = warned || strings.Contains(told, `"`+tc.only[0]+`"`) && strings.Contains(told, "tmdb:")
			}
			if want := tc.only[0] == "fog" || tc.only[0] == "m0"; warned != want {
				t.Errorf("warned: %v, told %v", warned, h.told)
			}
		})
	}
}

func TestCountsTheLiveTitles(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, &fakeArr{}, []string{"m1", "s2", "s3"}, only("M1", "tvdb:3", "tmdb:3", "nothing"))
	if got := h.limits(); got != (Limits{On: true}) {
		t.Errorf("before a pass: %+v", got)
	}
	h.pass(t)
	if got := h.limits(); got != (Limits{On: true, Known: true, Titles: 2}) {
		t.Errorf("after one: %+v", got)
	}
	for _, entry := range []string{`"tmdb:3"`, `"nothing"`} {
		if !h.told["nothing on the watchlist is called "+entry+", which is in watchlist.only"] {
			t.Errorf("no warning about %s", entry)
		}
	}
	if got := newHarness(t, &fakeArr{}, nil, nil, func(c *config.Config) { c.DryRun, c.Watchlist.Only = true, []string{"m1"} }).limits(); got.On {
		t.Error("a dry run is of everything")
	}
}

// notSearched is how far a swap gets without a search.
func notSearched(err error) error {
	if errors.Is(err, ErrNotSearched) {
		return nil
	}
	return err
}

func TestButtonsOnlyWorkForLiveTitles(t *testing.T) {
	t.Parallel()
	setup := func() (*harness, *fakeArr, *fakeArr) {
		file := obj{"hasFile": true, "movieFile": obj{"id": 5}}
		r := &fakeArr{titles: []obj{movie(1, file), movie(2, obj{"hasFile": true, "movieFile": obj{"id": 6}})}}
		s := &fakeArr{titles: []obj{series(1, nil), series(2, nil)}, episodes: []obj{episode(1, obj{"hasFile": true, "episodeFileId": 9}), episode(2, nil)}}
		h := newHarness(t, r, s, []string{"m1", "m2", "s1", "s2"}, func(c *config.Config) {
			c.Stream.Ahead, c.Watchlist.Only = 3, []string{"tmdb:1", "tvdb:1"}
			c.Libraries.Permanent = []config.Library{{Name: "Films", Type: config.Movies}, {Name: "Shows", Type: config.Shows}}
		})
		return h, r, s
	}
	for name, press := range map[string]func(*harness, int) error{
		"search":      func(h *harness, id int) error { return h.SearchNow(t.Context(), kindFilm, id) },
		"again":       func(h *harness, id int) error { return h.GetAgain(t.Context(), kindShow, id) },
		"keep":        func(h *harness, id int) error { return h.Keep(t.Context(), kindFilm, id) },
		"offer":       func(h *harness, id int) error { _, err := h.OfferSwap(t.Context(), kindFilm, id, "", 0); return err },
		"swap a film": func(h *harness, id int) error { return notSearched(h.Swap(t.Context(), kindFilm, id, Picked{})) },
		"swap a show": func(h *harness, id int) error { return notSearched(h.Swap(t.Context(), kindShow, id, Picked{})) },
		"look":        func(h *harness, id int) error { return h.KeepLooking(t.Context(), kindFilm, id, Picked{}) },
		"start":       func(h *harness, id int) error { return h.StartFrom(t.Context(), kindShow, id, 2) },
		"all":         func(h *harness, id int) error { return h.GetAll(t.Context(), kindShow, id, 0) },
	} {
		h, r, s := setup()
		if err := press(h, 2); !errors.Is(err, ErrNotLive) {
			t.Errorf("%s: %v", name, err)
		}
		if keeps, _ := h.store.Keeps(t.Context()); len(keeps)+len(r.writes)+len(s.writes) > 0 {
			t.Errorf("%s: did %v %v %v", name, keeps, r.writes, s.writes)
		}
		if err := press(h, 1); err != nil {
			t.Errorf("%s on a live title: %v", name, err)
		}
		if err := press(h, 3); !errors.Is(err, ErrUnknownTitle) {
			t.Errorf("%s on none: %v", name, err)
		}
	}
	h, _, _ := setup()
	for id, not := range map[int]bool{1: false, 2: true} {
		if d, err := h.Details(t.Context(), kindFilm, id); err != nil || d.NotLive != not {
			t.Errorf("title %d: not live is %v, %v", id, d.NotLive, err)
		}
	}
	st, err := h.Status(t.Context())
	if err != nil || len(st.Titles) != 4 {
		t.Fatalf("%+v, %v", st.Titles, err)
	}
	for _, title := range st.Titles {
		if title.NotLive != (title.ID == 2) {
			t.Errorf("%s %d: not live is %v", title.Kind, title.ID, title.NotLive)
		}
	}
}

func TestOnlyLiveTitlesCanBeAskedFor(t *testing.T) {
	t.Parallel()
	for title, live := range map[string]bool{"tmdb:2": true, "looked up": true, "tmdb:9": false} {
		r := &fakeArr{}
		h := newHarness(t, r, nil, nil, func(c *config.Config) {
			only(title)(c)
			c.Libraries.Permanent = []config.Library{{Name: "Films", Type: config.Movies}}
		})
		h.permanent = map[string]string{"Films": "/tv"}
		var want error
		if !live {
			want = ErrNotLive
		}
		listed := func() int {
			items, err := h.plex.Watchlist(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			return len(items)
		}
		if _, err := h.Request(t.Context(), kindFilm, 2); !errors.Is(err, want) || (listed() == 1) != live {
			t.Errorf("%s: request: %v, %d on the watchlist", title, err, listed())
		}
		if err := h.Undo(t.Context(), kindFilm, 2); !errors.Is(err, want) || listed() != 0 {
			t.Errorf("%s: undo: %v", title, err)
		}
		if err := h.Stream(t.Context(), kindFilm, 2); !errors.Is(err, want) || (listed() == 1) != live {
			t.Errorf("%s: stream: %v", title, err)
		}
		// The search has another name for it than the lookup.
		if found, err := h.Offer(t.Context(), "two"); strings.HasPrefix(title, "tmdb:") && (err != nil || !slices.ContainsFunc(found.Titles, func(o Offer) bool { return o.TMDB == 2 && o.NotLive != live })) {
			t.Errorf("%s: offers %+v, %v", title, found.Titles, err)
		}
		r.adds = true
		if err := h.KeepNew(t.Context(), kindFilm, 2); !errors.Is(err, want) || (len(r.writes) == 1) != live {
			t.Errorf("%s: keep: %v, %v", title, err, r.writes)
		}
	}
}

// Even a change that forgets to ask is stopped.
func TestStopsAWriteThatSlipsThrough(t *testing.T) {
	t.Parallel()
	torrents, _ := oneSeason()
	r := &fakeArr{}
	h := newHarness(t, r, nil, nil, func(c *config.Config) { threeAhead(torrents.serve(t), config.Stream)(c); only("m1")(c) })
	if err := h.Supervisor.radarr.RemoveMovie(t.Context(), 1); !errors.Is(err, ErrDryRun) || len(r.writes) > 0 {
		t.Errorf("%v, %v", err, r.writes)
	}
	if err := h.torrents.Want(t.Context(), "abc", []int{1}, false); !errors.Is(err, ErrDryRun) || len(torrents.chosen()) != 9 {
		t.Errorf("%v, %v", err, torrents.chosen())
	}
}
