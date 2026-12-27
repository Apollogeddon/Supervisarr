package supervisor

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// keeping configures a permanent library of each type, and one for cartoons.
func keeping(t *testing.T, change func(*config.Config)) func(*config.Config) {
	t.Helper()
	url, _ := serveLibraries(t, plexLibrary("Films", "movie", "/films"), plexLibrary("Cartoons", "movie", "/cartoons"), plexLibrary("Series", "show", "/series"))
	return func(c *config.Config) {
		c.Plex.URL, c.Plex.Token = url, "token"
		c.Radarr.KeepProfile = "other"
		c.Libraries.Permanent = []config.Library{
			{Name: "Cartoons", Type: config.Movies, Match: config.Match{Genre: config.Values{"animation"}}},
			{Name: "Films", Type: config.Movies},
			{Name: "Series", Type: config.Shows},
		}
		if change != nil {
			change(c)
		}
	}
}

func (f *fakeArr) sent(t *testing.T, key string, value any) obj {
	t.Helper()
	for _, b := range f.bodies {
		if b[key] == value {
			return b
		}
	}
	t.Errorf("nothing sent with %s %v: %v", key, value, f.bodies)
	return obj{}
}

func keepers() (r, s *fakeArr) {
	r = &fakeArr{roots: []string{"/temp/films", "/films", "/cartoons"}, titles: []obj{movie(1, obj{"hasFile": true, "genres": []string{"Animation"}})}, queue: []obj{{"id": 5, "movieId": 1, "downloadId": "A"}}}
	s = &fakeArr{
		roots: []string{"/temp/series", "/series"}, titles: []obj{series(1, obj{"statistics": obj{"episodeFileCount": 2}})}, episodes: []obj{episode(1, nil), episode(2, nil)},
		queue: []obj{{"id": 6, "episodeId": 1, "seriesId": 1, "downloadId": "B"}, {"id": 7, "episodeId": 2, "seriesId": 1, "downloadId": "B"}, {"id": 8, "episodeId": 9, "seriesId": 3, "downloadId": "C"}},
	}
	return r, s
}

func TestKeep(t *testing.T) {
	t.Parallel()
	r, s := keepers()
	h := newHarness(t, r, s, nil, keeping(t, nil)) // neither is on the watchlist any more
	for _, kind := range []string{"movie", "series"} {
		if err := h.Keep(t.Context(), kind, 1); err != nil {
			t.Fatal(err)
		}
	}
	keeping := func(of func(context.Context, string, int) (Details, error)) {
		t.Helper()
		for _, kind := range []string{"movie", "series"} {
			// What it has are its streams, and not what is to be kept.
			if d, err := of(t.Context(), kind, 1); err != nil || !d.Keeping {
				t.Errorf("%s: keeping it is %v, error %v", kind, d.Keeping, err)
			}
		}
	}
	keeping(h.Details)
	h.pass(t)
	b := r.sent(t, "rootFolderPath", "/cartoons")
	if b["moveFiles"] != false || b["applyTags"] != "remove" || b["qualityProfileId"] != 1.0 {
		t.Errorf("sent %v", b)
	}
	if b = s.sent(t, "rootFolderPath", "/series"); b["qualityProfileId"] != nil {
		t.Errorf("sent %v", b)
	}
	r.sent(t, "name", "RescanMovie")
	s.sent(t, "name", "RescanSeries")
	if slices.Contains(r.writes, "DELETE movie/1") || slices.Contains(s.writes, "DELETE series/1") {
		t.Errorf("removed: %v %v", r.writes, s.writes)
	}
	const how = "?blocklist=false&removeFromClient=false&skipRedownload=true"
	if !slices.Contains(r.writes, "DELETE queue/5"+how) || slices.Contains(s.writes, "DELETE queue/8"+how) ||
		slices.Contains(s.writes, "DELETE queue/6"+how) == slices.Contains(s.writes, "DELETE queue/7"+how) {
		t.Errorf("queue: %v %v", r.writes, s.writes)
	}
	searched := func() bool {
		return slices.ContainsFunc(r.bodies, func(b obj) bool { return b["name"] == "MoviesSearch" })
	}

	// Its app still has the streams, so a search now would only be for something better.
	r.titles = []obj{movie(1, obj{"hasFile": true, "tags": []int{}})}
	s.titles = []obj{series(1, obj{"tags": []int{}})}
	keeping(h.Kept)
	h.pass(t)
	s.sent(t, "name", "SeriesSearch")
	if searched() {
		t.Error("searched too early")
	}
	h.clock = h.clock.Add(time.Hour)
	h.pass(t)
	if !searched() {
		t.Error("never searched")
	}
	before := len(r.bodies) + len(s.bodies)
	h.pass(t)
	if n := len(r.bodies) + len(s.bodies); n != before {
		t.Errorf("sent %d more", n-before)
	}
	equal(t, "grabs", append(r.grabs, s.grabs...), nil)
}

func TestKeepInDownloadMode(t *testing.T) {
	t.Parallel()
	r, _ := keepers()
	h := newHarness(t, r, nil, []string{"m1"}, keeping(t, func(c *config.Config) { c.Watchlist.Mode = config.Download }))
	if err := h.Keep(t.Context(), "movie", 1); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	if b := r.sent(t, "rootFolderPath", "/cartoons"); b["moveFiles"] != true {
		t.Errorf("sent %v", b)
	}
	r.sent(t, "name", "MoviesSearch")
	for _, w := range r.writes {
		if w != "PUT movie/editor" && w != "POST command" {
			t.Errorf("also did %s", w)
		}
	}
}

func TestKeepTriesAgain(t *testing.T) {
	t.Parallel()
	r, _ := keepers()
	r.broken = map[string]bool{"PUT movie/editor": true}
	h := newHarness(t, r, nil, nil, keeping(t, nil))
	if err := h.Keep(t.Context(), "movie", 1); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	r.broken = nil
	h.pass(t)
	r.sent(t, "rootFolderPath", "/cartoons")
}

func TestKeepInADryRun(t *testing.T) {
	t.Parallel()
	r, _ := keepers()
	h := newHarness(t, r, nil, []string{"m1"}, keeping(t, func(c *config.Config) { c.DryRun = true }))
	if err := h.Keep(t.Context(), "movie", 1); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	equal(t, "writes", r.writes, nil)
	if keeps, err := h.store.Keeps(t.Context()); len(keeps) > 0 || err != nil {
		t.Errorf("still to keep %v, %v", keeps, err)
	}
	d, err := h.Decisions(t.Context(), 9)
	if err != nil || len(d) == 0 || !slices.ContainsFunc(d, func(d store.Decision) bool { return d.Action == "keep" && d.Reason == "you asked to; goes in Cartoons" }) {
		t.Errorf("decisions %+v, %v", d, err)
	}
}

func TestWhatCannotBeKept(t *testing.T) {
	t.Parallel()
	r, s := keepers()
	h := newHarness(t, r, s, nil, nil)
	for want, x := range map[error]struct {
		kind string
		id   int
	}{ErrNowhereToKeep: {"movie", 1}, ErrUnknownTitle: {"series", 9}} {
		if err := h.Keep(t.Context(), x.kind, x.id); !errors.Is(err, want) {
			t.Errorf("%v: %v", x, err)
		}
	}
	if err := h.Keep(t.Context(), "book", 1); !errors.Is(err, ErrUnknownTitle) {
		t.Error(err)
	}
	if _, got := statuses(t, h); got["M"].KeepsIn != "" {
		t.Error("offers to keep it")
	}
}

// Logs goes without the links to one app's titles while that is down.
func TestPages(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil)}}
	s := &fakeArr{titles: []obj{series(2, obj{"tags": []int{}})}}
	h := newHarness(t, r, s, nil, nil)
	if got := h.Pages(t.Context()); !slices.Equal(got, []Page{{"movie", 1, "M"}, {"series", 2, "S"}}) {
		t.Errorf("got %v", got)
	}
	r.broken = map[string]bool{"GET movie": true}
	if got := h.Pages(t.Context()); !slices.Equal(got, []Page{{"series", 2, "S"}}) {
		t.Errorf("with Radarr down: %v", got)
	}
}
