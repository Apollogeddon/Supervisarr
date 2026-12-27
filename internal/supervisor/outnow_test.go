package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func outNow(c *config.Config) { c.ForYouRows.FilmsOutNow, c.ForYouRows.ShowsOutNow = 10, 10 }

// atHome is what Radarr says of a film that can be had.
var atHome = obj{"status": "released"}

// offer has the feed suggest titles for the rows in Plex, by their headings. All came out last month.
func (p *picking) offer(t *testing.T, rows map[string][]int) {
	t.Helper()
	saved := savedFeed{Plex: []feed.Row{}}
	for heading, ids := range rows {
		row := feed.Row{Heading: heading}
		for _, id := range ids {
			row.Picks = append(row.Picks, feed.Pick{Title: feed.Title{Key: feed.Key{Kind: p.kind, ID: p.plexID(id)}, Name: fmt.Sprintf("T%d", id), Released: p.clock.AddDate(0, -1, 0)}, Reason: "Like others"})
		}
		saved.Plex = append(saved.Plex, row)
	}
	body, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.store.SaveFeed(t.Context(), body, p.clock); err != nil {
		t.Fatal(err)
	}
}

func (p *picking) said(t *testing.T, action string) []string {
	t.Helper()
	decisions, err := p.Decisions(t.Context(), 200)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range decisions {
		if d.Action == action {
			out = append(out, d.Title+" | "+d.Reason)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// shown returns supervisarr with a film in the row of what is out now.
func shown(t *testing.T, change func(*config.Config)) *picking {
	t.Helper()
	p := newPicking(t, kindFilm, nil, func(c *config.Config) {
		if outNow(c); change != nil {
			change(c)
		}
	})
	p.app.found = map[int]obj{2: atHome}
	p.offer(t, map[string][]int{feed.FilmsOutNow: {2}})
	p.app.single["movie"] = []obj{goodFilm()}
	p.pass(t)
	p.arrives(2)
	p.clock = p.clock.Add(time.Hour)
	p.pass(t)
	if len(p.home.made) != 1 || p.home.made[0].title != "Films out now" {
		t.Fatalf("made %+v", p.home.made)
	}
	return p
}

func TestARowOfWhatIsOutNow(t *testing.T) {
	t.Parallel()
	p := shown(t, nil)
	if got := p.saved(t, 2); got.Row != store.RowOutNow || got.Arrived.IsZero() {
		t.Errorf("saved %+v", got)
	}
	equal(t, "picked", p.said(t, "pick"), []string{"T2 | Like others, for Films out now"})
	equal(t, "calls", p.home.calls, []string{"POST /library/collections", "POST /hubs/sections/1/manage", "PUT /hubs/sections/1/manage/custom.collection.1.901/move"})
	p.pass(t)
	if len(p.home.calls) != 3 {
		t.Errorf("went on with %v", p.home.calls[3:])
	}

	// The one for the user goes before it, though it's made later.
	p.offer(t, map[string][]int{feed.FilmsForYou: {3}})
	p.app.found[3] = atHome
	p.app.history, p.app.single["movie"] = nil, []obj{with(release("next", 50), obj{"infoHash": "BB"})}
	p.pass(t)
	p.has(3)["hasFile"] = true
	p.home.held["1"] = append(p.home.held["1"], plexTitle("601", 3))
	p.pass(t)
	equal(t, "order", p.home.order["1"], []string{"Films for you", "Films out now"})
	if len(p.home.made) != 2 || !slices.Equal(p.home.made[0].items, []string{"600"}) || !slices.Equal(p.home.made[1].items, []string{"601"}) {
		t.Errorf("made %+v and %+v", p.home.made[0], p.home.made[1:])
	}

	// Playing one takes it out of its own row, and leaves the other alone.
	p.home.calls, p.home.held["1"][1]["viewCount"] = nil, 1
	p.pass(t)
	equal(t, "calls", p.home.calls, []string{"DELETE /library/collections/901"})
	equal(t, "watchlist", p.onList(t), []string{"m2"})
	equal(t, "said", p.said(t, "request"), []string{"T2 | you started it from Films out now in Plex"})
}

func TestTheRowOutNowGoesAfterTheOther(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, outNow)
	p.offer(t, map[string][]int{feed.FilmsOutNow: {3}})
	p.app.found = map[int]obj{3: atHome}
	p.app.history, p.app.single["movie"] = nil, []obj{with(release("next", 50), obj{"infoHash": "BB"})}
	p.pass(t)
	p.has(3)["hasFile"] = true
	p.home.held["1"] = append(p.home.held["1"], plexTitle("601", 3))
	p.pass(t)
	equal(t, "order", p.home.order["1"], []string{"Films for you", "Films out now"})
	// Only once, so that it stays where the user puts it.
	p.home.calls = nil
	p.pass(t)
	equal(t, "calls", p.home.calls, nil)
}

func TestARenamedRowIsYours(t *testing.T) {
	t.Parallel()
	p := shown(t, nil)
	p.home.made[0].title = "Mine"
	p.pass(t)
	if len(p.home.made) != 2 || p.home.made[1].title != "Films out now" {
		t.Fatalf("has %d rows", len(p.home.made))
	}
	p.home.held["1"][1]["viewCount"] = 1
	p.pass(t)
	if len(p.home.made) != 1 || p.home.made[0].title != "Mine" || len(p.home.made[0].items) != 1 {
		t.Errorf("left %+v", p.home.made)
	}
}

func TestNoFilmThatIsOnlyInCinemas(t *testing.T) {
	t.Parallel()
	for heading, change := range map[string]func(*config.Config){feed.FilmsOutNow: outNow, feed.FilmsForYou: nil} {
		p := newPicking(t, kindFilm, nil, change)
		p.offer(t, map[string][]int{heading: {2, 3, 4}})
		p.app.found = map[int]obj{
			2: {"status": "inCinemas", "isAvailable": true}, 3: {"status": "inCinemas", "digitalRelease": "2026-07-01T00:00:00Z"}, 4: {"status": "inCinemas", "digitalRelease": "2026-05-20T00:00:00Z"},
		}
		p.app.single["movie"] = []obj{goodFilm()}
		p.pass(t)
		if p.has(2) != nil || p.has(3) != nil || p.has(4) == nil || len(p.app.searches) != 1 {
			t.Errorf("%s: added %v after the searches %v", heading, p.app.titles, p.app.searches)
		}
		// They aren't given up on, only asked about again the next day.
		lookups := p.app.lookups
		p.arrives(4)
		p.app.found[2] = atHome
		p.pass(t)
		if p.app.lookups != lookups || p.has(2) != nil {
			t.Errorf("%s: asked %d times more", heading, p.app.lookups-lookups)
		}
		p.clock = p.clock.Add(25 * time.Hour)
		p.pass(t)
		if p.has(2) == nil {
			t.Errorf("%s: it's out by now", heading)
		}
	}
	t.Run("when Radarr can't tell", func(t *testing.T) {
		p := newPicking(t, kindFilm, nil, outNow)
		p.offer(t, map[string][]int{feed.FilmsOutNow: {2}})
		p.app.broken = map[string]bool{"GET movie/lookup/tmdb": true}
		_ = p.Pass(t.Context())
		equal(t, "writes", p.app.writes, nil)
		equal(t, "searches", p.app.searches, nil)
	})
}

func TestTheEmptiestRowGoesFirst(t *testing.T) {
	t.Parallel()
	live := func(kind, row string, n int) (out []*store.Pick) {
		for i := range n {
			out = append(out, &store.Pick{Kind: kind, Row: row, ID: fmt.Sprint(kind, row, i), At: testNow.Add(-48 * time.Hour), Grabbed: testNow.Add(-47 * time.Hour), Arrived: testNow.Add(-46 * time.Hour)})
		}
		return out
	}
	for name, tc := range map[string]struct {
		you, now int // that it has
		want     int
	}{
		"both empty":          {0, 0, 2},
		"half and none":       {10, 0, 3},
		"for its size":        {8, 5, 2}, // 12 of 20 to go, and 5 of 10
		"for its size, again": {12, 5, 3},
		"the other is full":   {20, 9, 3},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPicking(t, kindFilm, nil, func(c *config.Config) { outNow(c); c.ForYouRows.Films, c.ForYouRows.PerDay = 20, 20 })
			p.offer(t, map[string][]int{feed.FilmsForYou: {2}, feed.FilmsOutNow: {3}})
			p.app.found = map[int]obj{2: atHome, 3: atHome}
			for i, x := range slices.Concat(live(kindFilm, "", tc.you), live(kindFilm, store.RowOutNow, tc.now)) {
				x.Known, x.App, x.Key = 100+i, 100+i, fmt.Sprint(1000+i)
				if err := p.store.SavePick(t.Context(), *x); err != nil {
					t.Fatal(err)
				}
				p.app.titles = append(p.app.titles, obj{"id": x.App, "tmdbId": x.Known, "title": "L", "tags": []int{pickTag}, "path": fmt.Sprint("/films/L", i), "hasFile": true})
				p.home.held["1"] = append(p.home.held["1"], plexTitle(x.Key, x.Known))
			}
			p.app.single["movie"] = []obj{goodFilm()}
			p.pass(t)
			if p.has(tc.want) == nil || p.has(5-tc.want) != nil {
				t.Errorf("picked for the other row")
			}
		})
	}
}

func TestATitleIsInOneRow(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindFilm, nil, func(c *config.Config) { outNow(c); c.DryRun, c.ForYouRows.Films, c.ForYouRows.FilmsOutNow = true, 2, 8 })
	both := []int{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	p.app.found = map[int]obj{}
	for _, id := range both {
		p.app.found[id] = atHome
	}
	p.offer(t, map[string][]int{feed.FilmsForYou: both, feed.FilmsOutNow: both})
	p.pass(t)
	equal(t, "writes", p.app.writes, nil)
	equal(t, "searches", p.app.searches, nil)
	got := p.said(t, "pick")
	var you, now []string
	for _, line := range got {
		title, why, _ := strings.Cut(line, " | ")
		if strings.HasSuffix(why, ", for Films out now") {
			now = append(now, title)
		} else {
			you = append(you, title)
		}
	}
	equal(t, "for you", you, []string{"T2", "T3"})
	equal(t, "out now", now, []string{"T10", "T11", "T4", "T5", "T6", "T7", "T8", "T9"})

	// With no more than these the new row gets the best, or it would stay empty.
	p = newPicking(t, kindFilm, nil, func(c *config.Config) { outNow(c); c.DryRun = true })
	p.app.found = map[int]obj{2: atHome, 3: atHome}
	p.offer(t, map[string][]int{feed.FilmsForYou: {2, 3}, feed.FilmsOutNow: {2, 3}})
	p.pass(t)
	equal(t, "picked", p.said(t, "pick"), []string{"T2 | Like others, for Films out now", "T3 | Like others, for Films out now"})
}

// Every row of 25 can fill up, at the pace that is set.
func TestLongRowsFillUp(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindFilm, nil, func(c *config.Config) {
		c.DryRun, c.ForYouRows.Films, c.ForYouRows.FilmsOutNow = true, 25, 25
	})
	var you, now []int
	p.app.found = map[int]obj{}
	for i := range plexKept {
		you, now = append(you, 100+i), append(now, 200+i)
		p.app.found[100+i], p.app.found[200+i] = atHome, atHome
	}
	p.offer(t, map[string][]int{feed.FilmsForYou: you, feed.FilmsOutNow: now})
	p.pass(t)
	if got := p.said(t, "pick"); len(got) != 50 {
		t.Errorf("would pick %d", len(got))
	}
}

func TestShowsOutNow(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindShow, nil, outNow)
	p.offer(t, map[string][]int{feed.ShowsOutNow: {2}})
	p.app.episodes = airing([]obj{episode(1, nil), episode(2, nil)})
	p.app.season = []obj{release("e1", 50, 1), release("e2", 50, 2)}
	p.app.single = map[string][]obj{"1": {release("e1", 50, 1)}}
	p.pass(t)
	equal(t, "grabs", p.app.grabs, []string{"e1"})
	p.has(2)["statistics"] = obj{"episodeFileCount": 1}
	p.home.held["2"] = append(p.home.held["2"], plexTitle("600", 2))
	p.pass(t)
	if len(p.home.made) != 1 || p.home.made[0].title != "Shows out now" || p.home.made[0].library != "2" {
		t.Errorf("made %+v", p.home.made)
	}
}

// What removes a suggestion, and what keeps it, is the same for every row.
func TestTheRowOutNowIsAsSafe(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*picking)
		gone   bool
	}{
		"nobody played it": {func(*picking) {}, true},
		"somebody else played": {func(p *picking) {
			p.home.history = []obj{{"accountID": 5, "type": "movie", "ratingKey": "600", "title": "T2", "viewedAt": p.clock.Unix()}}
		}, false},
		"rated":               {func(p *picking) { p.home.held["1"][1]["userRating"] = 8 }, false},
		"playing":             {func(p *picking) { p.home.sessions = []obj{{"ratingKey": "600"}} }, false},
		"another tag":         {func(p *picking) { p.has(2)["tags"] = []int{pickTag, 9} }, false},
		"Plex doesn't answer": {func(p *picking) { p.home.broken = "/history/all" }, false},
		"too soon":            {func(p *picking) { p.clock = p.clock.Add(-3 * 24 * time.Hour) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := shown(t, nil)
			p.app.mayErase, p.app.single["movie"], p.app.writes = true, nil, nil
			p.clock = p.clock.Add(14*24*time.Hour + time.Hour)
			tc.change(p)
			_ = p.Pass(t.Context())
			if (p.has(2) == nil) != tc.gone {
				t.Errorf("wrote %v", p.app.writes)
			}
		})
	}
	t.Run("deleted in Plex", func(t *testing.T) {
		p := shown(t, nil)
		p.home.held["1"] = p.home.held["1"][:1]
		p.has(2)["hasFile"] = false
		p.pass(t)
		p.clock = p.clock.Add(2 * time.Hour)
		p.pass(t)
		if p.has(2) != nil || p.marksOf(t)["m2"] != store.NotInterested {
			t.Errorf("has %v, and marked %v", p.has(2), p.marksOf(t))
		}
	})
}

// Those of 0.18.0 have no row, and its feed only the page's.
func TestPicksFromBeforeAreForYou(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, outNow)
	if got := p.saved(t, 2); got.Row != "" || p.home.made[0].title != "Films for you" {
		t.Errorf("saved %+v and made %+v", got, p.home.made[0])
	}
	r := &rows{Supervisor: p.Supervisor, picks: []*store.Pick{{Kind: kindFilm}}}
	if you, now := r.slots(plexRow{kindFilm, ""}), r.slots(plexRow{kindFilm, store.RowOutNow}); you != 9 || now != 10 {
		t.Errorf("%d and %d to go", you, now)
	}
}

func TestReadsTheShelvesByDate(t *testing.T) {
	t.Parallel()
	asked := map[string]int{}
	item := func(id, kind, at string) obj {
		return obj{"ratingKey": id, "type": kind, "originallyAvailableAt": at}
	}
	shelf := map[string][]obj{
		"new-for-you":               {item("a", "movie", "2026-05-01"), item("old", "movie", "2020-05-01"), item("early", "movie", "2026-07-01"), item("seen", "movie", "2026-05-01")},
		"best-movies-of-2026":       {item("b", "movie", "2026-02-01"), item("undated", "movie", "")},
		"highly-anticipated-movies": {item("c", "movie", "2026-12-01"), item("out", "movie", "2026-05-31")},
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
	for _, name := range []string{"new-for-you", "best-movies-of-2026", "highly-anticipated-movies", "coming-soon?x=1", "trending-trailers", "other"} {
		shelves = append(shelves, plex.Shelf{Key: "/hubs/sections/home/" + name})
	}
	for rows, want := range map[bool][]string{true: {"a", "b", "undated", "c", "d"}, false: {"c", "d"}} {
		clear(asked)
		h := newHarness(t, &fakeArr{}, &fakeArr{}, nil, func(c *config.Config) { c.ForYouRows.Enabled = rows })
		h.plex = plex.New(srv.URL, "token")
		var got []string
		for _, key := range h.byDate(t.Context(), shelves, map[feed.Key]bool{{Kind: kindFilm, ID: "seen"}: true}) {
			got = append(got, key.ID)
		}
		equal(t, "titles", got, want)
		if n := len(asked); n != map[bool]int{true: 4, false: 2}[rows] || asked["other"]+asked["trending-trailers"] > 0 {
			t.Errorf("asked for %v", asked)
		}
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

// What was put on the watchlist from the rows of what is to come waits, without a search, until it's out.
func TestAWatchlistedTitleWaitsUntilItIsOut(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindFilm, nil, func(c *config.Config) { c.ForYouRows.Enabled = false })
	p.app.onAdd = func(o obj) { o["isAvailable"] = false }
	p.app.single["movie"] = []obj{goodFilm()}
	body, err := json.Marshal(savedFeed{Rows: []feed.Row{{Heading: feed.FilmsToCome, Picks: []feed.Pick{{Title: feed.Title{Key: feed.Key{Kind: kindFilm, ID: "m9"}, Name: "T9", Released: p.clock.AddDate(0, 2, 0)}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.store.SaveFeed(t.Context(), body, p.clock); err != nil {
		t.Fatal(err)
	}
	if err := p.AddSuggested(t.Context(), kindFilm, "m9"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		p.pass(t)
		p.clock = p.clock.Add(25 * time.Hour)
	}
	if p.has(9) == nil || len(p.app.searches) != 0 {
		t.Fatalf("has %v, searched %v", p.has(9), p.app.searches)
	}
	p.has(9)["isAvailable"] = true
	p.pass(t)
	equal(t, "grabs", p.app.grabs, []string{"good"})

	s := newPicking(t, kindShow, nil, func(c *config.Config) { c.ForYouRows.Enabled = false })
	if err := s.plex.AddToWatchlist(t.Context(), "s2"); err != nil {
		t.Fatal(err)
	}
	s.app.episodes = []obj{episode(1, obj{"airDateUtc": s.clock.AddDate(0, 0, 10).Format(time.RFC3339)}), episode(2, obj{"airDateUtc": nil})}
	s.app.season = []obj{release("e1", 50, 1)}
	s.app.single = map[string][]obj{"1": {release("e1", 50, 1)}}
	for range 3 {
		s.pass(t)
		s.clock = s.clock.Add(25 * time.Hour)
	}
	if s.has(2) == nil || len(s.app.searches) != 0 {
		t.Fatalf("has %v, searched %v", s.has(2), s.app.searches)
	}
	s.clock = s.clock.Add(10 * 24 * time.Hour)
	s.pass(t)
	equal(t, "grabs", s.app.grabs, []string{"e1"})
}

func TestTheFeedHasTheRowsForPlex(t *testing.T) {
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
	of := func(heading string) (out []string) {
		for _, p := range saved.forPlex(heading) {
			if len(p.People) > 0 {
				t.Errorf("saved the people of %s", p.ID)
			}
			out = append(out, p.ID)
		}
		slices.Sort(out)
		return out
	}
	equal(t, "for you", of(feed.FilmsForYou), []string{"f2", "f3", "f6"})
	equal(t, "out now", of(feed.FilmsOutNow), []string{"f3", "f6"})
	equal(t, "to come, in Plex", of(feed.FilmsToCome), nil)
	page := headings(t, h)
	equal(t, "films to come", page[feed.FilmsToCome], []string{"f4"})
	equal(t, "shows to come", page[feed.ShowsToCome], []string{"s5"})
	if page[feed.FilmsOutNow] != nil || page[feed.ShowsOutNow] != nil {
		t.Errorf("the page has %v", page)
	}
	// Waiting for one isn't ignoring it, which would count against it once it's out.
	if _, ok := saved.Shown["movie f4"]; ok || saved.Shown["movie f2"].IsZero() {
		t.Errorf("shown: %v", saved.Shown)
	}

	// One that Plex had not long ago leaves its place to others.
	if err := h.store.SavePick(t.Context(), store.Pick{Kind: kindFilm, ID: "f3", Over: h.clock}); err != nil {
		t.Fatal(err)
	}
	h.refresh(t)
	if saved, _, err = h.savedFeed(t.Context()); err != nil {
		t.Fatal(err)
	}
	equal(t, "out now", of(feed.FilmsOutNow), []string{"f6"})
}

// The feed of an older version has nothing for the new rows, so they'd stay empty for a day.
func TestRenewsAFeedFromBeforeTheRows(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body string
		want bool
	}{"before": {`{"Rows": [], "Genres": null}`, true}, "since": {`{"Rows": [], "Plex": []}`, false}} {
		f := &fakeCatalogue{watchlist: []string{"f1"}, similar: map[string][]string{"f1": {"f2"}}}
		h := f.harness(t, &fakeArr{}, nil, nil)
		if err := h.store.SaveFeed(t.Context(), []byte(tc.body), h.clock); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
		done := make(chan struct{})
		go func() { h.KeepForYou(ctx); close(done) }()
		for ctx.Err() == nil {
			if saved, _, _ := h.savedFeed(t.Context()); saved.forPlex(feed.FilmsForYou) != nil {
				break
			}
			if !tc.want {
				time.Sleep(200 * time.Millisecond)
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		stop()
		<-done
		if saved, _, _ := h.savedFeed(t.Context()); (saved.forPlex(feed.FilmsForYou) != nil) != tc.want {
			t.Errorf("%s: renewed is %v", name, !tc.want)
		}
	}
}
