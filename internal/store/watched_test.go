package store

import (
	"maps"
	"testing"
	"time"
)

func TestTicks(t *testing.T) {
	s := open(t, t.TempDir())
	ctx := t.Context()
	at := func(n int64) time.Time { return time.Unix(n, 0) }
	set := func(ticks map[int]Tick) {
		t.Helper()
		if err := s.SetTicks(ctx, "show/1", ticks); err != nil {
			t.Fatal(err)
		}
	}
	want := func(what string, ticks map[int]Tick, untold int, seen ...int) {
		t.Helper()
		got, err := s.Ticks(ctx, "show/1")
		if err != nil || !maps.Equal(got, ticks) {
			t.Errorf("%s: %v, %v", what, got, err)
		}
		all, err := s.Untold(ctx)
		if err != nil || len(all["show/1"]) != untold {
			t.Errorf("%s: Plex is still to hear of %v, %v", what, all, err)
		}
		done, err := s.SeenEpisodes(ctx, "show/1", "episode/")
		ok := err == nil && len(done) == len(seen)
		for _, e := range seen {
			ok = ok && done[e]
		}
		if !ok {
			t.Errorf("%s: %v watched, %v", what, done, err)
		}
	}
	want("nothing", nil, 0)
	set(nil)
	here, plex := Tick{Seen: true, At: at(10)}, Tick{Seen: true, Told: true, At: at(10)}
	set(map[int]Tick{5: here, 6: plex})
	want("both", map[int]Tick{5: here, 6: plex}, 1, 5, 6)
	set(map[int]Tick{5: {Told: true, At: at(9)}})
	want("something older", map[int]Tick{5: here, 6: plex}, 1, 5, 6)
	if err := s.ForgetTick(ctx, "show/1", 5); err != nil {
		t.Fatal(err)
	}
	want("what Plex is still to hear of stays", map[int]Tick{5: here, 6: plex}, 1, 5, 6)
	changed := Tick{At: at(11)}
	set(map[int]Tick{5: changed})
	if err := s.ToldPlex(ctx, "show/1", 5, here); err != nil {
		t.Fatal(err)
	}
	want("told of what it was before", map[int]Tick{5: changed, 6: plex}, 1, 6)
	if err := s.ToldPlex(ctx, "show/1", 5, changed); err != nil {
		t.Fatal(err)
	}
	changed.Told = true
	want("told", map[int]Tick{5: changed, 6: plex}, 0, 6)
	if err := s.WantAgain(ctx, "episode/6", at(20)); err != nil {
		t.Fatal(err)
	}
	want("asked for again", map[int]Tick{5: changed, 6: plex}, 0)
	plex.At = at(30)
	set(map[int]Tick{6: plex})
	want("watched again", map[int]Tick{5: changed, 6: plex}, 0, 6)
	if err := s.ForgetTick(ctx, "show/1", 6); err != nil {
		t.Fatal(err)
	}
	want("forgotten", map[int]Tick{5: changed}, 0)
}
