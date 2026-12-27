package supervisor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

func TestReadsWhatIsToCome(t *testing.T) {
	t.Parallel()
	asked := map[string]int{}
	item := func(id, kind, at string) obj {
		return obj{"ratingKey": id, "type": kind, "originallyAvailableAt": at}
	}
	shelf := map[string][]obj{
		"new-for-you":               {item("early", "movie", "2026-07-01")},
		"highly-anticipated-movies": {item("undated", "movie", ""), item("c", "movie", "2026-12-01"), item("out", "movie", "2026-05-31"), item("seen", "movie", "2026-12-01")},
		"coming-soon":               {item("d", "show", "2026-08-01"), item("season", "season", "2026-08-01")},
		"trending-trailers":         {item("clip", "clip", "2026-08-01")},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/hubs/sections/home/")
		asked[name]++
		_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Metadata": shelf[name]}})
	}))
	defer srv.Close()
	var shelves []plex.Shelf
	for _, name := range []string{"new-for-you", "highly-anticipated-movies", "coming-soon?x=1", "trending-trailers", "other"} {
		shelves = append(shelves, plex.Shelf{Key: "/hubs/sections/home/" + name})
	}
	h := newHarness(t, &fakeArr{}, &fakeArr{}, nil, nil)
	h.plex = plex.New(srv.URL, "token")
	var got []string
	for _, key := range h.toCome(t.Context(), shelves, map[feed.Key]bool{{Kind: kindFilm, ID: "seen"}: true}) {
		got = append(got, key.ID)
	}
	equal(t, "titles", got, []string{"undated", "c", "d"})
	if len(asked) != 2 {
		t.Errorf("asked for %v", asked)
	}
}

func TestReadsAboutANewTitleAgainSooner(t *testing.T) {
	t.Parallel()
	for released, want := range map[string]int{"2020-01-01": 1, "2026-05-20": 2, "2027-01-01": 2} {
		asked := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			asked++
			_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Metadata": []obj{{"title": "T", "originallyAvailableAt": released}}}})
		}))
		h := newHarness(t, &fakeArr{}, nil, nil, nil)
		h.catalogue = plex.New(srv.URL, "token")
		for _, after := range []time.Duration{0, 24 * time.Hour, 8 * 24 * time.Hour, time.Hour} {
			h.clock = h.clock.Add(after)
			if a, err := h.about(t.Context(), "x"); err != nil || a.Title != "T" {
				t.Fatal(a, err)
			}
		}
		if srv.Close(); asked != want {
			t.Errorf("%s: asked %d times", released, asked)
		}
	}
}

// What was put on the watchlist before it's out waits, without a search, until it is.
func TestAWatchlistedTitleWaitsUntilItIsOut(t *testing.T) {
	t.Parallel()
	r := &fakeArr{adds: true, onAdd: func(o obj) { o["isAvailable"] = false }, single: map[string][]obj{"movie": {release("good", 50)}}}
	h := newHarness(t, r, nil, []string{"m9"}, nil)
	for range 3 {
		h.pass(t)
		h.clock = h.clock.Add(25 * time.Hour)
	}
	if len(r.titles) != 1 || len(r.searches) != 0 {
		t.Fatalf("has %v, searched %v", r.titles, r.searches)
	}
	r.titles[0]["isAvailable"] = true
	h.pass(t)
	equal(t, "grabs", r.grabs, []string{"good"})

	s := &fakeArr{adds: true, season: []obj{release("e1", 50, 1)}, single: map[string][]obj{"1": {release("e1", 50, 1)}}}
	h = newHarness(t, nil, s, []string{"s2"}, nil)
	s.episodes = []obj{episode(1, obj{"airDateUtc": h.clock.AddDate(0, 0, 10).Format(time.RFC3339)}), episode(2, obj{"airDateUtc": nil})}
	for range 3 {
		h.pass(t)
		h.clock = h.clock.Add(25 * time.Hour)
	}
	if len(s.titles) != 1 || len(s.searches) != 0 {
		t.Fatalf("has %v, searched %v", s.titles, s.searches)
	}
	h.clock = h.clock.Add(10 * 24 * time.Hour)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e1"})
}

func TestThePageHasWhatIsToCome(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		watchlist: []string{"f1"}, similar: map[string][]string{"f1": {"f2", "f3", "f4", "s5"}}, shelf: []string{"f6"},
		released: map[string]string{"f3": "2026-05-01", "f4": "2026-07-01", "s5": "2026-08-01", "f6": "2026-04-01"},
	}
	h := f.harness(t, &fakeArr{}, &fakeArr{}, nil)
	h.refresh(t)
	saved, _, err := h.savedFeed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	page := headings(t, h)
	equal(t, "films to come", page[feed.FilmsToCome], []string{"f4"})
	equal(t, "shows to come", page[feed.ShowsToCome], []string{"s5"})
	// Waiting for one isn't ignoring it, which would count against it once it's out.
	if _, ok := saved.Shown["movie f4"]; ok || saved.Shown["movie f2"].IsZero() {
		t.Errorf("shown: %v", saved.Shown)
	}
}
