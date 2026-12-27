package supervisor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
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
	t.Parallel()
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
	t.Parallel()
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
	want := []State{Deleted, Ready, Coming, Looking, Later, Unaired}
	for i, e := range show.Seasons[0].Episodes {
		if e.State != want[i] {
			t.Errorf("episode %d is %s, not %s", i+1, e.State, want[i])
		}
	}
}

func TestSearchNow(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestStatusDetails(t *testing.T) {
	t.Parallel()
	quality := obj{"quality": obj{"name": "Bluray-1080p"}}
	r := &fakeArr{
		titles: []obj{
			movie(1, obj{"title": "Ready", "hasFile": true, "runtime": 95, "movieFile": obj{"quality": quality}}),
			movie(2, obj{"title": "Coming"}), movie(3, obj{"title": "Stuck", "added": "2026-01-01T00:00:00Z"}),
			movie(4, obj{"title": "Soon", "isAvailable": false, "inCinemas": "2026-06-02T00:00:00Z", "physicalRelease": "2026-07-01T00:00:00Z", "digitalRelease": "2026-06-20T00:00:00Z"}),
		},
		queue:  []obj{{"movieId": 2, "size": 100, "sizeleft": 25}},
		single: map[string][]obj{"movie": {rejected("cam", "Bad quality")}},
	}
	s := &fakeArr{
		titles: []obj{series(1, obj{"added": "2020-02-01T00:00:00Z"})},
		episodes: []obj{
			episode(1, nil), episode(2, obj{"airDateUtc": "2026-05-01T00:00:00Z"}),
			episode(4, obj{"airDateUtc": "2026-06-09T00:00:00Z"}), episode(3, obj{"airDateUtc": "2026-06-08T00:00:00Z"}),
		},
		single: map[string][]obj{"1": {with(release("one", 50, 1), obj{"quality": quality})}},
	}
	h := newHarness(t, r, s, []string{"m1", "m2", "m3", "m4", "s1"}, nil)
	h.pass(t)
	s.queue = []obj{{"episodeId": 1, "size": 10, "sizeleft": 5, "timeleft": "00:05:00"}}
	r.titles[0]["movieFile"].(obj)["dateAdded"] = "2026-05-30T00:00:00Z"
	_, got := statuses(t, h)
	if m := got["Ready"]; !m.Arrived.Equal(time.Date(2026, 5, 30, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("arrived %s", m.Arrived)
	}
	if m := got["Ready"]; m.Quality != "Bluray-1080p" || m.Runtime != 95 {
		t.Errorf("ready: %+v", m)
	}
	if m := got["Coming"]; m.Download != (arr.Download{Size: 100, Left: 25}) {
		t.Errorf("coming: %+v", m)
	}
	if m := got["Stuck"]; m.TurnedDown != "Bad quality" || !m.Since.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("stuck: %+v", m)
	}
	if m := got["Soon"]; m.Upcoming == nil || !m.Upcoming.At.Equal(time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("soon: %+v", m.Upcoming)
	}
	show := got["S"]
	if show.Upcoming == nil || show.Upcoming.Season != 1 || show.Upcoming.Episode != 3 || show.Grab == nil || show.Grab.Release != "one" || show.Grab.Seeders != 50 ||
		show.Download != (arr.Download{Size: 10, Left: 5, TimeLeft: arr.Span(5 * time.Minute)}) || !show.Since.Equal(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("show: %+v", show)
	}
	// One of them could take far longer than the other.
	s.queue = append(s.queue, obj{"episodeId": 2, "size": 10, "sizeleft": 5})
	if _, got = statuses(t, h); got["S"].Download.TimeLeft != 0 {
		t.Errorf("an estimate of %s for only some of it", time.Duration(got["S"].Download.TimeLeft))
	}
}

func TestUsualTime(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, nil, nil, nil)
	for key, took := range map[string]time.Duration{"a": time.Minute, "b": time.Hour, "c": 20 * time.Minute} {
		if err := errors.Join(h.store.StartWait(t.Context(), key, key, testNow.Add(-took)), h.store.EndWait(t.Context(), key, testNow)); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := statuses(t, h); st.Usual != 20*time.Minute {
		t.Errorf("usually %s", st.Usual)
	}
	h.clock = testNow.Add(usualOver + time.Hour)
	if st, _ := statuses(t, h); st.Usual != 0 {
		t.Errorf("%s from titles that arrived long ago", st.Usual)
	}
}

func TestPoster(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, &fakeArr{}, nil, nil)
	for _, kind := range []string{"movie", "series"} {
		if b, err := h.Poster(t.Context(), kind, 1); string(b) != "poster" || err != nil {
			t.Errorf("%s: %q %v", kind, b, err)
		}
		if _, err := h.Poster(t.Context(), kind, 2); err == nil {
			t.Errorf("%s: no error for a missing poster", kind)
		}
	}
	if _, err := h.Poster(t.Context(), "other", 1); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("got %v", err)
	}
}

func TestDetails(t *testing.T) {
	t.Parallel()
	// The show and movie share a name, and another show's name starts with it.
	r := &fakeArr{titles: []obj{movie(1, obj{"title": "Fable", "added": "2026-06-01T11:00:00Z"})}, single: map[string][]obj{"movie": {release("film", 50)}}}
	s := &fakeArr{
		titles:   []obj{series(1, obj{"title": "Fable"}), series(2, obj{"title": "Fable Stories"})},
		episodes: []obj{episode(1, obj{"title": "Pilot"}), episode(2, obj{"airDateUtc": nil})},
	}
	h := newHarness(t, r, s, []string{"m1", "s1", "s2"}, nil)
	h.pass(t)
	r.titles = []obj{movie(1, obj{"title": "Fable", "hasFile": true, "movieFile": obj{"dateAdded": "2026-06-01T12:30:00Z"}})}
	h.pass(t)

	film, err := h.Details(t.Context(), "movie", 1)
	if err != nil || film.State != Ready || film.Took != 90*time.Minute || len(film.History) != 1 || film.History[0].Action != "grab" || film.Grab == nil {
		t.Errorf("film: %+v, error %v", film, err)
	}
	show, err := h.Details(t.Context(), "series", 1)
	if err != nil || len(show.History) != 1 || show.History[0].Title != "Fable S01E01" || show.Reason == "" || show.Took != 0 {
		t.Errorf("show: %+v, error %v", show, err)
	}
	if e := show.Seasons[0].Episodes; len(e) != 2 || e[0].Title != "Pilot" || e[1].State != Unaired || len(show.Aired()[0].Episodes) != 1 {
		t.Errorf("episodes: %+v", e)
	}
	for kind, id := range map[string]int{"movie": 9, "series": 0, "other": 1} {
		if _, err := h.Details(t.Context(), kind, id); !errors.Is(err, ErrUnknownTitle) {
			t.Errorf("%s %d: got %v", kind, id, err)
		}
	}
	s.broken = map[string]bool{"GET episode": true}
	if _, err := h.Details(t.Context(), "series", 1); err == nil || errors.Is(err, ErrUnknownTitle) {
		t.Errorf("with Sonarr down: %v", err)
	}
}
