package supervisor

import (
	"errors"
	"slices"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

func TestFind(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{titles: []obj{movie(2, obj{"hasFile": true}), movie(1, nil)}}, &fakeArr{}, nil, nil)
	found, err := h.Find(t.Context(), "x")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range found {
		got = append(got, f.Kind+" "+f.Title)
		if f.Have != (f.Title == "Two") {
			t.Errorf("%s: have it is %v", f.Title, f.Have)
		}
	}
	if want := []string{"movie One", "series Looked up", "movie Two"}; !slices.Equal(got, want) {
		t.Errorf("found %v, want %v", got, want)
	}
	h.radarr.broken = map[string]bool{"GET movie/lookup": true}
	if _, err := h.Find(t.Context(), "x"); err == nil {
		t.Error("no error with Radarr down")
	}
}

func TestRequest(t *testing.T) {
	t.Parallel()
	radarr, sonarr := &fakeArr{titles: []obj{movie(1, obj{"hasFile": true}), movie(5, obj{"tags": []int{}})}}, &fakeArr{}
	h := newHarness(t, radarr, sonarr, []string{"m1"}, nil)
	ask := func(kind string, id int, want error) {
		t.Helper()
		if _, err := h.Request(t.Context(), kind, id); !errors.Is(err, want) {
			t.Errorf("%s %d: got error %v, want %v", kind, id, err, want)
		}
	}
	ask("movie", 1, ErrHaveIt)
	ask("movie", 5, ErrHaveIt)         // in Radarr, but not one supervisarr manages
	ask("movie", 3, ErrNotOnPlex)      // Plex has the name with other IDs
	ask("series", 20, ErrUnknownTitle) // nobody has searched for it
	ask("other", 1, ErrUnknownTitle)
	if _, err := h.Find(t.Context(), "x"); err != nil {
		t.Fatal(err)
	}
	ask("movie", 2, nil)
	ask("series", 20, nil)
	h.pass(t)
	if !slices.Contains(radarr.writes, "POST movie") || !slices.Contains(sonarr.writes, "POST series") {
		t.Errorf("the next pass added %v and %v", radarr.writes, sonarr.writes)
	}

	// One that the user deleted comes back.
	radarr.titles = []obj{movie(1, nil)}
	radarr.history = []obj{{"eventType": "movieFileDeleted", "date": "2026-05-01T00:00:00Z"}}
	ask("movie", 1, nil)
	if d, err := h.Details(t.Context(), "movie", 1); err != nil || d.State != Looking {
		t.Errorf("after asking for a deleted movie: %s, error %v", d.State, err)
	}
}

func TestDryRunRefusesRequests(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, nil, nil, func(c *config.Config) { c.DryRun = true })
	if _, err := h.Request(t.Context(), "movie", 2); !errors.Is(err, ErrDryRun) {
		t.Errorf("got error %v", err)
	}
	if items, err := h.plex.Watchlist(t.Context()); err != nil || len(items) != 0 {
		t.Errorf("the watchlist has %v, error %v", items, err)
	}
}
