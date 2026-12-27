package supervisor

import (
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
)

func TestKeptTitles(t *testing.T) {
	t.Parallel()
	mine := func(id int, more obj) obj {
		out := movie(id, with(obj{"tags": []int{}, "monitored": true}, more))
		out["title"], out["added"] = "Title "+strconv.Itoa(id), testNow.Add(-time.Duration(id)*time.Hour)
		return out
	}
	shows := func(id int, more obj) obj {
		out := series(id, with(obj{"tags": []int{}, "monitored": true}, more))
		out["title"], out["added"] = "Title "+strconv.Itoa(id), testNow.Add(-time.Duration(id)*time.Hour)
		return out
	}
	friday := testNow.AddDate(0, 0, 4)
	r := &fakeArr{titles: []obj{
		movie(1, nil), // supervisarr's
		mine(2, obj{"hasFile": true}),
		mine(3, nil),
		mine(4, obj{"isAvailable": false, "digitalRelease": friday}),
		mine(5, obj{"hasFile": true}), // not on the watchlist
		mine(6, obj{"hasFile": true}), // nor is this, but the user asked to keep it
		mine(7, nil),
	}, queue: []obj{{"id": 5, "movieId": 7, "downloadId": "A"}}}
	s := &fakeArr{titles: []obj{
		shows(12, obj{"statistics": obj{"episodeFileCount": 8, "episodeCount": 8}, "nextAiring": friday}),
		shows(13, obj{"statistics": obj{"episodeFileCount": 2, "episodeCount": 5}, "nextAiring": testNow.Add(-time.Hour)}),
		shows(14, obj{"statistics": obj{"episodeCount": 5}, "monitored": false}),
	}}
	h := newHarness(t, r, s, []string{"m1", "m2", "m3", "m4", "m7", "s12", "s13", "s14"}, nil)
	if got, err := h.KeptTitles(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("before the watchlist was read: %+v, error %v", got, err)
	}
	h.pass(t)
	if err := h.store.Record(t.Context(), store.Decision{At: testNow, Action: "keep", Kind: "movie", Title: "Title 6"}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.AddKeep(t.Context(), h.key(t.Context(), "movie", 6), store.Keep{Kind: "movie", ID: 6, At: testNow}); err != nil {
		t.Fatal(err)
	}
	got, err := h.KeptTitles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i := range got {
		got[i].Added = time.Time{}
		if got[i].Next != nil && got[i].Next.Equal(friday) {
			got[i].Next = &friday
		}
	}
	want := []KeptTitle{
		{Kind: "movie", ID: 2, Title: "Title 2", State: Ready},
		{Kind: "movie", ID: 3, Title: "Title 3", State: Looking},
		{Kind: "movie", ID: 4, Title: "Title 4", State: Unaired, Next: &friday},
		{Kind: "movie", ID: 6, Title: "Title 6", State: Ready, Keeping: true},
		{Kind: "movie", ID: 7, Title: "Title 7", State: Coming},
		{Kind: "series", ID: 12, Title: "Title 12", State: Ready, Next: &friday},
		{Kind: "series", ID: 13, Title: "Title 13", State: Ready, Missing: 3},
		{Kind: "series", ID: 14, Title: "Title 14", State: Looking, Missing: 5, Idle: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("kept %+v", got)
	}
	// They are never counted with supervisarr's own.
	st, err := h.Status(t.Context())
	if err != nil || slices.ContainsFunc(st.Titles, func(x TitleStatus) bool { return x.ID != 1 }) {
		t.Errorf("status has %+v, error %v", st.Titles, err)
	}
	r.broken = map[string]bool{"GET movie": true}
	if got, err := h.KeptTitles(t.Context()); err == nil || len(got) != 3 {
		t.Errorf("with Radarr down: %d titles, error %v", len(got), err)
	}
}
