package supervisor

import (
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
)

// What a dry run couldn't find says nothing about a title that is live now.
func TestStuckTitles(t *testing.T) {
	t.Parallel()
	s := &fakeArr{titles: []obj{series(3, nil)}, episodes: []obj{episode(1, nil)}}
	h := newHarness(t, nil, s, []string{"s3"}, nil)
	wait := store.Decision{At: testNow.Add(-time.Hour), DryRun: true, Action: "wait", Kind: kindShow, Title: "S S01E01", Reason: "no usable release among 0 found"}
	stuck := func() bool {
		t.Helper()
		st, err := h.Status(t.Context())
		if err != nil || len(st.Titles) != 1 {
			t.Fatalf("%+v, %v", st.Titles, err)
		}
		return st.Titles[0].Stuck(h.clock)
	}
	if err := h.store.Record(t.Context(), wait); err != nil {
		t.Fatal(err)
	}
	if stuck() {
		t.Error("a dry run made it stuck")
	}
	h.pass(t) // whose own search comes to nothing
	if !stuck() {
		t.Error("it isn't stuck")
	}
	s.episodes[0]["hasFile"] = true
	if stuck() {
		t.Error("it's stuck though it's here")
	}
}
