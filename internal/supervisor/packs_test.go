package supervisor

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// threeSeasons is a finished show with episodes 1 and 2, 3 and 4, and 5 and 6. have is what has a file.
func threeSeasons(have ...int) []obj {
	var out []obj
	for id := 1; id <= 6; id++ {
		out = append(out, episode(id, obj{"seasonNumber": (id + 1) / 2, "hasFile": slices.Contains(have, id), "episodeFileId": id}))
	}
	return out
}

var allSix = []int{1, 2, 3, 4, 5, 6}

func TestSeriesPacks(t *testing.T) {
	t.Parallel()
	const have, upgrade = "Existing file and the Quality profile does not allow upgrades", "Season pack does not meet the upgrade criteria. Upgradable: 5/6 (83.33%), Mode: All, Threshold: 100%"
	grabbed := func(ago time.Duration, episodes ...int) (out []obj) {
		for _, id := range episodes {
			out = append(out, obj{"episodeId": id, "eventType": "grabbed", "sourceTitle": "series", "date": testNow.Add(-ago)})
		}
		return out
	}
	for name, tc := range map[string]struct {
		fake   fakeArr
		want   []string
		wanted string // the episodes of the last grab
	}{
		"covers every season with one grab": {fakeArr{episodes: threeSeasons(), season: []obj{seriesPack("series", 50, allSix)}}, []string{"series"}, "[1 2 3 4 5 6]"},
		"competes with a season pack in Sonarr's order": {
			fakeArr{episodes: threeSeasons(), season: []obj{seriesPack("series", 50, allSix), pack("s1", 50, 1, 2)}}, []string{"series"}, "[1 2 3 4 5 6]",
		},
		"fills in what is missing": {
			fakeArr{episodes: threeSeasons(1, 3), season: []obj{seriesPack("series", 50, allSix, have, upgrade)}}, []string{"series"}, "[2 4 5 6]",
		},
		"leaves out what was deleted": {
			fakeArr{episodes: threeSeasons(), history: []obj{{"episodeId": 1, "eventType": "episodeFileDeleted"}}, season: []obj{seriesPack("series", 50, allSix)}},
			[]string{"series"},
			"[2 3 4 5 6]",
		},
		"found by searching for one episode": {
			fakeArr{episodes: threeSeasons(1, 2, 3, 4, 5), single: map[string][]obj{"6": {seriesPack("series", 50, allSix, have, "Full season pack")}}},
			[]string{"series"},
			"[6]",
		},
		"after seeded episodes when part of it isn't needed": {
			fakeArr{episodes: threeSeasons(1, 2, 3, 4), season: []obj{seriesPack("series", 50, allSix, have), release("e5", 50, 5), release("e6", 50, 6)}},
			[]string{"e5", "e6"},
			"<nil>",
		},
		"before weak episodes even so": {
			fakeArr{episodes: threeSeasons(1, 2, 3, 4), season: []obj{release("e5", 1, 5), release("e6", 1, 6), seriesPack("series", 50, allSix, have)}},
			[]string{"series"},
			"[5 6]",
		},
		"not with something really wrong": {
			fakeArr{episodes: threeSeasons(), season: []obj{seriesPack("series", 50, allSix, "HDTV-720p is not wanted in profile")}}, nil, "",
		},
		"not when it lacked the episode before": {
			fakeArr{episodes: threeSeasons(1, 2, 3, 4), history: grabbed(24*time.Hour, 5, 6), season: []obj{seriesPack("series", 50, allSix, have)}}, nil, "",
		},
		"again after a week": {
			fakeArr{episodes: threeSeasons(1, 2, 3, 4), history: grabbed(8*24*time.Hour, 5, 6), season: []obj{seriesPack("series", 50, allSix, have)}},
			[]string{"series"},
			"[5 6]",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := &tc.fake
			s.titles = []obj{series(1, nil)}
			h := newHarness(t, nil, s, []string{"s1"}, nil)
			h.pass(t)
			h.pass(t) // before the queue shows it, which must not get it again
			equal(t, "grabs", s.grabs, tc.want)
			if len(s.wanted) > 0 {
				if got := fmt.Sprint(s.wanted[len(s.wanted)-1]); got != tc.wanted {
					t.Errorf("grabbed for episodes %s, want %s", got, tc.wanted)
				}
			}
		})
	}
}

func TestSeriesPackInDownloadMode(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		ahead int
		want  []string
	}{"mostly unwanted": {2, nil}, "mostly wanted": {3, []string{"series"}}} {
		t.Run(name, func(t *testing.T) {
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(), season: []obj{seriesPack("series", 50, allSix)}, free: 1e12}
			newHarness(t, nil, s, []string{"s1"}, func(c *config.Config) { c.Watchlist.Mode, c.Download.Ahead = config.Download, tc.ahead }).pass(t)
			equal(t, "grabs", s.grabs, tc.want)
		})
	}
}

// packQueue is a series pack in the queue, which lists all that it holds.
func packQueue(state string) []obj {
	var out []obj
	for _, id := range allSix {
		out = append(out, obj{
			"id": 100 + id, "episodeId": id, "seriesId": 1, "seasonNumber": (id + 1) / 2, "downloadId": "ABC", "title": "series",
			"status": "downloading", "size": 100, "sizeleft": 50, "trackedDownloadState": state,
		})
	}
	return out
}

func TestClearsImportedSeriesPacks(t *testing.T) {
	t.Parallel()
	imported := []obj{{"episodeId": 2, "eventType": "downloadFolderImported", "downloadId": "abc", "sourceTitle": "series"}}
	grabbed := func(ago time.Duration) []obj {
		return append([]obj{{"episodeId": 6, "eventType": "grabbed", "sourceTitle": "series", "date": testNow.Add(-ago)}}, imported...)
	}
	for name, tc := range map[string]struct {
		queue, history []obj
		tags           []int
		want           bool
		missing        bool // the last episode
	}{
		"one still to import":      {packQueue("importBlocked"), grabbed(time.Hour), []int{7}, false, true},
		"one that never will be":   {packQueue("importBlocked"), grabbed(7 * time.Hour), []int{7}, true, true},
		"imported":                 {packQueue("importBlocked"), imported, []int{7}, true, false},
		"about to be tried again":  {packQueue("importPending"), imported, []int{7}, true, false},
		"still downloading":        {packQueue("downloading"), nil, []int{7}, false, false},
		"nothing came of it":       {packQueue("importBlocked"), nil, []int{7}, false, false},
		"one season":               {packQueue("importBlocked")[:2], imported, []int{7}, false, false},
		"not one of supervisarr's": {packQueue("importBlocked"), imported, []int{}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			have := allSix
			if tc.missing {
				have = allSix[:5]
			}
			s := &fakeArr{titles: []obj{series(1, obj{"tags": tc.tags})}, episodes: threeSeasons(have...), queue: tc.queue, history: tc.history}
			newHarness(t, nil, s, []string{"s1"}, nil).pass(t)
			got := slices.ContainsFunc(s.writes, func(w string) bool {
				return strings.HasPrefix(w, "DELETE queue/10") && strings.Contains(w, "removeFromClient=false")
			})
			if got != tc.want || len(s.writes) > 1 {
				t.Errorf("wrote %v", s.writes)
			}
		})
	}
}

// A pack that is given up on is replaced for all its episodes but the ones the user deleted.
func TestSwappedSeriesPackLeavesDeletedEpisodes(t *testing.T) {
	t.Parallel()
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: threeSeasons(), queue: packQueue("downloading"),
		history: []obj{{"episodeId": 1, "eventType": "episodeFileDeleted", "date": testNow.Add(-time.Hour)}}, season: []obj{seriesPack("another", 50, allSix)},
	}
	h := newHarness(t, nil, s, []string{"s1"}, nil)
	d, err := h.Details(t.Context(), "series", 1)
	if err != nil || d.Seasons[0].Episodes[0].State != Deleted || d.Seasons[0].Episodes[1].State != Coming {
		t.Errorf("error %v, first season %+v", err, d.Seasons)
	}
	h.dropDownload(t, 2)
	s.queue = nil
	h.clock = h.clock.Add(2 * time.Minute)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"another"})
	if got := fmt.Sprint(s.wanted[0]); got != "[2 3 4 5 6]" {
		t.Errorf("grabbed for episodes %s", got)
	}
}

func TestSeriesPackFoundForAnotherSeason(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		have    []int
		seasons map[string][]obj
		want    []string
	}{
		"before weak episodes of later seasons": {nil, map[string][]obj{
			"1": {pack("s1", 90, 1, 2), seriesPack("series", 50, allSix)},
			"2": {release("e3", 50, 3), release("e4", 1, 4)},
			"3": {release("e5", 2, 5), release("e6", 2, 6)},
		}, []string{"s1", "e3", "series"}},
		"for a season that lacks one episode": {[]int{3, 5, 6}, map[string][]obj{
			"1": {pack("s1", 90, 1, 2), seriesPack("series", 50, allSix)},
		}, []string{"s1", "series"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(tc.have...), seasons: tc.seasons}
			h := newHarness(t, nil, s, []string{"s1"}, nil)
			h.pass(t)
			h.pass(t)
			equal(t, "grabs", s.grabs, tc.want)
		})
	}
}

// Sonarr drops a pack by itself when it can't tell the show from its name, so no pass sees that it's done.
func TestRecallsAPackThatLeftTheQueueByItself(t *testing.T) {
	t.Parallel()
	from := func(hash, dropped string, hours int, ids ...int) (out []obj) {
		for _, id := range ids {
			out = append(out, obj{
				"episodeId": id, "eventType": "downloadFolderImported", "downloadId": hash, "sourceTitle": "s1",
				"date": testNow.Add(time.Duration(hours) * time.Hour), "data": obj{"droppedPath": fmt.Sprintf(dropped, id)},
			})
		}
		return out
	}
	const there = "/downloads/Pack/S01E0%d.mkv"
	mine := from("ABC", there, -9, 1, 2, 3)
	for name, tt := range map[string]struct {
		have    []int
		history []obj
		change  func(*fakeTorrents)
		want    bool
	}{
		"its files are there":              {have: []int{1, 2, 3}, history: mine, want: true},
		"some are deleted":                 {have: []int{3}, history: mine, want: true},
		"all are deleted, and none newer":  {history: mine, want: true},
		"another copy replaced it":         {have: []int{1, 2, 3}, history: slices.Concat(mine, from("def", there, -8, 1, 2, 3))},
		"another copy replaced part of it": {have: []int{1, 2, 3}, history: slices.Concat(mine, from("def", there, -8, 2, 3)), want: true},
		"it was moved since":               {have: []int{1, 2, 3}, history: from("ABC", "/elsewhere/%d.mkv", -9, 1, 2, 3)},
		"it isn't known where it was":      {have: []int{1, 2, 3}, history: from("ABC", "%.0d", -9, 1, 2, 3)},
		"the client doesn't have it":       {have: []int{1, 2, 3}, history: mine, change: func(f *fakeTorrents) { f.gone = true }},
		"the client is down":               {have: []int{1, 2, 3}, history: mine, change: func(f *fakeTorrents) { f.down = true }},
		"it's a single episode":            {have: []int{1, 2, 3}, history: mine, change: func(f *fakeTorrents) { f.files = f.files[:1] }},
	} {
		t.Run(name, func(t *testing.T) {
			torrents, names := oneSeason()
			torrents.files[3]["priority"] = 0
			address := torrents.serve(t)
			if tt.change != nil {
				tt.change(torrents)
			}
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(tt.have...), names: names, history: tt.history}
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(address, config.Stream))
			h.sleep = noSleep
			if err := h.StartFrom(t.Context(), "series", 1, 4); err != nil {
				t.Fatal(err)
			}
			h.pass(t)
			packs, err := h.store.Packs(t.Context(), h.key(t.Context(), "series", 1))
			if err != nil {
				t.Fatal(err)
			}
			if !tt.want {
				if len(packs) > 0 {
					t.Errorf("remembered %v", packs)
				}
				return
			}
			if want := (store.Pack{Hash: "abc", Name: "s1", Path: "/downloads/Pack"}); len(packs) != 1 || packs[0] != want {
				t.Fatalf("remembered %v, want %v", packs, want)
			}
			if !slices.Contains(torrents.chosen(), "3") {
				t.Errorf("the next episode wasn't chosen: %v", torrents.chosen())
			}
			equal(t, "grabs", s.grabs, nil)
			got, _ := json.Marshal(s.bodies)
			if !strings.Contains(string(got), `"path":"/downloads/Pack/S01E04.mkv"`) {
				t.Errorf("sent %s", got)
			}
		})
	}
}

func TestLeavesAPackInTheQueueToBeCleared(t *testing.T) {
	t.Parallel()
	torrents, names := oneSeason()
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: sixEpisodes(1), names: names,
		history: []obj{{"episodeId": 1, "eventType": "downloadFolderImported", "downloadId": "ABC", "sourceTitle": "s1", "date": testNow, "data": obj{"droppedPath": "/downloads/Pack/S01E01.mkv"}}},
		queue:   []obj{{"id": 101, "episodeId": 6, "seriesId": 1, "seasonNumber": 1, "downloadId": "ABC", "title": "s1", "status": "downloading", "size": 100, "sizeleft": 50}},
	}
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.sleep = noSleep
	h.pass(t)
	if packs, err := h.store.Packs(t.Context(), h.key(t.Context(), "series", 1)); err != nil || len(packs) > 0 {
		t.Errorf("remembered %v, %v", packs, err)
	}
}
