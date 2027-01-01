package store

import (
	"slices"
	"testing"
	"time"
)

func TestSeen(t *testing.T) {
	s, ctx := open(t, t.TempDir()), t.Context()
	show := Marked{Kind: "series", ID: "a", Title: "Low Tide", Year: 2020, At: time.Unix(5, 0)}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	states := func(undone bool) []SeenState {
		t.Helper()
		all, err := s.Seen(ctx, undone)
		check(err)
		var out []SeenState
		for _, p := range all[Marked{Kind: "series", ID: "a"}] {
			out = append(out, p.State)
		}
		return out
	}
	same := func(what string, got []SeenState, want ...SeenState) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", what, got, want)
		}
	}
	marks := func() int {
		t.Helper()
		all, err := s.Marks(ctx)
		check(err)
		return len(all)
	}
	parts := []SeenPart{{Season: 1, Episode: 1, Plex: "1", State: SeenBefore}, {Season: 1, Episode: 2, Plex: "2"}, {Season: 1, Episode: 3, Plex: "3"}}
	check(s.SetSeen(ctx, show, parts))
	check(s.ToldSeen(ctx, "series", "a", parts[1]))
	check(s.SetSeen(ctx, show, parts)) // which Plex isn't told of again
	same("marked twice", states(false), SeenBefore, SeenTold, SeenHere)

	check(s.Unsee(ctx, "series", "a"))
	same("taken back", states(false))
	same("but Plex has to hear of one", states(true), SeenUndone)
	if marks() != 0 {
		t.Error("the mark is still there")
	}
	check(s.SetSeen(ctx, show, parts[1:2]))
	same("marked again meanwhile", states(true), SeenTold)
	check(s.Unsee(ctx, "series", "a"))
	parts[1].State = SeenUndone
	check(s.ToldSeen(ctx, "series", "a", parts[1]))
	same("Plex has heard", states(true))

	check(s.SetSeen(ctx, show, parts[:1]))
	check(s.SetSeen(ctx, show, parts[2:]))
	check(s.DropSeen(ctx, "series", "a", parts[:1]))
	if same("without one", states(true), SeenHere); marks() != 1 {
		t.Error("the mark went with the first")
	}
	check(s.DropSeen(ctx, "series", "a", parts[2:]))
	if marks() != 0 {
		t.Error("the mark stayed after the last")
	}

	check(s.Cache(ctx, "x", []byte("1"), time.Unix(50, 0)))
	check(s.Outdate(ctx, "x"))
	if got, err := s.Cached(ctx, "x", time.Unix(10, 0)); err != nil || got != nil {
		t.Errorf("got %q, %v", got, err)
	}
}
