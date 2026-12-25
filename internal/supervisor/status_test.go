package supervisor

import (
	"context"
	"errors"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

func statuses(t *testing.T, h *harness) (Status, map[string]TitleStatus) {
	t.Helper()
	st, err := h.Status(context.Background())
	if err != nil || len(st.Problems) > 0 {
		t.Fatal(err, st.Problems)
	}
	out := map[string]TitleStatus{}
	for _, title := range st.Titles {
		out[title.Title] = title
	}
	return st, out
}

func TestMovieStates(t *testing.T) {
	r := &fakeArr{
		titles: []obj{
			movie(1, obj{"title": "Ready", "hasFile": true}), movie(2, obj{"title": "Coming"}),
			movie(3, obj{"title": "Unaired", "isAvailable": false}), movie(4, obj{"title": "Looking"}),
			movie(5, obj{"title": "Not mine", "tags": []int{1}}),
		},
		queue: []obj{{"movieId": 2}},
	}
	h := newHarness(t, r, nil, []string{"m1", "m2", "m3", "m4"}, nil)
	h.pass(t)
	st, got := statuses(t, h)
	if len(got) != 4 || !st.Last.At.Equal(testNow) || st.Last.Err != nil {
		t.Errorf("%d titles, last pass %+v", len(got), st.Last)
	}
	for title, want := range map[string]State{"Ready": Ready, "Coming": Coming, "Unaired": Unaired, "Looking": Looking} {
		if got[title].State != want {
			t.Errorf("%s is %s", title, got[title].State)
		}
	}
	if l := got["Looking"]; l.Reason != "no usable release among 0 found" || !l.Next.Equal(testNow.Add(retryAfter)) {
		t.Errorf("looking: %+v", l)
	}
}

func TestShowStates(t *testing.T) {
	s := &fakeArr{
		free:   1e12,
		titles: []obj{series(1, nil)},
		episodes: []obj{
			episode(3, nil), episode(1, nil), episode(2, obj{"hasFile": true}), episode(4, nil), episode(5, nil),
			episode(6, obj{"seasonNumber": 0}), episode(7, obj{"airDateUtc": "2030-01-01T00:00:00Z"}), episode(8, obj{"seasonNumber": 2}),
		},
		queue:   []obj{{"episodeId": 3}},
		history: []obj{{"episodeId": 1, "eventType": "episodeFileDeleted", "date": "2026-05-01T00:00:00Z"}},
	}
	h := newHarness(t, nil, s, []string{"s1"}, func(c *config.Config) { c.Watchlist.Mode = config.Download })
	h.pass(t)
	_, got := statuses(t, h)
	show := got["S"]
	if len(show.Seasons) != 2 || show.State != Coming || !show.CanSearch() || !show.CanGetAgain() || show.Reason == "" {
		t.Fatalf("%+v", show)
	}
	want := []State{Deleted, Ready, Coming, Looking, Later}
	for i, e := range show.Seasons[0].Episodes {
		if e != want[i] {
			t.Errorf("episode %d is %s, not %s", i+1, e, want[i])
		}
	}
}

func TestSearchNow(t *testing.T) {
	r := &fakeArr{titles: []obj{movie(1, nil)}}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil)}}
	h := newHarness(t, r, s, []string{"m1", "s1"}, nil)
	h.pass(t)
	h.pass(t)
	if len(r.searches) != 1 || len(s.searches) != 1 {
		t.Fatalf("searches %v %v", r.searches, s.searches)
	}
	for _, kind := range []string{"movie", "series"} {
		if err := h.SearchNow(context.Background(), kind, 1); err != nil {
			t.Fatal(err)
		}
	}
	h.pass(t)
	if len(r.searches) != 2 || len(s.searches) != 2 {
		t.Errorf("searches %v %v", r.searches, s.searches)
	}
	for _, kind := range []string{"movie", "series", "other"} {
		if err := h.SearchNow(context.Background(), kind, 9); !errors.Is(err, ErrUnknownTitle) {
			t.Errorf("%s: got %v", kind, err)
		}
	}
}

func TestGetAgain(t *testing.T) {
	before := obj{"episodeId": 1, "eventType": "episodeFileDeleted", "date": "2026-05-01T00:00:00Z"}
	after := obj{"episodeId": 1, "eventType": "episodeFileDeleted", "date": "2026-06-02T00:00:00Z"}
	r := &fakeArr{titles: []obj{movie(1, nil)}, history: []obj{before}, single: map[string][]obj{"movie": {release("film", 50)}}}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil)}, history: []obj{before}, single: map[string][]obj{"1": {release("one", 50, 1)}}}
	h := newHarness(t, r, s, []string{"m1", "s1"}, nil)
	h.pass(t)
	if _, got := statuses(t, h); got["M"].State != Deleted || got["S"].State != Deleted || len(r.grabs)+len(s.grabs) > 0 {
		t.Fatalf("not deleted: %+v, grabs %v %v", got, r.grabs, s.grabs)
	}
	for _, kind := range []string{"movie", "series"} {
		if err := h.GetAgain(context.Background(), kind, 1); err != nil {
			t.Fatal(err)
		}
	}
	h.pass(t)
	equal(t, "grabs", append(r.grabs, s.grabs...), []string{"film", "one"})

	// Deleting it a second time sticks too.
	r.history, s.history = []obj{before, after}, []obj{before, after}
	h.clock = testNow.Add(48 * retryAfter)
	h.pass(t)
	equal(t, "grabs", append(r.grabs, s.grabs...), []string{"film", "one"})
	if _, got := statuses(t, h); got["M"].State != Deleted || got["S"].State != Deleted {
		t.Errorf("after deleting again: %+v", got)
	}
}

func TestStatusWithAnAppDown(t *testing.T) {
	r := &fakeArr{titles: []obj{movie(1, nil)}}
	s := &fakeArr{broken: map[string]bool{"GET series": true}}
	h := newHarness(t, r, s, []string{"m1"}, nil)
	if h.Pass(context.Background()) == nil {
		t.Fatal("no error")
	}
	st, err := h.Status(context.Background())
	if err != nil || len(st.Titles) != 1 || len(st.Problems) != 1 || st.Last.Err == nil {
		t.Errorf("%+v, error %v", st, err)
	}
}
