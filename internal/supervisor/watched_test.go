package supervisor

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// ticks is a Plex server and plex.tv in one, for the show or film with ID 1. Episodes are numbered as in threeSeasons.
type ticks struct {
	held     []int         // the episodes on the server, or 0 for the film
	server   map[int]int64 // when each was watched, by what the server knows
	account  map[int]int64 // and plex.tv
	calls    []string      // what plex.tv was asked for, and every mark
	down     bool          // plex.tv
	refuses  bool          // marks
	oldAgent bool          // the server doesn't know what plex.tv calls it
}

func (f *ticks) serve(t *testing.T, on string) *httptest.Server {
	watchlist, err := url.Parse(servePlex(t, on))
	if err != nil {
		t.Fatal(err)
	}
	rest := httputil.NewSingleHostReverseProxy(watchlist)
	episodes := func(in map[int]int64, ids []int, key string) (out []obj) {
		for _, id := range ids {
			e := obj{"ratingKey": key + string(rune('0'+id)), "parentIndex": (id + 1) / 2, "index": id}
			if at, ok := in[id]; ok {
				e["viewCount"], e["lastViewedAt"] = 1, at
			}
			out = append(out, e)
		}
		return out
	}
	last := func(in map[int]int64) (at int64) {
		for _, one := range in {
			at = max(at, one)
		}
		return at
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := func(of obj) { _ = json.NewEncoder(w).Encode(obj{"MediaContainer": of}) }
		path := r.URL.Path
		mark := strings.HasSuffix(path, "scrobble")
		theirs := strings.HasSuffix(path, "/userState") || strings.HasSuffix(path, "/children") || strings.HasPrefix(path, "/actions/") && mark
		if mark {
			f.calls = append(f.calls, strings.TrimPrefix(path, "/")+" "+r.URL.Query().Get("key"))
		} else if theirs {
			f.calls = append(f.calls, strings.TrimPrefix(path, "/library/metadata/"))
		}
		if theirs && f.down || mark && f.refuses {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		show := on[0] == 's'
		switch {
		case mark:
			in := f.server
			if theirs {
				in = f.account
			}
			key := r.URL.Query().Get("key")
			id := int(key[len(key)-1] - '0')
			if key == "77" || key == on {
				id = 0
			}
			if delete(in, id); strings.HasSuffix(path, "/scrobble") {
				in[id] = testNow.Unix()
			}
		case path == "/library/sections":
			answer(obj{"Directory": []obj{{"key": "1", "type": "movie"}, {"key": "2", "type": "show"}}})
		case path == "/library/sections/1/all" || path == "/library/sections/2/all":
			if len(f.held) == 0 || show != (path == "/library/sections/2/all") {
				answer(obj{})
				return
			}
			held := obj{"ratingKey": "77", "guid": "plex://show/" + on, "Guid": []obj{{"id": map[bool]string{true: "tvdb://1", false: "tmdb://1"}[show]}}, "leafCount": len(f.held), "viewedLeafCount": len(f.server), "viewCount": len(f.server), "lastViewedAt": last(f.server)}
			if f.oldAgent {
				held["guid"] = "com.plexapp.agents.none://1"
			}
			answer(obj{"Metadata": []obj{held}})
		case path == "/library/metadata/77/allLeaves":
			answer(obj{"Metadata": episodes(f.server, f.held, "h")})
		case path == "/library/metadata/"+on+"/userState":
			answer(obj{"UserState": obj{"viewedLeafCount": len(f.account), "viewCount": len(f.account), "lastViewedAt": last(f.account)}})
		case path == "/library/metadata/"+on+"/children":
			answer(obj{"Metadata": []obj{{"ratingKey": "x0", "index": 0}, {"ratingKey": "x1", "index": 1}, {"ratingKey": "x2", "index": 2}, {"ratingKey": "x3", "index": 3}}})
		case theirs:
			n := int(path[len("/library/metadata/x")] - '0')
			if n == 0 {
				answer(obj{})
				return
			}
			answer(obj{"Metadata": episodes(f.account, []int{2*n - 1, 2 * n}, "a")})
		case path == "/status/sessions/history/all":
			answer(obj{"totalSize": 0})
		default:
			rest.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func ago(days int) int64 { return testNow.AddDate(0, 0, -days).Unix() }

func tickedAt(at int64, ids ...int) map[int]int64 {
	out := map[int]int64{}
	for _, id := range ids {
		out[id] = at
	}
	return out
}

// watching is a harness for one title that fetches the next two, with what Plex knows of it.
func watching(t *testing.T, f *ticks, radarr, sonarr *fakeArr) *harness {
	t.Helper()
	for _, in := range []*map[int]int64{&f.server, &f.account} {
		if *in == nil {
			*in = map[int]int64{}
		}
	}
	key := "s1"
	if radarr != nil {
		key = "m1"
	}
	srv := f.serve(t, key)
	h := newHarness(t, radarr, sonarr, []string{key}, func(c *config.Config) { c.Plex.URL, c.Stream.Ahead = srv.URL, 2 })
	h.plex, h.catalogue = plex.New(srv.URL, "token"), plex.New(srv.URL, "token")
	return h
}

func threeShows(have ...int) *fakeArr {
	return &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(have...), single: singles(50, allSix...)}
}

func (h *harness) mark(t *testing.T, part Stretch, watched bool) {
	t.Helper()
	kind := kindShow
	if h.radarr != nil {
		kind = kindFilm
	}
	if err := h.MarkWatched(t.Context(), kind, 1, part, watched); err != nil {
		t.Fatal(err)
	}
}

// seenOnes are the episodes that the page says were watched.
func seenOnes(t *testing.T, h *harness) (out []string) {
	t.Helper()
	_, titles := statuses(t, h)
	for _, season := range titles["S"].Seasons {
		for _, e := range season.Episodes {
			if e.Seen {
				out = append(out, strconv.Itoa(e.ID))
			}
		}
	}
	return out
}

func idNames(ids []int) (out []string) {
	for _, id := range ids {
		out = append(out, strconv.Itoa(id))
	}
	return out
}

func TestWhatPlexHasTickedIsDone(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		f     *ticks
		have  []int
		grabs []string
		seen  []int
	}{
		"nothing":                 {&ticks{}, nil, []string{"e1", "e2"}, nil},
		"on the server":           {&ticks{held: []int{1, 2}, server: tickedAt(ago(3), 1, 2)}, []int{1, 2}, []string{"e3", "e4"}, []int{1, 2}},
		"one in the middle":       {&ticks{held: []int{2}, server: tickedAt(ago(3), 2)}, []int{2}, []string{"e1", "e3"}, []int{2}},
		"only on the account":     {&ticks{account: tickedAt(ago(400), 1, 2, 3, 4)}, nil, []string{"e5", "e6"}, []int{1, 2, 3, 4}},
		"some on each":            {&ticks{held: []int{3}, server: tickedAt(ago(3), 3), account: tickedAt(ago(9), 1, 2)}, []int{3}, []string{"e4", "e5"}, []int{1, 2, 3}},
		"all of it":               {&ticks{account: tickedAt(ago(400), allSix...)}, nil, nil, allSix},
		"plex.tv doesn't answer":  {&ticks{held: []int{1}, server: tickedAt(ago(3), 1), account: tickedAt(ago(3), 2), down: true}, []int{1}, []string{"e2", "e3"}, []int{1}},
		"without a time":          {&ticks{account: tickedAt(0, 1, 2)}, nil, []string{"e3", "e4"}, []int{1, 2}},
		"matched by an old agent": {&ticks{held: []int{1}, server: tickedAt(ago(3), 1), oldAgent: true}, []int{1}, []string{"e2", "e3"}, []int{1}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := threeShows(c.have...)
			h := watching(t, c.f, nil, s)
			h.pass(t)
			equal(t, "grabs", s.grabs, c.grabs)
			equal(t, "seen", seenOnes(t, h), idNames(c.seen))
		})
	}
}

// Asking for every season of every show each time would be a lot for plex.tv.
func TestAsksPlexOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	f := &ticks{account: tickedAt(ago(3), 1)}
	h := watching(t, f, nil, threeShows())
	asked := func(what string, want ...string) {
		t.Helper()
		f.calls = nil
		h.pass(t)
		equal(t, what, f.calls, want)
	}
	all := []string{"s1/userState", "s1/children", "x0/children", "x1/children", "x2/children", "x3/children"}
	asked("the first time", all...)
	asked("soon after")
	h.clock = h.clock.Add(accountEvery)
	asked("later", "s1/userState")
	f.account[2] = ago(0)
	h.clock = h.clock.Add(accountEvery)
	asked("after more was watched", all...)
	equal(t, "seen", seenOnes(t, h), []string{"1", "2"})
}

func TestMarksInPlexWhatYouMark(t *testing.T) {
	t.Parallel()
	f := &ticks{held: []int{3}}
	s := threeShows(3)
	h := watching(t, f, nil, s)
	h.mark(t, Stretch{Episode: 4, Along: true}, true)
	equal(t, "seen at once", seenOnes(t, h), []string{"1", "2", "3", "4"})
	f.refuses = true
	h.pass(t)
	f.calls = nil
	f.refuses = false
	h.pass(t)
	marks := slices.DeleteFunc(slices.Clone(f.calls), func(c string) bool { return !strings.Contains(c, "scrobble") })
	equal(t, "marks", marks, []string{"actions/scrobble a1", "actions/scrobble a2", ":/scrobble h3", "actions/scrobble a4"})
	equal(t, "grabs", s.grabs, []string{"e5", "e6"})
	if !strings.Contains(h.reasons(t), "you asked to: up to S02E04") {
		t.Errorf("told %s", h.reasons(t))
	}
	f.calls = nil
	h.clock = h.clock.Add(time.Hour)
	h.pass(t)
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, "scrobble") }) {
		t.Errorf("told Plex again: %v", f.calls)
	}

	h.mark(t, Stretch{Season: 2}, false)
	f.calls = nil
	h.pass(t)
	equal(t, "seen after", seenOnes(t, h), []string{"1", "2"})
	if !slices.Contains(f.calls, ":/unscrobble h3") || !slices.Contains(f.calls, "actions/unscrobble a4") {
		t.Errorf("told Plex %v", f.calls)
	}
}

// Plex says when it was ticked, which was before that.
func TestAnOldTickDoesNotUndoUnwatch(t *testing.T) {
	t.Parallel()
	f := &ticks{account: tickedAt(ago(3), 1, 2), refuses: true}
	h := watching(t, f, nil, threeShows())
	h.pass(t)
	h.mark(t, Stretch{}, false)
	h.clock = h.clock.Add(time.Hour)
	h.pass(t)
	equal(t, "seen", seenOnes(t, h), nil)
}

func TestFollowsATickThatIsTakenAway(t *testing.T) {
	t.Parallel()
	f := &ticks{held: []int{1, 2}, server: tickedAt(ago(3), 1, 2), account: tickedAt(ago(3), 1, 2)}
	h := watching(t, f, nil, threeShows(1, 2))
	h.pass(t)
	later := func() { h.clock = h.clock.Add(time.Hour); h.pass(t) }
	delete(f.server, 2)
	later()
	equal(t, "still on the account", seenOnes(t, h), []string{"1", "2"})
	delete(f.account, 2)
	f.down = true
	later()
	equal(t, "nobody can tell", seenOnes(t, h), []string{"1", "2"})
	f.down = false
	later()
	equal(t, "gone", seenOnes(t, h), []string{"1"})
}

// Unwatching gets what never came, and nothing that was deleted.
func TestUnwatchStepsBack(t *testing.T) {
	t.Parallel()
	s := threeShows(4)
	s.history = []obj{{"episodeId": 2, "eventType": "episodeFileDeleted", "date": testNow.AddDate(0, 0, -9)}}
	h := watching(t, &ticks{}, nil, s)
	if err := h.store.SetPlace(t.Context(), h.key(t.Context(), kindShow, 1), store.Place{Season: 2, Episode: 4, Seen: true, At: testNow.AddDate(0, 0, -1)}); err != nil {
		t.Fatal(err)
	}
	h.mark(t, Stretch{Episode: 2}, false)
	equal(t, "states", strings.Fields(states(t, h)), strings.Fields("past deleted past ready looking looking"))
	h.mark(t, Stretch{Episode: 1}, false)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e1", "e5"})
}

func TestStartBringsBackWhatWasWatched(t *testing.T) {
	t.Parallel()
	for name, press := range map[string]func(*harness) error{
		"start":   func(h *harness) error { return h.StartFrom(t.Context(), kindShow, 1, 1) },
		"get all": func(h *harness) error { return h.GetAll(t.Context(), kindShow, 1, 1) },
	} {
		s := threeShows()
		h := watching(t, &ticks{account: tickedAt(ago(3), allSix...)}, nil, s)
		h.pass(t)
		equal(t, name+" before", s.grabs, nil)
		if err := press(h); err != nil {
			t.Fatal(err)
		}
		h.clock = h.clock.Add(time.Hour)
		h.pass(t)
		equal(t, name, s.grabs, []string{"e1", "e2"})
	}
}

// Keep is for having all of it, but for what the user deleted.
func TestKeepsWhatWasOnlyWatched(t *testing.T) {
	t.Parallel()
	s := threeShows()
	s.history = []obj{{"episodeId": 2, "eventType": "episodeFileDeleted", "date": testNow.AddDate(0, 0, -9)}}
	h := watching(t, &ticks{}, nil, s)
	h.mark(t, Stretch{}, true)
	episodes, err := h.Supervisor.sonarr.Episodes(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	gone, err := h.gone(t.Context(), 1, episodes)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "stays gone", idNames(gone), []string{"2"})
}

func TestWatchedFilms(t *testing.T) {
	t.Parallel()
	added := testNow.AddDate(0, 0, -10)
	for name, c := range map[string]struct {
		f     *ticks
		press func(*harness) error
		grabs []string
		seen  bool
	}{
		"not watched":                 {&ticks{}, nil, []string{"m"}, false},
		"watched since it was added":  {&ticks{account: tickedAt(ago(2), 0)}, nil, nil, true},
		"added to watch it again":     {&ticks{account: tickedAt(ago(200), 0)}, nil, []string{"m"}, false},
		"marked here":                 {&ticks{}, func(h *harness) error { return h.MarkWatched(t.Context(), kindFilm, 1, Stretch{}, true) }, nil, true},
		"marked, and asked for again": {&ticks{account: tickedAt(ago(2), 0)}, func(h *harness) error { return h.GetAgain(t.Context(), kindFilm, 1) }, []string{"m"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := &fakeArr{titles: []obj{movie(1, obj{"added": added})}, single: map[string][]obj{"movie": {release("m", 50)}}}
			h := watching(t, c.f, r, nil)
			if c.press != nil {
				if err := c.press(h); err != nil {
					t.Fatal(err)
				}
			}
			h.pass(t)
			equal(t, "grabs", r.grabs, c.grabs)
			_, titles := statuses(t, h)
			if got := titles["M"]; got.Seen != c.seen || c.seen && got.State != Deleted {
				t.Errorf("got %+v", got)
			}
		})
	}
}

func TestUntickedFilm(t *testing.T) {
	t.Parallel()
	f := &ticks{held: []int{0}, server: tickedAt(ago(1), 0)}
	r := &fakeArr{titles: []obj{movie(1, obj{"hasFile": true, "added": testNow.AddDate(0, 0, -10)})}}
	h := watching(t, f, r, nil)
	seen := func() bool { _, titles := statuses(t, h); return titles["M"].Seen }
	h.pass(t)
	if !seen() {
		t.Error("not watched")
	}
	delete(f.server, 0)
	h.clock = h.clock.Add(time.Hour)
	h.pass(t)
	if seen() {
		t.Error("still watched")
	}
	h.mark(t, Stretch{}, true)
	h.pass(t)
	if _, ok := f.server[0]; !ok || !seen() {
		t.Errorf("told Plex %v", f.calls)
	}
}

func TestADryRunTellsPlexNothing(t *testing.T) {
	t.Parallel()
	f := &ticks{}
	h := watching(t, f, nil, threeShows())
	h.cfg.DryRun = true
	h.mark(t, Stretch{Season: 1}, true)
	h.pass(t)
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, "scrobble") }) {
		t.Errorf("told Plex %v", f.calls)
	}
	equal(t, "seen", seenOnes(t, h), []string{"1", "2"})
}

func TestRefusesToMarkWhatIsNotThere(t *testing.T) {
	t.Parallel()
	h := watching(t, &ticks{}, nil, threeShows())
	for want, parts := range map[error][]Stretch{ErrUnknownTitle: {{Episode: 99}}, ErrNoSeason: {{Season: 9}}} {
		for _, p := range parts {
			if err := h.MarkWatched(t.Context(), kindShow, 1, p, true); !errors.Is(err, want) {
				t.Errorf("%+v: %v", p, err)
			}
		}
	}
	for kind, id := range map[string]int{kindFilm: 1, kindShow: 5, "book": 1} {
		if err := h.MarkWatched(t.Context(), kind, id, Stretch{}, true); !errors.Is(err, ErrUnknownTitle) {
			t.Errorf("%s %d: %v", kind, id, err)
		}
	}
}

// A show that is kept is Sonarr's to fetch, and says what was watched all the same.
func TestAKeptShowSaysWhatWasWatched(t *testing.T) {
	t.Parallel()
	s := &fakeArr{titles: []obj{series(1, obj{"tags": []int{}, "monitored": true})}, episodes: threeSeasons(1, 2, 3)}
	h := watching(t, &ticks{held: []int{1, 2, 3}, server: tickedAt(ago(3), 1, 2)}, nil, s)
	seen := func() (out []string) {
		d, err := h.Kept(t.Context(), kindShow, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, season := range d.Seasons {
			for _, e := range season.Episodes {
				if e.Seen {
					out = append(out, strconv.Itoa(e.ID))
				}
			}
		}
		return out
	}
	equal(t, "from Plex", seen(), []string{"1", "2"})
	h.mark(t, Stretch{Episode: 2}, false)
	h.mark(t, Stretch{Episode: 3}, true)
	equal(t, "and what was marked here", seen(), []string{"1", "3"})
	equal(t, "writes", s.writes, nil)
}

func TestSpecialsAreMarkedApart(t *testing.T) {
	t.Parallel()
	s := threeShows()
	s.episodes = append(s.episodes, episode(8, obj{"seasonNumber": 0, "episodeNumber": 1}), episode(9, obj{"seasonNumber": 0, "episodeNumber": 2}))
	h := watching(t, &ticks{}, nil, s)
	check := func(what string, specials, others []string) {
		t.Helper()
		_, titles := statuses(t, h)
		var got []string
		for _, e := range titles["S"].Specials {
			if e.Seen {
				got = append(got, strconv.Itoa(e.ID))
			}
		}
		equal(t, what+", specials", got, specials)
		equal(t, what, seenOnes(t, h), others)
	}
	h.mark(t, Stretch{Episode: 2, Along: true}, true)
	check("up to an episode", nil, []string{"1", "2"})
	h.mark(t, Stretch{Episode: 8, Along: true}, true)
	check("up to a special", []string{"8"}, []string{"1", "2"})
	h.mark(t, Stretch{Specials: true}, true)
	check("season 0", []string{"8", "9"}, []string{"1", "2"})
	h.mark(t, Stretch{Episode: 1, Along: true}, false)
	check("from the first on", []string{"8", "9"}, nil)
	h.mark(t, Stretch{}, true)
	check("all of it", []string{"8", "9"}, idNames(allSix))
	h.mark(t, Stretch{}, false)
	h.pass(t)
	check("none of it", nil, nil)
	equal(t, "grabs", s.grabs, []string{"e1", "e2"}) // and no special
}
