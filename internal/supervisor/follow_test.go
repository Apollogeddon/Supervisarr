package supervisor

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func followOn(c *config.Config) { c.Watchlist.Follow = config.FollowOn }

// follows is one look at the watchlist, which has shows by TVDB ID, or films by TMDB ID.
func (h *harness) follows(t *testing.T, of string, ids ...int) {
	t.Helper()
	lib, err := h.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var titles []title
	for _, id := range ids {
		titles = append(titles, title{plex.Item{Type: of}, id})
	}
	if err := h.followWatchlist(t.Context(), titles, lib); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) reasons(t *testing.T) string {
	t.Helper()
	all, err := h.Decisions(t.Context(), 20)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range slices.Backward(all) {
		out = append(out, d.Action+": "+d.Reason)
	}
	return strings.Join(out, "\n")
}

func TestFollowsAShow(t *testing.T) {
	t.Parallel()
	h, f := aLongShow(t, obj{"monitored": false, "statistics": obj{"episodeFileCount": 2}}, followOn)
	f.episodes[1]["monitored"] = false // the user picked its copy
	before := f.episodes
	h.follows(t, plex.Show, 4)
	if got, want := f.monitored(), "SeasonSearch 2; SeasonSearch 3; SeasonSearch 4; false [1 12]; show true new all; true [11 21 22 31 32 41 42]"; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
	if got := h.reasons(t); got != "follow: on the watchlist; Sonarr gets new episodes and the 5 missing episodes" {
		t.Error(got)
	}
	// It's only done once, so that what the user sets later stays.
	f.writes, f.bodies = nil, nil
	h.follows(t, plex.Show, 4)
	if len(f.writes) > 0 {
		t.Errorf("did it again: %v", f.writes)
	}
	f.titles[0]["monitored"], f.episodes = true, before
	h.follows(t, plex.Show, 9)
	if got, want := f.monitored(), "PUT series/editor"; got != want { // it had asked for them itself
		t.Errorf("after it left: %s", got)
	}
	if left, err := h.store.Follows(t.Context()); err != nil || len(left) > 0 {
		t.Errorf("still has %v, %v", left, err)
	}
}

// What was deleted or watched stays away, unless Sonarr is looking for it, and a show that is on can have its new
// episodes off.
func TestFollowsWhatAShowLacks(t *testing.T) {
	t.Parallel()
	const rest = "false [1 31 32]; show true new all; true [11 12 21 22 41 42]"
	for name, c := range map[string]struct {
		items      string
		on         bool // whether Sonarr looks after the show
		next       bool // whether it's to get the episode to come
		here       bool // whether seasons 2 and 4 are there
		want, says string
	}{
		"off": {
			"all", false, true, false, "SeasonSearch 4; false [1 21 22 31 32]; show true new all; true [11 12 41 42]",
			"; Sonarr gets new episodes and the 1 missing episode, but not the 4 episodes you deleted or watched",
		},
		"on, and it lacks some": {
			"all", true, true, false, "SeasonSearch 2; SeasonSearch 4; " + rest,
			"; Sonarr gets new episodes and the 3 missing episodes, but not the 2 episodes you deleted or watched",
		},
		"an episode to come is off": {"all", true, false, true, rest, "; Sonarr gets new episodes, but not the 2 episodes you deleted or watched"},
		"new seasons are off":       {"none", true, true, true, rest, "; Sonarr gets new episodes, but not the 2 episodes you deleted or watched"},
		"nothing is off":            {"all", true, true, true, "", ", and Sonarr looks after it already"},
	} {
		h, f := aLongShow(t, obj{"monitored": c.on, "monitorNewItems": c.items, "statistics": obj{"episodeFileCount": 2}}, followOn)
		for _, id := range []int{21, 22, 31} {
			f.history = append(f.history, obj{"episodeId": id, "eventType": "episodeFileDeleted", "date": testNow})
		}
		if err := h.store.SetTicks(t.Context(), h.key(t.Context(), kindShow, 4), map[int]store.Tick{32: {Seen: true, At: testNow}}); err != nil {
			t.Fatal(err)
		}
		f.episodes[7]["monitored"] = c.next
		for _, i := range []int{2, 3, 6} {
			f.episodes[i]["hasFile"] = c.here
		}
		h.follows(t, plex.Show, 4)
		if got := f.monitored(); got != c.want {
			t.Errorf("%s: got %s\nwant %s", name, got, c.want)
		}
		if got := h.reasons(t); got != "follow: on the watchlist"+c.says {
			t.Errorf("%s: said %s", name, got)
		}
	}
}

func TestSearchesForOneShowAtATime(t *testing.T) {
	t.Parallel()
	h, f := aLongShow(t, obj{"statistics": obj{"episodeFileCount": 2}}, followOn)
	f.titles = append(f.titles, series(5, with(obj{"tags": []int{}, "monitored": true, "title": "Another"}, obj{"statistics": obj{"episodeFileCount": 2}})))
	for want := 1; want <= 2; want++ {
		h.follows(t, plex.Show, 4, 5)
		if got, err := h.store.Follows(t.Context()); err != nil || len(got) != want {
			t.Errorf("follows %d after pass %d, %v", len(got), want, err)
		}
	}
}

func TestStopsFollowingWhatLeft(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		viewed    int
		plexDown  bool
		all       bool // nothing that was asked for is missing
		watchlist []int
		want      string
		left      int
	}{
		"gets what was asked for": {watchlist: []int{9}, want: "false [31 32 42 1]; show true new none; true [11 12 21 22 41]"},
		"nothing missing":         {all: true, watchlist: []int{9}, want: "PUT series/editor"},
		"seen it all":             {viewed: 2, watchlist: []int{9}, left: 1},
		"Plex doesn't say":        {plexDown: true, watchlist: []int{9}, left: 1},
		"an empty watchlist":      {left: 1},
		"a title without an ID":   {watchlist: []int{9, 0}, left: 1},
		"still on it":             {watchlist: []int{4}, left: 1},
	} {
		v := &viewer{down: c.plexDown, held: []obj{{"ratingKey": "77", "leafCount": 2, "viewedLeafCount": c.viewed, "Guid": []obj{{"id": "tvdb://4"}}}}}
		h, f := aLongShow(t, obj{"statistics": obj{"episodeFileCount": 2}}, func(cfg *config.Config) {
			followOn(cfg)
			cfg.Plex.URL = v.serve(t)
		})
		h.follows(t, plex.Show, 4)
		f.writes, f.bodies = nil, nil
		if c.all {
			for _, e := range f.episodes {
				e["hasFile"] = e["id"] != 42
			}
		}
		h.follows(t, plex.Show, c.watchlist...)
		h.follows(t, plex.Show, c.watchlist...)
		left, err := h.store.Follows(t.Context())
		if got := f.monitored(); got != c.want || err != nil || len(left) != c.left {
			t.Errorf("%s: %v, follows %v\n got %s\nwant %s", name, err, left, got, c.want)
		}
		if name == "seen it all" {
			d, err := h.Kept(t.Context(), kindShow, 4)
			if err != nil || d.Follow == nil || !d.Follow.Finished {
				t.Errorf("says %+v, %v", d.Follow, err)
			}
		}
	}
}

func TestFollowsFilms(t *testing.T) {
	t.Parallel()
	of := func(id int, monitored, file bool) obj {
		return movie(id, obj{"tags": []int{}, "monitored": monitored, "hasFile": file})
	}
	f := &fakeArr{titles: []obj{of(1, false, true), of(2, false, false), of(3, true, false), of(4, false, true), movie(5, obj{"hasFile": true})}}
	h := newHarness(t, f, nil, nil, followOn)
	if err := h.store.SetFollow(t.Context(), "movie/4", store.Follow{Kind: kindFilm, ID: 4, Picked: true}); err != nil {
		t.Fatal(err)
	}
	h.follows(t, plex.Movie, 1, 2, 3, 4, 5)
	// Not one that was deleted, nor one whose copy the user picked, nor a stream.
	if len(f.writes) != 1 || f.bodies[0]["monitored"] != true || slices.Compare(anyInts(f.bodies[0]["movieIds"]), []int{1}) != 0 {
		t.Fatalf("wrote %v %v", f.writes, f.bodies)
	}
	f.titles[0]["monitored"] = true
	h.follows(t, plex.Movie, 9)
	if len(f.writes) != 2 || f.bodies[1]["monitored"] != false {
		t.Errorf("once they left: %v %v", f.writes, f.bodies)
	}
	left, err := h.store.Follows(t.Context())
	if _, waits := left["movie/3"]; err != nil || len(left) != 2 || !waits {
		t.Errorf("one that isn't here yet is dropped: %v, %v", left, err)
	}
}

func anyInts(v any) (out []int) {
	list, _ := v.([]any)
	for _, x := range list {
		n, _ := x.(float64)
		out = append(out, int(n))
	}
	return out
}

func TestPreviewsFollowing(t *testing.T) {
	t.Parallel()
	h, f := aLongShow(t, obj{"monitored": false, "statistics": obj{"episodeFileCount": 2}}, func(c *config.Config) { c.Watchlist.Follow = config.FollowPreview })
	h.follows(t, plex.Show, 4)
	if d, err := h.Kept(t.Context(), kindShow, 4); err != nil || !d.Previewed || d.Follow != nil {
		t.Errorf("says previewed %v, follow %v, %v", d.Previewed, d.Follow, err)
	}
	h.follows(t, plex.Show, 9)
	if d, err := h.Kept(t.Context(), kindShow, 4); err != nil || d.Previewed {
		t.Errorf("still previewed once it left: %v", err)
	}
	if len(f.writes) > 0 {
		t.Errorf("a preview wrote %v", f.writes)
	}
	all, err := h.Decisions(t.Context(), 9)
	if err != nil || len(all) != 2 || !all[0].DryRun || !all[1].DryRun {
		t.Errorf("said %+v, %v", all, err)
	}
	h.cfg.Watchlist.Follow = config.FollowOff
	h.follows(t, plex.Show, 4)
	if again, _ := h.Decisions(t.Context(), 9); len(again) != 2 {
		t.Errorf("it's off, and said %+v", again)
	}
}

func TestStopsFollowingWhenAsked(t *testing.T) {
	t.Parallel()
	h, f := aLongShow(t, obj{"statistics": obj{"episodeFileCount": 2}}, followOn)
	if err := h.StopFollowing(t.Context(), kindShow, 4); !errors.Is(err, ErrNotFollowed) {
		t.Errorf("before it's followed: %v", err)
	}
	h.follows(t, plex.Show, 4)
	if err := h.StopFollowing(t.Context(), kindShow, 4); err != nil || len(f.writes) == 0 {
		t.Fatalf("%v, wrote %v", err, f.writes)
	}
	f.titles[0]["monitored"] = false
	f.writes = nil
	h.follows(t, plex.Show, 4)
	if len(f.writes) > 0 {
		t.Errorf("followed it again: %v", f.writes)
	}
	h.follows(t, plex.Show, 9)
	h.follows(t, plex.Show, 4)
	if len(f.writes) == 0 {
		t.Error("not followed once it's back on the watchlist")
	}
	for _, c := range []struct {
		kind string
		id   int
	}{{kindFilm, 4}, {kindShow, 5}} {
		if err := h.StopFollowing(t.Context(), c.kind, c.id); !errors.Is(err, ErrUnknownTitle) {
			t.Errorf("%v: %v", c, err)
		}
	}
}
