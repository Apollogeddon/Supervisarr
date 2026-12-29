package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// viewer is a Plex server that has the shows in held, and what its owner watched.
type viewer struct {
	held    []obj
	history []obj
	down    bool
}

func (v *viewer) serve(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v.down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		out := map[string]obj{
			"/library/sections":            {"Directory": []obj{{"key": "2", "type": "show", "title": "Shows"}}},
			"/library/sections/2/all":      {"Metadata": v.held},
			"/status/sessions/history/all": {"totalSize": len(v.history), "Metadata": v.history},
		}[r.URL.Path]
		_ = json.NewEncoder(w).Encode(obj{"MediaContainer": out})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// saw is a view of an episode numbered as in threeSeasons, from 1 to 6.
func saw(id, daysAgo int) obj {
	return obj{
		"accountID": 1, "type": "episode", "grandparentKey": "/library/metadata/77", "grandparentTitle": "S",
		"parentIndex": (id + 1) / 2, "index": id, "viewedAt": testNow.AddDate(0, 0, -daysAgo).Unix(),
	}
}

func singles(seeders int, episodes ...int) map[string][]obj {
	out := map[string][]obj{}
	for _, e := range episodes {
		id := string(rune('0' + e))
		out[id] = []obj{release("e"+id, seeders, e)}
	}
	return out
}

func follow(v *viewer, t *testing.T, ahead int) func(*config.Config) {
	url := v.serve(t)
	return func(c *config.Config) { c.Plex.URL, c.Stream.Ahead = url, ahead }
}

func TestFollowsWhereYouAreUpTo(t *testing.T) {
	t.Parallel()
	here := []obj{{"ratingKey": "77", "title": "Another name", "Guid": []obj{{"id": "tvdb://1"}}}}
	for name, tc := range map[string]struct {
		viewer viewer
		have   []int
		ahead  int
		want   []string
	}{
		"never watched":                    {viewer{}, nil, 2, []string{"e1", "e2"}},
		"next after the last one watched":  {viewer{held: here, history: []obj{saw(2, 3), saw(1, 4)}}, []int{1, 2}, 2, []string{"e3", "e4"}},
		"watched before it was added":      {viewer{history: []obj{saw(3, 900)}}, nil, 2, []string{"e4", "e5"}},
		"the latest, when watched again":   {viewer{history: []obj{saw(1, 1), saw(5, 90)}}, nil, 2, []string{"e2", "e3"}},
		"several marked at once":           {viewer{history: []obj{saw(2, 1), saw(3, 1), saw(1, 1)}}, nil, 2, []string{"e4", "e5"}},
		"some of the next ones are there":  {viewer{history: []obj{saw(1, 1)}}, []int{1, 2}, 2, []string{"e3"}},
		"all of it was watched":            {viewer{history: []obj{saw(6, 1)}}, nil, 2, nil},
		"another show with the same name":  {viewer{held: []obj{{"ratingKey": "77", "Guid": []obj{{"id": "tvdb://9"}}}}, history: []obj{saw(4, 1)}}, nil, 1, []string{"e1"}},
		"the whole show, whatever is seen": {viewer{history: []obj{saw(4, 1)}}, nil, 0, []string{"e1", "e2", "e3", "e4", "e5", "e6"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(tc.have...), single: singles(50, allSix...)}
			newHarness(t, nil, s, []string{"s1"}, follow(&tc.viewer, t, tc.ahead)).pass(t)
			equal(t, "grabs", s.grabs, tc.want)
		})
	}
}

func TestFetchesMoreAsYouWatch(t *testing.T) {
	t.Parallel()
	v := &viewer{}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(1, 2), single: singles(50, allSix...)}
	h := newHarness(t, nil, s, []string{"s1"}, follow(v, t, 2))
	h.pass(t)
	equal(t, "before", s.grabs, nil)
	v.history = []obj{saw(1, 0)}
	h.pass(t)
	equal(t, "after one", s.grabs, []string{"e3"})
	s.episodes, v.down = threeSeasons(1, 2, 3), true
	h.pass(t) // Plex being down changes nothing
	equal(t, "while Plex is down", s.grabs, []string{"e3"})
}

func TestPacksWhenOnlySomeEpisodesAreWanted(t *testing.T) {
	t.Parallel()
	season := func(seeders int) obj { return pack("season", seeders, 1, 2, 3, 4, 5, 6) }
	one := slices.Collect(func(yield func(obj) bool) {
		for id := 1; id <= 6 && yield(episode(id, nil)); id++ {
		}
	})
	for name, tc := range map[string]struct {
		episodes []obj
		seasons  []obj
		single   map[string][]obj
		seen     []obj
		want     []string
	}{
		"seeded episodes go before a season pack": {one, []obj{season(90)}, singles(50, 1, 2), nil, []string{"e1", "e2"}},
		"a season pack goes before weak episodes": {one, []obj{season(90)}, singles(1, 1, 2), nil, []string{"season"}},
		"seeded episodes go before a series pack": {threeSeasons(), []obj{seriesPack("series", 90, allSix), release("e1", 50, 1), release("e2", 50, 2)}, nil, nil, []string{"e1", "e2"}},
		"only the next few of a series pack":      {threeSeasons(1, 2), []obj{seriesPack("series", 90, allSix)}, nil, []obj{saw(2, 1)}, []string{"series"}},
	} {
		t.Run(name, func(t *testing.T) {
			found := tc.seasons
			for _, e := range tc.single {
				found = append(found, e...)
			}
			slices.SortStableFunc(found, func(a, b obj) int { return len(b["guid"].(string)) - len(a["guid"].(string)) })
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: tc.episodes, season: found, single: tc.single}
			h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{history: tc.seen}, t, 2))
			h.pass(t)
			h.pass(t)
			slices.Sort(s.grabs)
			equal(t, "grabs", s.grabs, tc.want)
			if tc.want[0] == "series" && (len(s.wanted) != 1 || fmt.Sprint(s.wanted[0]) != "[3 4]") {
				t.Errorf("took %v from the pack, want the next two", s.wanted)
			}
		})
	}
}

// Sonarr's season search often finds nothing but packs.
func TestSearchesForEpisodesBeforeTakingAPack(t *testing.T) {
	t.Parallel()
	season := []obj{pack("season", 90, 1, 2, 3, 4, 5, 6)}
	for name, tc := range map[string]struct {
		season []obj
		single map[string][]obj
		want   []string
	}{
		"both have a single":          {season, singles(50, 1, 2), []string{"e1", "e2"}},
		"one has none":                {season, singles(50, 1), []string{"season"}},
		"one has a weak one":          {season, map[string][]obj{"1": {release("e1", 50, 1)}, "2": {release("e2", 1, 2)}}, []string{"season"}},
		"weak ones and a weak pack":   {[]obj{pack("season", 3, 1, 2, 3, 4, 5, 6)}, singles(1, 1, 2), []string{"e1", "e2"}},
		"a series pack, with singles": {[]obj{seriesPack("series", 90, allSix)}, singles(50, 1, 2), []string{"e1", "e2"}},
		"a series pack, without":      {[]obj{seriesPack("series", 90, allSix)}, singles(50, 2), []string{"series"}},
		// A single and then a pack for the rest would get the first episode twice.
		"the season search has one":     {[]obj{release("e1", 50, 1), season[0]}, singles(50, 1, 2), []string{"e1", "e2"}},
		"and the other has none":        {[]obj{release("e1", 50, 1), season[0]}, singles(50, 1), []string{"season"}},
		"with a series pack":            {[]obj{release("e1", 50, 1), seriesPack("series", 90, allSix)}, singles(50, 1), []string{"series"}},
		"with a series pack and single": {[]obj{release("e1", 50, 1), seriesPack("series", 90, allSix)}, singles(50, 1, 2), []string{"e1", "e2"}},
	} {
		t.Run(name, func(t *testing.T) {
			var six []obj
			for _, id := range allSix {
				six = append(six, episode(id, nil))
			}
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: six, season: tc.season, single: tc.single}
			h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{}, t, 2))
			h.pass(t)
			h.pass(t)
			equal(t, "grabs", s.grabs, tc.want)
			if len(s.searches) != 3 { // the season, then each episode once
				t.Errorf("searched %v", s.searches)
			}
		})
	}
}

func TestStartFrom(t *testing.T) {
	t.Parallel()
	deleted := obj{"episodeId": 5, "eventType": "episodeFileDeleted", "date": testNow.AddDate(0, 0, -9)}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(), single: singles(50, allSix...), history: []obj{deleted}}
	v := &viewer{history: []obj{saw(1, 2)}}
	h := newHarness(t, nil, s, []string{"s1"}, follow(v, t, 2))
	for id, want := range map[int]error{5: nil, 99: ErrUnknownTitle} {
		if err := h.StartFrom(t.Context(), "series", 1, id); !errors.Is(err, want) {
			t.Errorf("episode %d: %v", id, err)
		}
	}
	if err := h.StartFrom(t.Context(), "movie", 1, 1); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("a film: %v", err)
	}
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e5", "e6"}) // e5 too, though it was deleted
	_, got := statuses(t, h)
	if show := got["S"]; !show.CanStart || show.Count(Past) != 4 || show.Watched != nil {
		t.Errorf("got %+v", show)
	}

	// Watching something after that counts again.
	h.clock = h.clock.Add(48 * time.Hour)
	v.history = append([]obj{saw(2, -1)}, v.history...)
	h.pass(t)
	_, got = statuses(t, h)
	if show := got["S"]; show.Watched == nil || show.Watched.Episode != 2 || !slices.Contains(s.grabs, "e3") {
		t.Errorf("grabs %v, got %+v", s.grabs, show.Watched)
	}
}

func TestGetAgainGoesBack(t *testing.T) {
	t.Parallel()
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: threeSeasons(3, 4, 5, 6), single: singles(50, 1, 2),
		history: []obj{{"episodeId": 2, "eventType": "episodeFileDeleted", "date": testNow.AddDate(0, 0, -9)}},
	}
	h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{history: []obj{saw(2, 10)}}, t, 2))
	h.pass(t)
	equal(t, "before", s.grabs, nil)
	if err := h.GetAgain(t.Context(), "series", 1); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	equal(t, "after", s.grabs, []string{"e2"})
}

func TestTakesMoreFromAPackThatIsThere(t *testing.T) {
	t.Parallel()
	video := func(episodes ...int) obj {
		ids := []obj{}
		for _, id := range episodes {
			ids = append(ids, obj{"id": id, "seriesId": 1})
		}
		return obj{"path": fmt.Sprint("/downloads/pack/", episodes), "episodes": ids, "releaseGroup": "GRP"}
	}
	for name, tc := range map[string]struct {
		files   []obj
		swapped string
		dryRun  bool
		imports []string // the files
		grabs   []string
	}{
		"the wanted episodes only":            {[]obj{video(1), video(3), video(4), video(5), video()}, "", false, []string{"/downloads/pack/[3]", "/downloads/pack/[4]"}, nil},
		"the rest is searched for":            {[]obj{video(4)}, "", false, []string{"/downloads/pack/[4]"}, []string{"e3"}},
		"not a file with one that isn't due":  {[]obj{video(3), video(4, 5)}, "", false, []string{"/downloads/pack/[3]"}, []string{"e4"}},
		"not from a release that was swapped": {[]obj{video(3), video(4)}, "The.Pack", false, nil, []string{"e3", "e4"}},
		"the pack is gone":                    {nil, "", false, nil, []string{"e3", "e4"}},
		"a dry run":                           {[]obj{video(3), video(4)}, "", true, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(1, 2), single: singles(50, allSix...), inPack: tc.files}
			change := follow(&viewer{history: []obj{saw(2, 1)}}, t, 2)
			h := newHarness(t, nil, s, []string{"s1"}, func(c *config.Config) { change(c); c.DryRun = tc.dryRun })
			key := h.key(t.Context(), "series", 1)
			if err := h.store.KeepPack(t.Context(), key, store.Pack{Hash: "ABC", Name: "The Pack", Path: "/downloads/pack"}); err != nil {
				t.Fatal(err)
			}
			if tc.swapped != "" {
				if err := h.store.SwapOut(t.Context(), key, tc.swapped, testNow); err != nil {
					t.Fatal(err)
				}
			}
			h.pass(t)
			var got []string
			for _, b := range s.bodies {
				if files, ok := b["files"].([]any); ok && b["name"] == "ManualImport" {
					f := files[0].(obj)
					if f["downloadId"] != "ABC" || f["releaseGroup"] != "GRP" || b["importMode"] != "copy" {
						t.Errorf("sent %v", b)
					}
					got = append(got, f["path"].(string))
				}
			}
			equal(t, "imports", got, tc.imports)
			equal(t, "grabs", s.grabs, tc.grabs)

			// One that didn't come in is searched for the next time, and not imported over and over.
			before := len(s.bodies)
			h.pass(t)
			if len(tc.imports) == 2 && (len(s.bodies) != before || !slices.Equal(s.grabs, []string{"e3", "e4"})) {
				t.Errorf("then sent %v and grabbed %v", s.bodies[before:], s.grabs)
			}
		})
	}
}

func TestSearchesForEpisodesOfAShortSeason(t *testing.T) {
	t.Parallel()
	three := []obj{episode(1, nil), episode(2, nil), episode(3, nil)}
	for name, tc := range map[string]struct {
		episodes []obj
		pack     obj
		single   map[string][]obj
		want     []string
	}{
		"most of it is wanted":         {three, pack("season", 90, 1, 2, 3), singles(50, 1, 2), []string{"e1", "e2"}},
		"but one has no single":        {three, pack("season", 90, 1, 2, 3), singles(50, 1), []string{"season"}},
		"all of it is wanted":          {three[:2], pack("season", 90, 1, 2), singles(50, 1, 2), []string{"season"}},
		"all of it, and a series pack": {threeSeasons(), seriesPack("series", 90, allSix), singles(50, 1, 2), []string{"e1", "e2"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: tc.episodes, season: []obj{tc.pack}, single: tc.single}
			h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{}, t, 2))
			h.pass(t)
			equal(t, "grabs", s.grabs, tc.want)
			// A pack with episodes that aren't wanted says why it was taken.
			why := strings.Join(h.rows(t, "SELECT reason FROM decisions WHERE action = 'grab'"), "\n")
			if got, want := strings.Contains(why, "not every episode"), name == "but one has no single"; got != want {
				t.Errorf("the reason was %q", why)
			}
		})
	}
}

// A search can miss the best releases, as when an indexer is blocked for a while.
func TestWaitsBeforeTakingAPackWithFewSeeders(t *testing.T) {
	t.Parallel()
	three := []obj{episode(1, nil), episode(2, nil), episode(3, nil)}
	for name, weak := range map[string]obj{"a season pack": pack("pack", 1, 1, 2, 3), "a series pack": seriesPack("pack", 1, []int{1, 2, 3})} {
		t.Run(name, func(t *testing.T) {
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: three, season: []obj{weak}}
			h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{}, t, 2))
			h.pass(t)
			equal(t, "first grabs", s.grabs, nil)
			h.clock = h.clock.Add(retryAfter)
			h.pass(t)
			equal(t, "later grabs", s.grabs, []string{"pack"})
		})
	}
}

// A season search often misses some of an episode's releases, so the best it has may be one the app dislikes.
func TestLooksFurtherThanADislikedRelease(t *testing.T) {
	t.Parallel()
	scored := func(guid string, score, episode int) obj {
		return with(release(guid, 90, episode), obj{"customFormatScore": score})
	}
	for name, tc := range map[string]struct {
		season   []obj
		single   map[string][]obj
		want     []string
		searches int
	}{
		"a better one of its own":    {[]obj{scored("dub", -380, 1)}, map[string][]obj{"1": {scored("good", 210, 1), scored("dub", -380, 1)}}, []string{"good", "e2"}, 3},
		"when there is nothing else": {[]obj{scored("dub", -380, 1)}, map[string][]obj{"1": {scored("dub", -380, 1)}}, []string{"e2", "dub"}, 3},
		"not when it's liked":        {[]obj{scored("fine", 20, 1)}, map[string][]obj{"1": {scored("good", 210, 1)}}, []string{"fine", "e2"}, 1},
		"not when another is":        {[]obj{scored("fine", 20, 1), scored("dub", -380, 1)}, nil, []string{"fine", "e2"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil), episode(2, nil)}, season: append(tc.season, release("e2", 90, 2)), single: tc.single}
			h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{}, t, 2))
			h.pass(t)
			equal(t, "grabs", s.grabs, tc.want)
			if len(s.searches) != tc.searches {
				t.Errorf("searched %d times, want %d", len(s.searches), tc.searches)
			}
		})
	}
}

// What a search for one episode finds comes after what the season's found, so the order isn't the app's.
func TestTakesTheBestOfSeveralSearches(t *testing.T) {
	t.Parallel()
	scored := func(guid string, weight, score int) obj {
		return with(release(guid, 90, 1), obj{"qualityWeight": 100 * weight, "customFormatScore": score})
	}
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil), episode(2, nil), episode(3, nil)},
		season: []obj{pack("season", 90, 1, 2, 3), scored("fair", 1, 10)},
		single: map[string][]obj{"1": {scored("poor", 0, 500), scored("best", 1, 210)}, "2": {release("e2", 90, 2)}},
	}
	h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{}, t, 2))
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"best", "e2"})
}

// The profile has these as equals, whatever order of their own the apps rate them by.
func TestTakesTheBestScoreOfEqualQualities(t *testing.T) {
	t.Parallel()
	scored := func(guid string, weight, score int, episodes ...int) obj {
		return with(release(guid, 90, episodes...), obj{"qualityWeight": weight, "customFormatScore": score, "quality": obj{"quality": obj{"id": 3}}})
	}
	r := &fakeArr{titles: []obj{movie(1, obj{"qualityProfileId": 2})}, single: map[string][]obj{"movie": {scored("poor", 1200, 40), scored("best", 1100, 230)}}}
	s := &fakeArr{
		titles: []obj{series(1, obj{"qualityProfileId": 2})}, episodes: []obj{episode(1, nil)},
		single: map[string][]obj{"1": {scored("poor", 1200, 40, 1), scored("best", 1100, 230, 1)}},
	}
	h := newHarness(t, r, s, []string{"m1", "s1"}, follow(&viewer{}, t, 1))
	h.pass(t)
	equal(t, "grabbed films", r.grabs, []string{"best"})
	equal(t, "grabbed episodes", s.grabs, []string{"best"})
}

// Stopping between a show's episodes would repeat its searches on the next pass.
func TestFinishesTheEpisodesOfAShowItStarted(t *testing.T) {
	t.Parallel()
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil), episode(2, nil), episode(3, nil)},
		season: []obj{pack("season", 90, 1, 2, 3)}, single: singles(50, 1, 2),
	}
	h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{}, t, 2))
	s.onSearch = func() { h.clock = h.clock.Add(searchBudget) }
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e1", "e2"})
}

func TestLeavesAGapBetweenSearches(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil), movie(2, nil)}}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil)}}
	h := newHarness(t, r, s, []string{"m1", "m2", "s1"}, func(c *config.Config) { c.Releases.SearchGap = 30 * time.Second })
	took := func() { h.clock = h.clock.Add(10 * time.Second) }
	r.onSearch, s.onSearch = took, took
	var slept []time.Duration
	h.sleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		h.clock = h.clock.Add(d)
		return nil
	}
	h.pass(t)
	if want := []time.Duration{30 * time.Second, 30 * time.Second}; !slices.Equal(slept, want) {
		t.Errorf("slept %v, want %v", slept, want)
	}
}
