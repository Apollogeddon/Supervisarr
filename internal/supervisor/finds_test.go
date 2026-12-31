package supervisor

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// noted is which seasons are yet to be looked for.
func (h *harness) noted(t *testing.T) string {
	t.Helper()
	all, err := h.store.Finds(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := ""
	for _, f := range all {
		out += fmt.Sprintf("find %d; ", f.Season)
	}
	return out
}

// finds is the part of a pass that looks for the seasons of show 4.
func (h *harness) finds(t *testing.T, seasons ...int) error {
	t.Helper()
	if err := h.findLater(t.Context(), 4, seasons); err != nil {
		t.Fatal(err)
	}
	lib, err := h.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return h.findSeasons(t.Context(), lib, h.now().Add(searchBudget))
}

func seasonPack(guid string, score, seeders int, episodes ...int) obj {
	var all []obj
	for _, id := range episodes {
		all = append(all, obj{"id": id})
	}
	return obj{"guid": guid, "indexerId": 1, "title": "A.Show." + guid, "approved": true, "fullSeason": len(all) > 1, "seeders": seeders, "customFormatScore": score, "protocol": "torrent", "infoHash": guid, "mappedEpisodeInfo": all}
}

func TestFindsSeasonsOfADownload(t *testing.T) {
	t.Parallel()
	const byApp = "SeasonSearch 2"
	refused := func(of obj) obj {
		return with(of, obj{"approved": false, "rejections": []string{"Not wanted in profile"}})
	}
	for name, c := range map[string]struct {
		found  []obj
		change func(h *harness, f *fakeArr)
		grabs  string
		app    string // the search that it leaves to Sonarr
		asks   bool   // whether it searches itself
	}{
		"the best pack":                  {[]obj{seasonPack("low", 10, 90, 21, 22), seasonPack("best", 80, 20, 21, 22), seasonPack("single", 200, 90, 21)}, nil, "best", "", true},
		"one with enough seeders first":  {[]obj{seasonPack("few", 80, 2, 21, 22), seasonPack("many", 10, 20, 21, 22)}, nil, "many", "", true},
		"with few seeders, by its score": {[]obj{seasonPack("low", 10, 5, 21, 22), seasonPack("best", 80, 2, 21, 22)}, nil, "best", "", true},
		"no pack":                        {[]obj{seasonPack("single", 200, 90, 21)}, nil, "", byApp, true},
		"one that Sonarr turned down":    {[]obj{refused(seasonPack("bad", 80, 90, 21, 22))}, nil, "", byApp, true},
		"one with another season":        {[]obj{seasonPack("wide", 80, 90, 21, 22, 31, 32)}, nil, "", byApp, true},
		"one that fails": {
			[]obj{seasonPack("bad", 80, 90, 21, 22), seasonPack("good", 10, 90, 21, 22)},
			func(_ *harness, f *fakeArr) { f.refuse = map[string]bool{"bad": true} }, "bad good", "", true,
		},
		"one that was swapped out": {
			[]obj{seasonPack("old", 80, 90, 21, 22), seasonPack("new", 10, 90, 21, 22)},
			func(h *harness, _ *fakeArr) {
				if err := h.store.SwapOut(t.Context(), h.key(t.Context(), kindShow, 4), "A.Show.old", testNow); err != nil {
					t.Fatal(err)
				}
			}, "new", "", true,
		},
		"too new for its delay profile": {
			[]obj{with(seasonPack("new", 80, 90, 21, 22), obj{"ageMinutes": 5})},
			func(_ *harness, f *fakeArr) { f.delays = []obj{{"order": 1, "tags": []int{}, "torrentDelay": 60}} }, "", byApp, true,
		},
		"some of it is there": {
			[]obj{seasonPack("best", 80, 90, 21, 22)}, func(_ *harness, f *fakeArr) { f.episodes[2]["hasFile"] = true }, "", byApp, false,
		},
		"some of it isn't wanted": {
			[]obj{seasonPack("best", 80, 90, 21, 22)}, func(_ *harness, f *fakeArr) { f.episodes[2]["monitored"] = false }, "", byApp, false,
		},
		"all of it is there":      {nil, func(_ *harness, f *fakeArr) { f.episodes[2]["hasFile"], f.episodes[3]["hasFile"] = true, true }, "", "", false},
		"the show was turned off": {nil, func(_ *harness, f *fakeArr) { f.titles[0]["monitored"] = false }, "", "", false},
		"it's a stream now":       {nil, func(_ *harness, f *fakeArr) { f.titles[0]["tags"] = []int{7} }, "", "", false},
		"it's on its way since": {
			[]obj{seasonPack("best", 80, 90, 21, 22)},
			func(_ *harness, f *fakeArr) {
				f.onSearch = func() {
					f.queue = []obj{{"id": 9, "episodeId": 21, "seriesId": 4, "seasonNumber": 2, "downloadId": "ABC", "title": "x"}}
				}
			}, "", byApp, true,
		},
	} {
		h, f := aLongShow(t, nil, nil)
		f.season = c.found
		if c.change != nil {
			c.change(h, f)
		}
		if err := h.finds(t, 2); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		app := strings.Join(slices.DeleteFunc(strings.Split(f.monitored(), "; "), func(s string) bool { return !strings.HasPrefix(s, "SeasonSearch") }), "; ")
		if got := strings.Join(f.grabs, " "); got != c.grabs || app != c.app || len(f.searches) > 0 != c.asks {
			t.Errorf("%s: grabbed %q, left to Sonarr %q, searches %v", name, got, app, f.searches)
		}
		if left := h.noted(t); left != "" {
			t.Errorf("%s: still has %s", name, left)
		}
	}
}

// The pass that follows a show read it while it was still off.
func TestFindsSeasonsInThePassThatFollows(t *testing.T) {
	t.Parallel()
	h, f := aLongShow(t, obj{"monitored": false, "statistics": obj{"episodeFileCount": 2}}, followOn)
	f.season = []obj{seasonPack("best", 80, 90, 21, 22)}
	lib, err := h.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	f.onWrite = func(path string, _ obj) {
		if path == "series/4" {
			f.titles[0]["monitored"] = true
		}
	}
	if err := h.followWatchlist(t.Context(), []title{{plex.Item{Type: plex.Show}, 4}}, lib); err != nil {
		t.Fatal(err)
	}
	for i := range f.episodes {
		f.episodes[i]["monitored"] = true
	}
	if err := h.findSeasons(t.Context(), lib, h.now().Add(searchBudget)); err != nil || !slices.Contains(f.grabs, "best") {
		t.Errorf("%v, grabbed %v, wrote %v", err, f.grabs, f.monitored())
	}
}

func TestFindsSeasonsWithinItsTime(t *testing.T) {
	t.Parallel()
	h, f := aLongShow(t, nil, nil)
	f.episodes[4]["monitored"], f.episodes[5]["monitored"] = true, true
	f.onSearch = func() { h.clock = h.clock.Add(searchBudget) }
	if err := h.finds(t, 2, 3); err != nil || h.noted(t) != "find 3; " {
		t.Errorf("%v, still has %q", err, h.noted(t))
	}
	if err := h.finds(t); err != nil || h.noted(t) != "" || len(f.searches) != 2 {
		t.Errorf("the pass after: %v, still has %q, searches %v", err, h.noted(t), f.searches)
	}
}

// What can't be asked for now stays for the next pass, and a dry run leaves everything for later.
func TestKeepsTheSeasonsItCouldNotFind(t *testing.T) {
	t.Parallel()
	h, f := aLongShow(t, nil, nil)
	f.broken = map[string]bool{"POST command": true}
	if err := h.finds(t, 2); err != nil || h.noted(t) != "find 2; " {
		t.Errorf("%v, still has %q", err, h.noted(t))
	}
	h, f = aLongShow(t, nil, func(c *config.Config) { c.DryRun = true })
	if err := h.finds(t, 2); err != nil || h.noted(t) != "find 2; " || len(f.searches) > 0 {
		t.Errorf("a dry run: %v, still has %q, searches %v", err, h.noted(t), f.searches)
	}
	// A show that is gone is forgotten.
	if err := h.store.AddFind(t.Context(), store.Find{Show: 99, Season: 1}); err != nil {
		t.Fatal(err)
	}
	if err := h.finds(t); err != nil || h.noted(t) != "find 2; " {
		t.Errorf("%v, still has %q", err, h.noted(t))
	}
}

// Sonarr looks for a season when supervisarr's own search doesn't come to an end.
func TestLeavesASlowSearchToSonarr(t *testing.T) {
	t.Parallel()
	h, f := aLongShow(t, nil, nil)
	h.Supervisor.sonarr.SearchTimeout = 50 * time.Millisecond
	f.slow = true
	if err := h.finds(t, 2); err != nil || f.monitored() != "SeasonSearch 2" || h.noted(t) != "" {
		t.Errorf("%v, wrote %q, still has %q", err, f.monitored(), h.noted(t))
	}
}
