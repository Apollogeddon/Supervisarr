package supervisor

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// A stream that leaves the watchlist stays where it can be watched and removed, and gets nothing more.
func TestLetsGoOfAStreamThatLeavesTheWatchlist(t *testing.T) {
	t.Parallel()
	h, f, _ := aShow(t, false, false)
	f.mayErase = true
	f.episodes = append(f.episodes, episode(41, obj{"seasonNumber": 4, "episodeNumber": 1}))
	f.season = []obj{pack("new", 50, 41)}
	if err := h.plex.RemoveFromWatchlist(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	for range 45 { // also once the note would have been pruned
		h.later(t, 24*time.Hour)
	}
	if len(f.searches) > 0 || len(f.titles) != 1 || slices.ContainsFunc(f.writes, func(w string) bool { return strings.HasPrefix(w, "DELETE") }) {
		t.Errorf("searched %v, wrote %v, has %d titles", f.searches, f.writes, len(f.titles))
	}
	d, err := h.Details(t.Context(), kindShow, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !d.LetGo || d.State != Ready || d.CanSearch() || d.Listing != OffList {
		t.Errorf("let go %t, %s, searches %t, listed %q", d.LetGo, d.State, d.CanSearch(), d.Listing)
	}
	told, err := h.Decisions(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, one := range told {
		if one.Action == "let go" {
			n++
		}
	}
	if n > 1 {
		t.Errorf("said so %d times", n)
	}

	// It goes on once it's back.
	if err := h.plex.AddToWatchlist(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	h.later(t, 5*time.Minute)
	if len(f.searches) == 0 {
		t.Error("didn't look for its new episode")
	}
}

func TestRemovesAStreamThatWasLetGo(t *testing.T) {
	t.Parallel()
	h, f, _ := aShow(t, false, false)
	f.mayErase = true
	if err := h.plex.RemoveFromWatchlist(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	gone, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{All: true})
	if err != nil || !gone || len(f.titles) > 0 {
		t.Errorf("gone %t, %v; it has %v", gone, err, f.titles)
	}
}

// Those that were let go long ago don't make the watchlist look too short.
func TestLetsGoOfMoreThanAFewInTime(t *testing.T) {
	t.Parallel()
	var many []obj
	var on []string
	for i := 1; i <= 25; i++ {
		many, on = append(many, movie(i, obj{"hasFile": true})), append(on, "m"+itoa(i))
	}
	h := newHarness(t, &fakeArr{titles: many}, nil, slices.Clone(on), nil)
	h.pass(t)
	for i, m := range on[:20] {
		if err := h.plex.RemoveFromWatchlist(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if i%5 == 4 {
			h.later(t, 5*time.Minute)
		}
	}
	lib, err := h.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	h.remove(t.Context(), []title{{plex.Item{Title: "25", Type: plex.Movie}, 25}}, lib)
	if len(lib.letGo) != 24 {
		t.Errorf("let go of %d", len(lib.letGo))
	}
}
