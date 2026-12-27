package supervisor

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// rows returns the first column of a query on the database.
func (h *harness) rows(t *testing.T, query string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(h.dir, "supervisarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

const (
	searchRows = `SELECT concat_ws(' ', kind, title_id, season, episode, found, approved, outcome, reason) FROM search_log ORDER BY id`
	grabRows   = `SELECT concat_ws(' ', kind, title_id, season, episode, release, quality, indexer, seeders, enough_seeds, pack) FROM grabs ORDER BY id`
	waitRows   = `SELECT concat_ws(' ', key, ready - since) FROM waits ORDER BY key`
)

func rejected(guid string, why ...string) obj {
	return with(release(guid, 90), obj{"approved": false, "rejections": why})
}

func TestLogsHowAMovieSearchEnds(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		found  []obj
		broken map[string]bool
		want   string
	}{
		"grabbed": {[]obj{rejected("cam", "Bad quality"), release("ok", 50)}, nil, "movie 1 0 0 2 1 grabbed Bad quality"},
		"empty":   {nil, nil, "movie 1 0 0 0 0 empty "},
		"rejected": {
			[]obj{rejected("a", "Too big"), rejected("b", "Bad quality", "Too big"), rejected("c", "Bad quality"), rejected("d", "Bad quality")},
			nil, "movie 1 0 0 4 0 rejected Bad quality",
		},
		"refused": {[]obj{release("refused", 50)}, nil, "movie 1 0 0 1 1 refused "},
		"broken":  {nil, map[string]bool{"GET release": true}, "movie 1 0 0 0 0 broken "},
	} {
		t.Run(name, func(t *testing.T) {
			r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": tc.found}, refuse: map[string]bool{"refused": true}, broken: tc.broken}
			h := newHarness(t, r, nil, []string{"m1"}, nil)
			h.pass(t)
			equal(t, "searches", h.rows(t, searchRows), []string{tc.want})
		})
	}
}

func TestLogsShowSearchesAndGrabs(t *testing.T) {
	t.Parallel()
	quality := obj{"indexer": "Tracker", "quality": obj{"quality": obj{"name": "Bluray-1080p"}}}
	s := &fakeArr{
		titles:   []obj{series(1, nil)},
		episodes: []obj{episode(1, nil), episode(2, nil), episode(3, nil)},
		season:   []obj{with(release("one", 50, 1), quality), release("other show", 50, 99)},
		single:   map[string][]obj{"2": {with(release("two", 3, 2), quality)}, "3": {release("other show", 50, 99)}},
	}
	h := newHarness(t, nil, s, []string{"s1"}, nil)
	h.pass(t)
	equal(t, "searches", h.rows(t, searchRows), []string{
		"series 1 1 0 2 2 grabbed ", "series 1 1 2 1 1 grabbed ", "series 1 1 3 1 1 unwanted ",
	})
	equal(t, "grabs", h.rows(t, grabRows), []string{
		"series 1 1 0 one Bluray-1080p Tracker 50 1 0", "series 1 1 2 two Bluray-1080p Tracker 3 0 0",
	})
}

func TestLogsASeasonSearchThatTimesOut(t *testing.T) {
	t.Parallel()
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil), episode(2, nil)}, slow: true}
	h := newHarness(t, nil, s, []string{"s1"}, nil)
	h.pass(t)
	equal(t, "searches", h.rows(t, searchRows), []string{
		"series 1 1 0 0 0 broken ", "series 1 1 1 0 0 empty ", "series 1 1 2 0 0 empty ",
	})
}

func TestLogsHowLongTitlesTake(t *testing.T) {
	t.Parallel()
	at := func(minutes int) string {
		return testNow.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339)
	}
	movies := func(ready bool) []obj {
		file := obj{"hasFile": ready, "movieFile": obj{"dateAdded": at(10)}, "isAvailable": ready}
		return []obj{
			movie(1, obj{"added": at(-5), "hasFile": ready, "movieFile": obj{"dateAdded": at(10)}}),
			movie(2, with(obj{"added": at(-5000)}, file)), // out only now
			movie(3, obj{"added": at(-5), "hasFile": true}),
			movie(4, obj{"added": at(-5)}),
		}
	}
	shows := func(files int) []obj {
		return []obj{series(1, obj{"added": at(-5), "firstAired": "2020-01-01T00:00:00Z", "statistics": obj{"episodeFileCount": files}})}
	}
	r := &fakeArr{titles: movies(false)}
	s := &fakeArr{titles: shows(0), files: []obj{{"dateAdded": at(25)}, {"dateAdded": at(15)}}}
	h := newHarness(t, r, s, []string{"m1", "m2", "m3", "m4", "s1"}, nil)
	h.pass(t)
	equal(t, "waits", h.rows(t, waitRows), []string{"movie/1", "movie/2", "movie/4", "series/1"})

	r.titles, s.titles = movies(true), shows(2)
	want := []string{"movie/1 900", "movie/2 600", "movie/4", "series/1 1200"}
	for range 2 {
		h.clock = h.clock.Add(30 * time.Minute)
		h.pass(t)
		equal(t, "waits", h.rows(t, waitRows), want)
	}
}

func TestADryRunLogsNoMetrics(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {release("ok", 50)}}}
	h := newHarness(t, r, nil, []string{"m1"}, func(c *config.Config) { c.DryRun = true })
	h.pass(t)
	for _, query := range []string{searchRows, grabRows, waitRows} {
		equal(t, query, h.rows(t, query), nil)
	}
}

func TestKeepsMetricsLongerThanDecisions(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {release("ok", 50)}}}
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	h.pass(t)
	r.titles = []obj{movie(1, obj{"hasFile": true})}
	h.clock = testNow.Add(keepDecisions + time.Hour)
	h.pass(t)
	if n := len(h.rows(t, searchRows)) + len(h.rows(t, grabRows)) + len(h.rows(t, waitRows)); n != 3 {
		t.Errorf("%d rows after %s", n, keepDecisions)
	}
	equal(t, "decisions", h.rows(t, `SELECT title FROM decisions`), nil)
	h.clock = h.clock.Add(keepMetrics + time.Hour)
	h.pass(t)
	if n := len(h.rows(t, searchRows)) + len(h.rows(t, grabRows)) + len(h.rows(t, waitRows)); n != 0 {
		t.Errorf("%d rows after %s", n, keepMetrics)
	}
}
