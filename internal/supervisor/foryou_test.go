package supervisor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// fakeCatalogue is both plex.tv and the server. Films are "f<tmdb>" there and shows "s<tvdb>".
type fakeCatalogue struct {
	similar   map[string][]string
	watchlist []string
	shelf     []string
	credits   map[string][]string // what is by the same people as each title
	genres    map[string]string   // of each title that isn't a drama
	released  map[string]string   // when each title came out that isn't from 2020
	series    map[string]string   // the collection of each film that is in one
	held      []obj
	history   []obj
	pages     map[string][]string // the titles on the page of each genre
	episodes  map[string][]obj    // of each show
	ticked    map[string]bool     // what the account has as watched
	broken    string              // the start of the paths that fail
	added     []string
	asked     []string
}

func (f *fakeCatalogue) serve(t *testing.T) string {
	kind := func(id string) string {
		if id[0] == 's' {
			return plex.Show
		}
		return plex.Movie
	}
	item := func(id string) obj {
		return obj{"ratingKey": id, "guid": "plex://" + kind(id) + "/" + id, "rating": 7.1, "title": "Title " + id, "type": kind(id), "year": 2020}
	}
	items := func(ids []string) []obj {
		out := []obj{}
		for _, id := range ids {
			out = append(out, item(id))
		}
		return out
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != "token" {
			t.Errorf("%s: no token", r.URL)
		}
		f.asked = append(f.asked, r.URL.Path)
		if f.broken != "" && strings.HasPrefix(r.URL.Path, f.broken) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		reply := func(c obj) { _ = json.NewEncoder(w).Encode(obj{"MediaContainer": c}) }
		switch r.URL.Path {
		case "/library/sections":
			reply(obj{"Directory": []obj{{"key": "1", "type": "movie", "title": "Films"}, {"key": "9", "type": "artist", "title": "Music"}}})
		case "/library/sections/1/all":
			reply(obj{"Metadata": f.held})
		case "/status/sessions/history/all":
			if r.URL.Query().Get("accountID") != "1" {
				t.Error("asked for everyone's history")
			}
			reply(obj{"totalSize": len(f.history), "Metadata": f.history})
		case "/library/sections/watchlist/all":
			reply(obj{"totalSize": len(f.watchlist), "Metadata": items(f.watchlist)})
		case "/hubs/sections/home":
			reply(obj{"Hub": []obj{{"key": "/hubs/x?type=1", "title": "Trending"}, {"key": "/hubs/genres", "type": "directory"}, {"key": "https://elsewhere.example/", "title": "Elsewhere"}}})
		case "/hubs/x":
			reply(obj{"Metadata": items(f.shelf)})
		case "/library/search":
			id := strings.TrimPrefix(r.URL.Query().Get("query"), "Title ")
			reply(obj{"SearchResults": []obj{{"id": "external", "SearchResult": []obj{{"Metadata": item("f999")}, {"Metadata": item(id)}}}}})
		case "/actions/addToWatchlist":
			f.added = append(f.added, r.URL.Query().Get("ratingKey"))
		case "/actions/scrobble", "/actions/unscrobble":
			if f.ticked == nil {
				f.ticked = map[string]bool{}
			}
			f.ticked[r.URL.Query().Get("key")] = r.URL.Path == "/actions/scrobble"
		default:
			if genre, ok := strings.CutPrefix(r.URL.Path, "/library/categories/"); ok {
				genre, shelf, one := strings.Cut(genre, "/")
				switch {
				case f.pages[genre] == nil:
					http.NotFound(w, r)
				case !one:
					at := r.URL.Path + "/"
					reply(obj{"Hub": []obj{{"key": at + "trending-trailers", "type": "clip"}, {"key": at + "genre-popular", "type": "mixed"}, {"key": at + "random", "type": "mixed"}}})
				case shelf == "genre-popular":
					reply(obj{"Metadata": items(f.pages[genre])})
				default:
					t.Errorf("asked for the shelf %s", shelf)
				}
				return
			}
			if id, ok := strings.CutPrefix(r.URL.Path, "/hubs/credits/"); ok {
				reply(obj{"Metadata": items(f.credits[id])})
				return
			}
			id, ok := strings.CutPrefix(r.URL.Path, "/library/metadata/")
			if id, state := strings.CutSuffix(id, "/userState"); state {
				seen := 0
				for _, e := range f.episodes[id] {
					if f.ticked[fmt.Sprint(e["ratingKey"])] {
						seen++
					}
				}
				views := 0
				if f.ticked[id] {
					views = 1
				}
				reply(obj{"UserState": obj{"viewCount": views, "viewedLeafCount": seen, "lastViewedAt": lastSeen(500)}})
				return
			}
			if id, children := strings.CutSuffix(id, "/children"); children {
				show, season, one := strings.Cut(id, "-")
				out := []obj{}
				for _, e := range f.episodes[show] {
					n := e["parentIndex"].(int)
					key := fmt.Sprintf("%s-%d", show, n)
					switch {
					case one && strconv.Itoa(n) == season:
						e = maps.Clone(e)
						if f.ticked[fmt.Sprint(e["ratingKey"])] {
							e["viewCount"] = 1
						}
						out = append(out, e)
					case !one && !slices.ContainsFunc(out, func(x obj) bool { return x["ratingKey"] == key }):
						out = append(out, obj{"ratingKey": key, "index": n})
					}
				}
				reply(obj{"Metadata": out})
				return
			}
			if id, related := strings.CutSuffix(id, "/related"); related {
				hubs := []obj{{"hubIdentifier": "similarTitles", "key": "/hubs/filler"}}
				if len(f.credits[id]) > 0 {
					hubs = append(hubs, obj{"hubIdentifier": "more-from-credits", "key": "/hubs/credits/" + id})
				}
				reply(obj{"Hub": hubs})
				return
			}
			if id, all := strings.CutSuffix(id, "/grandchildren"); all {
				reply(obj{"totalSize": len(f.episodes[id]), "Metadata": f.episodes[id]})
				return
			}
			if !ok || id == "f404" {
				http.NotFound(w, r)
				return
			}
			scheme := "tmdb://"
			if id[0] == 's' {
				scheme = "tvdb://"
			}
			collections := []obj{}
			if in := f.series[id]; in != "" {
				collections = append(collections, obj{"guid": "collection://" + in})
			}
			similar := []obj{}
			for _, x := range f.similar[id] {
				similar = append(similar, obj{"guid": "plex://" + kind(x) + "/" + x, "tag": "Title " + x})
			}
			reply(obj{"Metadata": []obj{with(item(id), obj{
				"summary": "About " + id + ".", "Summary": []obj{{"text": "Another"}}, "contentRating": "M", "duration": 3_000_000, "imdbRatingCount": 5000, "thumb": "https://image.tmdb.org/t/p/original/" + id + ".jpg",
				"Genre": []obj{{"tag": cmp.Or(f.genres[id], "Drama")}}, "Director": []obj{{"tag": "Maker of " + id}}, "Similar": similar,
				"Rating":                []obj{{"image": "imdb://image.rating", "value": 1.0}, {"image": "themoviedb://image.rating", "value": 7.9}},
				"Guid":                  []obj{{"id": "imdb://tt1"}, {"id": scheme + id[1:]}},
				"originallyAvailableAt": cmp.Or(f.released[id], fmt.Sprintf("2020-01-%02d", 1+len(f.series[id])*(int(id[len(id)-1])-'0'))), "Collection": collections,
			})}})
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func film(id string, extra obj) obj {
	return with(obj{"ratingKey": "10" + id[1:], "guid": "plex://movie/" + id, "title": "Title " + id, "year": 2020, "Media": []obj{{"id": 1}}}, extra)
}

func (f *fakeCatalogue) harness(t *testing.T, r, s *fakeArr, change func(*config.Config)) *harness {
	t.Helper()
	url := f.serve(t)
	h := newHarness(t, r, s, nil, func(c *config.Config) {
		c.ForYou.Enabled, c.Plex = true, config.Plex{URL: url, Token: "token"}
		if change != nil {
			change(c)
		}
	})
	h.plex = plex.New(url, "token")
	h.catalogue = h.plex
	return h
}

func (h *harness) refresh(t *testing.T) {
	t.Helper()
	if err := h.RefreshForYou(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) suggested(t *testing.T) []string {
	t.Helper()
	f, err := h.ForYou(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, row := range f.Rows {
		for _, p := range row.Picks {
			out = append(out, p.ID)
		}
	}
	slices.Sort(out)
	return out
}

func lastSeen(daysAgo int) int64 { return testNow.AddDate(0, 0, -daysAgo).Unix() }

func TestForYouLeavesOutWhatYouKnow(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		held:      []obj{film("f1", obj{"viewCount": 1, "lastViewedAt": lastSeen(3)}), film("f2", nil)},
		watchlist: []string{"f3"},
		history: []obj{
			{"accountID": 1, "type": "movie", "title": "Title f4", "originallyAvailableAt": "2020-01-01", "viewedAt": lastSeen(2)}, // since deleted
			{"accountID": 7, "type": "movie", "title": "Title f5", "originallyAvailableAt": "2020-01-01", "viewedAt": lastSeen(2)}, // someone else's
		},
		similar: map[string][]string{"f1": {"f2", "f3", "f4", "f5", "f6", "f7", "f8", "s20", "f404"}},
		shelf:   []string{"f1", "f6", "f9", "s21"},
	}
	r := &fakeArr{titles: []obj{movie(6, nil)}} // which has no file
	h := f.harness(t, r, nil, nil)
	h.refresh(t)
	// No shows, as there is no Sonarr.
	equal(t, "suggested", h.suggested(t), []string{"f5", "f7", "f8", "f9"})
	equal(t, "added", f.added, nil)
	equal(t, "radarr", r.writes, nil)

	// What was there once isn't suggested after it's gone.
	f.held, f.watchlist = f.held[:1], nil
	h.refresh(t)
	equal(t, "suggested later", h.suggested(t), []string{"f5", "f7", "f8", "f9"})

	got, err := h.ForYou(t.Context(), "")
	if err != nil || got.Rows[0].Picks[0].Reason != "Because you watched Title f1" || !strings.HasPrefix(got.Rows[0].Picks[0].Poster, smallPosters+"/f") {
		t.Errorf("got %+v and %v", got.Rows, err)
	}
}

func TestForYouLearnsFromTheWatchlistAlone(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{watchlist: []string{"s1"}, similar: map[string][]string{"s1": {"s2", "s3", "s4"}}}
	h := f.harness(t, nil, &fakeArr{}, func(c *config.Config) { c.Plex.URL = "" })
	h.refresh(t)
	equal(t, "suggested", h.suggested(t), []string{"s2", "s3", "s4"})
}

func TestForYouReadsAboutATitleOnce(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{watchlist: []string{"f1"}, similar: map[string][]string{"f1": {"f2", "f3", "f4"}}}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	h.refresh(t)
	read := 0
	for _, path := range f.asked {
		if strings.HasPrefix(path, "/library/metadata/") && !strings.HasSuffix(path, "/userState") {
			read++
		}
	}
	if read != 4 {
		t.Errorf("read %d titles, want 4", read)
	}
}

func some(t *testing.T, change func(*config.Config)) (*fakeCatalogue, *harness) {
	f := &fakeCatalogue{watchlist: []string{"f1"}, similar: map[string][]string{"f1": {"f2", "f3", "f4", "f5", "f6"}}}
	h := f.harness(t, &fakeArr{}, nil, change)
	h.refresh(t)
	return f, h
}

func TestAnswersToSuggestions(t *testing.T) {
	t.Parallel()
	f, h := some(t, nil)
	ctx := t.Context()
	for _, err := range []error{
		h.AddSuggested(ctx, "movie", "f2"), h.Dismiss(ctx, "movie", "f3", store.NotInterested), h.Dismiss(ctx, "movie", "f4", store.Seen),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	equal(t, "added", f.added, []string{"f2"})
	equal(t, "left", h.suggested(t), []string{"f5", "f6"})
	marks, err := h.store.Marks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	l := &learner{Supervisor: h.Supervisor, marks: marks}
	if tastes := l.tastes(); len(tastes) != 1 || tastes[0].ID != "f3" || tastes[0].Like >= 0 {
		t.Errorf("only what was turned down counts against others, got %+v", tastes)
	}
	// Only what was suggested can be added.
	if err := h.AddSuggested(ctx, "movie", "f77"); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("got %v", err)
	}
	f.broken = "/actions"
	if err := h.AddSuggested(ctx, "movie", "f5"); err == nil {
		t.Error("no error while Plex is down")
	}
	equal(t, "still there", h.suggested(t), []string{"f5", "f6"})
}

func TestDryRunAddsNothing(t *testing.T) {
	t.Parallel()
	f, h := some(t, func(c *config.Config) { c.DryRun = true })
	if err := h.AddSuggested(t.Context(), "movie", "f2"); !errors.Is(err, ErrDryRun) {
		t.Errorf("got %v", err)
	}
	equal(t, "added", f.added, nil)
	if len(h.suggested(t)) != 5 {
		t.Error("the title is gone, although it wasn't added")
	}
	d, err := h.store.Decisions(t.Context(), 5)
	if err != nil || len(d) != 1 || d[0].Action != "request" || !d[0].DryRun {
		t.Errorf("decisions %v, error %v", d, err)
	}
}

// The page asks Plex nothing to say which can be added.
func TestSaysWhichSuggestionsAreLive(t *testing.T) {
	t.Parallel()
	for entry, want := range map[string]int{"tmdb:2": 4, "title f3": 4, "tvdb:2": 5} {
		f, h := some(t, only(entry))
		asked := len(f.asked)
		got, err := h.ForYou(t.Context(), "")
		if err != nil || len(got.NotLive) != want || len(f.asked) != asked {
			t.Errorf("%s: %v aren't live, asked %v, error %v", entry, got.NotLive, f.asked[asked:], err)
		}
		if id := map[string]string{"tmdb:2": "f2", "title f3": "f3"}[entry]; id != "" && got.NotLive[feed.Key{Kind: kindFilm, ID: id}] {
			t.Errorf("%s: %s isn't live", entry, id)
		}
	}
	_, h := some(t, nil)
	if got, err := h.ForYou(t.Context(), ""); err != nil || len(got.NotLive) > 0 {
		t.Errorf("without watchlist.only: %v, %v", got.NotLive, err)
	}
}

func TestOnlyLiveSuggestionsAreAdded(t *testing.T) {
	t.Parallel()
	f, h := some(t, only("tmdb:2"))
	for id, tmdb := range map[string]int{"f2": 2, "f3": 3} {
		if err := h.store.SavePlexIDs(t.Context(), id, tmdb, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.AddSuggested(t.Context(), "movie", "f3"); !errors.Is(err, ErrNotLive) {
		t.Errorf("got %v", err)
	}
	if err := h.AddSuggested(t.Context(), "movie", "f2"); err != nil {
		t.Error(err)
	}
	equal(t, "added", f.added, []string{"f2"})
}

func TestKeepsTheLastGoodFeed(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/library/sections/watchlist", "/library/sections", "/status", "/library/metadata"} {
		t.Run(path, func(t *testing.T) {
			f, h := some(t, nil)
			f.broken = path
			h.clock = h.clock.Add(readAgain + time.Hour) // so that nothing is cached
			if h.RefreshForYou(t.Context()) == nil {
				t.Fatal("no error")
			}
			if len(h.suggested(t)) != 5 {
				t.Error("lost the last feed")
			}
			if got, _ := h.ForYou(t.Context(), ""); got.Err == nil || !got.At.Equal(testNow) {
				t.Errorf("the page can't say what went wrong: %v, %v", got.Err, got.At)
			}
			f.broken = ""
			h.refresh(t)
			if got, _ := h.ForYou(t.Context(), ""); got.Err != nil {
				t.Errorf("still says %v", got.Err)
			}
		})
	}
}

func TestForYouDoesWithoutShelves(t *testing.T) {
	t.Parallel()
	f, h := some(t, nil)
	f.broken = "/hubs"
	h.refresh(t)
	if len(h.suggested(t)) != 5 {
		t.Error("no suggestions without Plex's shelves")
	}
}

func TestRadarrDownKeepsTheLastFeed(t *testing.T) {
	t.Parallel()
	_, h := some(t, nil)
	h.radarr.broken = map[string]bool{"GET movie": true}
	if h.RefreshForYou(t.Context()) == nil || len(h.suggested(t)) != 5 {
		t.Error("made a feed that may have what Radarr has")
	}
}

func TestForYouOff(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{}
	h := f.harness(t, &fakeArr{}, nil, func(c *config.Config) { c.ForYou.Enabled = false })
	h.KeepForYou(t.Context()) // returns at once
	equal(t, "requests", f.asked, nil)
}

func TestLike(t *testing.T) {
	t.Parallel()
	recent, old := testNow.AddDate(0, 0, -10), testNow.AddDate(0, 0, -90)
	episodes := func(n int) map[spot]bool {
		out := map[spot]bool{}
		for i := range n {
			out[spot{1, i}] = true
		}
		return out
	}
	for name, tc := range map[string]struct {
		kind string
		viewing
		want float64
	}{
		"rated highly":                     {kindFilm, viewing{rating: 9}, 1.5},
		"rated badly":                      {kindShow, viewing{rating: 2, all: true}, -1},
		"a film":                           {kindFilm, viewing{played: true, at: old}, 1},
		"a film, twice":                    {kindFilm, viewing{played: true, at: old, views: 2}, 1.3},
		"a film, ticked as watched":        {kindFilm, viewing{at: recent}, 1},
		"a film, before the history":       {kindFilm, viewing{at: testNow.AddDate(-3, 0, 0)}, 1},
		"a show, just started":             {kindShow, viewing{played: true, at: recent, episodes: episodes(3)}, 0.521},
		"a show, dropped":                  {kindShow, viewing{played: true, at: old, episodes: episodes(3)}, 0},
		"a short show, all of it":          {kindShow, viewing{played: true, at: old, episodes: episodes(3), all: true}, 1.042},
		"a show, for a season":             {kindShow, viewing{played: true, at: old, episodes: episodes(12)}, 1.542},
		"a show, for years":                {kindShow, viewing{played: true, at: old, episodes: episodes(500)}, 2.2},
		"a show, all ticked":               {kindShow, viewing{at: recent, viewed: 100, all: true}, 2.2},
		"a show, played and mostly ticked": {kindShow, viewing{played: true, at: recent, viewed: 100, episodes: episodes(6)}, 2.2},
	} {
		if got := tc.like(tc.kind, testNow, config.Default().ForYou); math.Abs(got-tc.want) > 0.001 {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestALongWatchlistDoesNotHideWhatWasWatched(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, nil, nil, nil)
	l := &learner{Supervisor: h.Supervisor, seen: map[feed.Key]*viewing{}, wanted: map[feed.Key]int{}}
	for i := range 100 {
		key := feed.Key{Kind: kindFilm, ID: strconv.Itoa(i)}
		l.seen[key] = &viewing{}
		l.wanted[key] = i
	}
	watched := feed.Key{Kind: kindFilm, ID: "watched"}
	l.seen[watched] = &viewing{watched: true, played: true, at: testNow.AddDate(-1, -11, 0)}
	tastes := l.tastes()
	if len(tastes) != maxListed+1 || tastes[0].Key != watched || tastes[0].Weight(testNow) < tastes[1].Weight(testNow) || tastes[maxListed].ID != "29" {
		t.Errorf("got %d, starting with %+v", len(tastes), tastes[0])
	}
}

func headings(t *testing.T, h *harness) map[string][]string {
	t.Helper()
	f, err := h.ForYou(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, row := range f.Rows {
		for _, p := range row.Picks {
			out[row.Heading] = append(out[row.Heading], p.ID)
		}
	}
	return out
}

func TestFiltersByGenre(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		held:    []obj{film("f1", obj{"viewCount": 1, "lastViewedAt": lastSeen(3)})},
		similar: map[string][]string{"f1": {}},
		genres:  map[string]string{},
	}
	for i := range 60 {
		id := "f" + strconv.Itoa(100+i)
		f.similar["f1"] = append(f.similar["f1"], id)
		if i >= 50 { // so that the page for all genres has room for none
			f.genres[id] = "Comedy"
		}
	}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	asked := len(f.asked)
	all, err := h.ForYou(t.Context(), "nonsense")
	if err != nil || all.Genre != "" {
		t.Fatalf("filters by %q, error %v", all.Genre, err)
	}
	equal(t, "genres", all.Genres, feed.GenreNames)
	comedies := func() []string {
		t.Helper()
		got, err := h.ForYou(t.Context(), "comedy")
		if err != nil || got.Genre != "Comedy" {
			t.Fatalf("filters by %q, error %v", got.Genre, err)
		}
		var ids []string
		for _, row := range got.Rows {
			for _, p := range row.Picks {
				ids = append(ids, p.ID)
			}
		}
		slices.Sort(ids)
		return ids
	}
	want := slices.Sorted(maps.Keys(f.genres))
	equal(t, "comedies", comedies(), want)
	if len(f.asked) != asked {
		t.Errorf("asked Plex for %v", f.asked[asked:])
	}
	// Each can be answered, also when only the filter shows it.
	for i, id := range want {
		if err := h.Dismiss(t.Context(), kindFilm, id, store.Seen); err != nil {
			t.Fatal(err)
		}
		equal(t, "after an answer", comedies(), want[i+1:])
	}
	if all, _ = h.ForYou(t.Context(), ""); !slices.Equal(all.Genres, feed.GenreNames) {
		t.Errorf("offers %v once all of one are answered", all.Genres)
	}
}

// Nothing that was watched leads to any anime.
func TestLooksForTitlesOfAGenre(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		held:    []obj{film("f1", obj{"viewCount": 1, "lastViewedAt": lastSeen(3)}), film("f52", obj{"viewCount": 1, "lastViewedAt": lastSeen(3)})},
		similar: map[string][]string{"f1": {"f2", "f3", "f4"}},
		genres:  map[string]string{},
		pages:   map[string][]string{"anime": {"f50", "f51", "f52", "f53", "s54"}},
	}
	for _, id := range f.pages["anime"] {
		f.genres[id] = "Anime"
	}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	equal(t, "for every genre", h.suggested(t), []string{"f2", "f3", "f4"})
	got, err := h.ForYou(t.Context(), "anime")
	if err != nil || got.Genre != "Anime" || len(got.Rows) != 1 {
		t.Fatalf("got %+v, error %v", got, err)
	}
	var ids []string
	for _, p := range got.Rows[0].Picks {
		ids = append(ids, p.ID)
	}
	slices.Sort(ids)
	// One was watched, and there is no Sonarr for the show.
	equal(t, "anime", ids, []string{"f50", "f51", "f53"})

	f.broken = "/library/categories/"
	h.refresh(t)
	equal(t, "without the pages", h.suggested(t), []string{"f2", "f3", "f4"})
}

func TestMakesAFeedOfAnOlderVersionAgain(t *testing.T) {
	t.Parallel()
	_, h := some(t, nil)
	if err := h.store.SaveFeed(t.Context(), []byte(`{"Rows": []}`), h.now()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go h.KeepForYou(ctx)
	for range 200 {
		if saved, _, _ := h.savedFeed(t.Context()); saved.Version == feedVersion {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Error("waits a day")
}

func TestReadyToWatch(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		held:      []obj{film("f1", obj{"viewCount": 1, "lastViewedAt": lastSeen(3)}), film("f2", nil), film("f3", nil), film("f4", nil), film("f5", nil)},
		watchlist: []string{"f5", "f9"},
	}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	const ready = "Ready to watch"
	equal(t, ready, headings(t, h)[ready], []string{"f5", "f2", "f3", "f4"})
	if err := h.Dismiss(t.Context(), kindFilm, "f2", store.NotInterested); err != nil {
		t.Fatal(err)
	}
	equal(t, "without the one that was turned down", headings(t, h)[ready], []string{"f5", "f3", "f4"})
	h.refresh(t)
	equal(t, "and later", headings(t, h)[ready], []string{"f5", "f3", "f4"})
}

func TestSuggestsTheFirstOfASeriesThatWasNotSeen(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		// Only the second leads to the first.
		similar: map[string][]string{"f1": {"f13"}, "f13": {"f11", "f12"}},
		series:  map[string]string{"f11": "one", "f12": "one", "f13": "one"},
		history: []obj{{"accountID": 1, "type": "movie", "title": "Title f1", "originallyAvailableAt": "2020-01-01", "viewedAt": lastSeen(2)}},
		shelf:   []string{"f21", "f22", "f23"},
	}
	r := &fakeArr{}
	h := f.harness(t, r, nil, nil)
	h.refresh(t)
	equal(t, "suggested", h.suggested(t), []string{"f11", "f21", "f22", "f23"})
	// The user has the first and hasn't seen it.
	r.titles = []obj{movie(11, nil)}
	h.refresh(t)
	equal(t, "suggested", h.suggested(t), []string{"f21", "f22", "f23"})
}

func TestRemembersWhenATitleWasFirstSuggested(t *testing.T) {
	t.Parallel()
	_, h := some(t, nil)
	first := h.clock
	h.clock = first.AddDate(0, 0, 20)
	h.refresh(t)
	saved, _, err := h.savedFeed(t.Context())
	if err != nil || len(saved.Shown) != 5 || !saved.Shown["movie f2"].Equal(first) {
		t.Errorf("got %v, error %v", saved.Shown, err)
	}
	h.clock = first.Add(forgotten)
	h.refresh(t)
	if saved, _, _ = h.savedFeed(t.Context()); !saved.Shown["movie f2"].Equal(h.clock) {
		t.Errorf("never forgets: %v", saved.Shown)
	}
}

func TestUsesTheRatingsThatWerePicked(t *testing.T) {
	t.Parallel()
	f := newFakeScans()
	f.settings["/library/sections/1"][ratingsSource] = "rottentomatoes"
	f.settings["/library/sections/3"][ratingsSource] = "themoviedb"
	ratings := func(c *config.Config) { c.Plex.Ratings, c.Watchlist.Mode = config.TMDB, config.Download }
	h := f.harness(t, ratings)
	h.pass(t)
	h.pass(t)
	equal(t, "changes", f.changes, []string{"/library/sections/1"})
	if got := f.settings["/library/sections/1"][ratingsSource]; got != "themoviedb" {
		t.Errorf("uses %v", got)
	}

	f.settings["/library/sections/1"][ratingsSource] = "imdb"
	f.changes = nil
	f.harness(t, func(c *config.Config) { ratings(c); c.DryRun = true }).pass(t)
	f.harness(t, func(c *config.Config) { c.Watchlist.Mode = config.Download }).pass(t)
	equal(t, "changes in a dry run, or when it isn't set", f.changes, nil)
}

func TestNewTitleTidiesWhatPlexSends(t *testing.T) {
	t.Parallel()
	var a plex.About
	body := `{"title": "Some Show (2023)", "year": 2023, "Genre": [{"tag": "Fantasy"}, {"tag": "Sci-Fi & Fantasy"}, {"tag": "Science Fiction"}]}`
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatal(err)
	}
	got := newTitle(feed.Key{}, a)
	if got.Name != "Some Show" || !slices.Equal(got.Genres, []string{"Fantasy", "Sci-Fi"}) {
		t.Errorf("got %q with %q", got.Name, got.Genres)
	}
}

func TestReadsTrendingShelvesFirstAndPastBrokenOnes(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var c obj
		switch path := r.URL.Path; path {
		case "/hubs/sections/home":
			hubs := []obj{{"key": "/hubs/festive"}}
			for i := range maxShelves {
				hubs = append(hubs, obj{"key": fmt.Sprintf("/hubs/trend-%d", i)})
			}
			c = obj{"Hub": append(hubs, obj{"key": "/hubs/theme"})}
		case "/hubs/trend-0":
			http.Redirect(w, r, "http://elsewhere.example/", http.StatusFound)
			return
		default:
			c = obj{"Metadata": []obj{{"ratingKey": strings.TrimPrefix(path, "/hubs/"), "type": "movie"}}}
		}
		_ = json.NewEncoder(w).Encode(obj{"MediaContainer": c})
	}))
	defer srv.Close()
	h := newHarness(t, &fakeArr{}, nil, nil, nil)
	h.plex = plex.New(srv.URL, "token")
	got := h.popular(t.Context(), h.discover(t.Context()), nil)
	// The festive one takes the place of the one that failed.
	if len(got) != maxShelves || got[0].ID != "trend-1" || got[len(got)-1].ID != "festive" {
		t.Errorf("got %v", got)
	}
}

func TestReadyToWatchNeedsAFile(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{held: []obj{
		film("f1", nil), film("f2", nil), film("f3", nil), film("f4", obj{"Media": nil}), film("f5", obj{"deletedAt": 1}),
	}}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	equal(t, "ready", headings(t, h)["Ready to watch"], []string{"f1", "f2", "f3"})
}

// Otherwise the similar titles of those that count the most are the only ones there are.
func TestEveryTasteHasCandidates(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{similar: map[string][]string{}}
	seen := func(id string, daysAgo int) {
		f.history = append(f.history, obj{"accountID": 1, "type": "movie", "title": "Title " + id, "originallyAvailableAt": "2020-01-01", "viewedAt": lastSeen(daysAgo)})
	}
	for i := range maxLikely/10 + 1 {
		id := "f" + strconv.Itoa(i+1)
		seen(id, 1)
		for j := range 10 {
			f.similar[id] = append(f.similar[id], "f"+strconv.Itoa(1000+10*i+j))
		}
	}
	seen("f900", 600)
	f.similar["f900"] = []string{"f9001"}
	h := f.harness(t, &fakeArr{}, nil, nil)
	l := &learner{Supervisor: h.Supervisor, seen: map[feed.Key]*viewing{}, wanted: map[feed.Key]int{}, held: map[feed.Key]bool{}, owned: map[owned]bool{}}
	if err := l.learn(t.Context()); err != nil {
		t.Fatal(err)
	}
	in, err := l.input(t.Context())
	if _, ok := in.Titles[feed.Key{Kind: kindFilm, ID: "f9001"}]; err != nil || !ok || len(in.Titles) != maxLikely {
		t.Errorf("%d candidates, and none from the last taste: %v", len(in.Titles), err)
	}
}

func TestAShowIsNotKnownForItsDirectors(t *testing.T) {
	t.Parallel()
	var a plex.About
	if err := json.Unmarshal([]byte(`{"title": "x", "Director": [{"tag": "Someone"}], "Role": [{"tag": "Star"}]}`), &a); err != nil {
		t.Fatal(err)
	}
	star, director := feed.Person{Name: "Star"}, feed.Person{Name: "Someone", Maker: true}
	if got := newTitle(feed.Key{Kind: kindShow}, a).People; !slices.Equal(got, []feed.Person{star}) {
		t.Errorf("a show: %v", got)
	}
	if got := newTitle(feed.Key{Kind: kindFilm}, a).People; !slices.Equal(got, []feed.Person{director, star}) {
		t.Errorf("a film: %v", got)
	}
}

func TestReadsAgainAfterAFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, nil, nil, nil)
	waits := 0
	h.sleep = func(context.Context, time.Duration) error { waits++; return nil }
	for name, tc := range map[string]struct {
		err   error
		fails int // before it answers
		waits int
		ok    bool
	}{
		"once":          {errors.New("timeout"), 1, 1, true},
		"twice":         {&plex.StatusError{Code: http.StatusBadGateway}, 2, 2, true},
		"always":        {errors.New("timeout"), 9, 2, false},
		"too many":      {&plex.StatusError{Code: http.StatusTooManyRequests}, 1, 1, true},
		"refused":       {&plex.StatusError{Code: http.StatusUnauthorized}, 9, 0, false},
		"no such title": {plex.ErrUnknown, 9, 0, false},
		"works at once": {nil, 0, 0, true},
	} {
		waits = 0
		_, err := retried(t.Context(), h.Supervisor, func() (int, error) {
			if tc.fails--; tc.fails >= 0 {
				return 0, tc.err
			}
			return 1, nil
		})
		if (err == nil) != tc.ok || waits != tc.waits {
			t.Errorf("%s: error %v after %d waits", name, err, waits)
		}
	}
}

func TestTitlesByTheSamePeople(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		held:    []obj{film("f1", obj{"viewCount": 1, "lastViewedAt": lastSeen(3)}), film("f2", nil)},
		similar: map[string][]string{"f1": {"f11", "f12"}},
		credits: map[string][]string{"f1": {"f12", "f1", "f2", "f13", "f14"}},
		shelf:   []string{"f15"},
	}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	equal(t, "suggested", h.suggested(t), []string{"f11", "f12", "f13", "f14", "f15"})
	related := func() int {
		return len(slices.DeleteFunc(slices.Clone(f.asked), func(path string) bool {
			return !strings.Contains(path, "/related") && !strings.Contains(path, "/hubs/credits")
		}))
	}
	if n := related(); n != 2 {
		t.Errorf("took %d requests", n)
	}
	h.refresh(t)
	if n := related(); n != 2 {
		t.Errorf("asks again the next day: %d", n)
	}

	// The feed can do without.
	f.broken = "/hubs/credits"
	other := f.harness(t, &fakeArr{}, nil, nil)
	other.refresh(t)
	equal(t, "suggested", other.suggested(t), []string{"f11", "f12", "f15"})
}

func TestTitlesByTheSamePeopleComeOnTop(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, &fakeArr{}, nil, nil)
	l := &learner{Supervisor: h.Supervisor}
	taste := feed.Taste{How: feed.Watched, Like: 1, At: testNow}
	for i := range maxLikely + maxFromCredits + 50 {
		similar, credit := feed.Key{Kind: kindFilm, ID: "s" + strconv.Itoa(i)}, feed.Key{Kind: kindFilm, ID: "c" + strconv.Itoa(i)}
		taste.Leads = append(taste.Leads, feed.Lead{Key: similar, Strength: 1}, feed.Lead{Key: credit, Strength: creditStrength, Credits: true})
	}
	got := l.likely(feed.Input{Now: testNow, Tastes: []feed.Taste{taste}}, nil)
	if len(got) != maxLikely+maxFromCredits || got[maxLikely-1].ID[0] != 's' || got[maxLikely].ID[0] != 'c' {
		t.Errorf("got %d", len(got))
	}
}

// Films and shows take turns, and what is only on the watchlist isn't asked about.
func TestAsksForTheStrongestTastes(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{}
	h := f.harness(t, &fakeArr{}, &fakeArr{}, nil)
	l := &learner{Supervisor: h.Supervisor}
	tastes := []feed.Taste{{Title: feed.Title{Key: feed.Key{Kind: kindFilm, ID: "f1"}}, How: feed.Listed, Like: 1}}
	for i := range 40 {
		tastes = append(tastes, feed.Taste{Title: feed.Title{Key: feed.Key{Kind: kindShow, ID: "s" + strconv.Itoa(i)}}, How: feed.Watched, Like: 1})
	}
	tastes = append(tastes, feed.Taste{Title: feed.Title{Key: feed.Key{Kind: kindFilm, ID: "f2"}}, How: feed.Watched, Like: 1})
	l.fromCredits(t.Context(), tastes)
	if len(f.asked) != maxAsked || f.asked[0] != "/library/metadata/f2/related" || slices.Contains(f.asked, "/library/metadata/f1/related") {
		t.Errorf("asked %d: %v", len(f.asked), f.asked)
	}
}

func TestWhenAShowIsLikedOrDroppedCanBeSet(t *testing.T) {
	t.Parallel()
	left := func(days, episodes int) viewing {
		v := viewing{played: true, at: testNow.AddDate(0, 0, -days), episodes: map[spot]bool{}}
		for i := range episodes {
			v.episodes[spot{1, i}] = true
		}
		return v
	}
	for name, tc := range map[string]struct {
		viewing
		taste config.ForYou
		want  float64
	}{
		"liked sooner":                 {left(1, 3), config.ForYou{LikedAfter: 3, DroppedAfterDays: 60}, 1.042},
		"liked later":                  {left(1, 3), config.ForYou{LikedAfter: 12, DroppedAfterDays: 60}, 0.261},
		"dropped sooner":               {left(20, 3), config.ForYou{LikedAfter: 6, DroppedAfterDays: 14}, 0},
		"never dropped":                {left(400, 3), config.ForYou{LikedAfter: 6}, 0.521},
		"liked by then, so it stays":   {left(400, 3), config.ForYou{LikedAfter: 3, DroppedAfterDays: 60}, 1.042},
		"liked after one, and left it": {left(400, 1), config.ForYou{LikedAfter: 1, DroppedAfterDays: 60}, 1},
	} {
		if got := tc.like(kindShow, testNow, tc.taste); math.Abs(got-tc.want) > 0.001 {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestAFavouriteGenreCanBeAny(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		held:   []obj{film("f1", obj{"viewCount": 1, "lastViewedAt": lastSeen(3)}), film("f2", obj{"viewCount": 1, "lastViewedAt": lastSeen(4)})},
		genres: map[string]string{"f1": "Documentary", "f2": "Documentary"},
		pages:  map[string][]string{"documentary": {"f50", "f51", "f52"}},
	}
	for _, id := range f.pages["documentary"] {
		f.genres[id] = "Documentary"
	}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	got, err := h.ForYou(t.Context(), "")
	if err != nil || len(got.Rows) != 1 || got.Rows[0].Heading != "Documentary for you" || len(got.Rows[0].Picks) != 3 {
		t.Errorf("got %+v, error %v", got.Rows, err)
	}
	if slices.Contains(got.Genres, "Documentary") {
		t.Error("the filter isn't the same for everybody")
	}
}

func TestReadsAgainWhatHasNoAge(t *testing.T) {
	t.Parallel()
	f, h := some(t, nil)
	ctx := t.Context()
	times := func(id string) int {
		n := 0
		for _, path := range f.asked {
			if path == "/library/metadata/"+id {
				n++
			}
		}
		return n
	}
	if err := h.store.Cache(ctx, aboutKey("f2"), []byte(`{"title": "Title f2"}`), h.now()); err != nil {
		t.Fatal(err)
	}
	old, others := times("f2"), times("f3")
	for range 2 {
		a, err := h.about(ctx, "f2")
		if err != nil || a.Age() != 15 {
			t.Errorf("for %d, error %v", a.Age(), err)
		}
		if _, err := h.about(ctx, "f3"); err != nil {
			t.Error(err)
		}
	}
	if times("f2") != old+1 || times("f3") != others {
		t.Errorf("read the old one %d times and the other %d times", times("f2")-old, times("f3")-others)
	}
}

func TestHowFarAndHowLongCount(t *testing.T) {
	t.Parallel()
	recent, old := testNow.AddDate(0, 0, -10), testNow.AddDate(0, 0, -90)
	show := func(at time.Time, n, out int, each time.Duration) viewing {
		return viewing{watched: true, at: at, viewed: n, out: out, each: each}
	}
	film := func(at time.Time, part float64) viewing { return viewing{at: at, part: part} }
	like := func(kind string, v viewing) float64 { return v.like(kind, testNow, config.Default().ForYou) }
	// Each says more than the one before.
	for name, tc := range map[string]struct {
		kind  string
		views []viewing
	}{
		"further into a show that was left": {kindShow, []viewing{show(old, 3, 60, time.Hour), show(old, 8, 60, time.Hour), show(old, 30, 60, time.Hour), show(old, 50, 60, time.Hour), show(old, 60, 60, time.Hour)}},
		"longer episodes":                   {kindShow, []viewing{show(old, 12, 12, 24*time.Minute), show(old, 12, 12, time.Hour)}},
		"more of them":                      {kindShow, []viewing{show(old, 8, 8, time.Hour), show(old, 24, 24, time.Hour)}},
		"still watching it":                 {kindShow, []viewing{show(old, 20, 60, time.Hour), show(recent, 20, 60, time.Hour)}},
		"further into a film":               {kindFilm, []viewing{film(old, 0.1), film(old, 0.5), film(recent, 0.5), film(recent, 0.9), {watched: true, at: old}, {watched: true, at: old, views: 2}}},
	} {
		for i := range tc.views[1:] {
			if a, b := like(tc.kind, tc.views[i]), like(tc.kind, tc.views[i+1]); a >= b {
				t.Errorf("%s: %v is %v, and %v after that", name, i, a, b)
			}
		}
	}
	for name, v := range map[string]viewing{"played": {played: true}, "ticked": {}} {
		v.watched, v.at, v.out, v.each, v.episodes = true, old, 10, time.Hour, map[spot]bool{}
		for i := range 10 {
			v.episodes[spot{1, i}] = true
		}
		if got := like(kindShow, v); math.Abs(got-1.58) > 0.01 {
			t.Errorf("%s: %v", name, got)
		}
	}
	// Half of a short show is as good as the first six of a long one.
	if got := like(kindShow, show(old, 3, 6, time.Hour)); got < 0.7 {
		t.Errorf("half of a short show is %v", got)
	}
	if got := like(kindShow, show(old, 2, 6, time.Hour)); got != 0 {
		t.Errorf("one that was left early is %v", got)
	}
	// All that the library has isn't all there is, and what came out since a show was finished is only a little.
	if all, some := like(kindShow, show(old, 10, 10, time.Hour)), (viewing{watched: true, at: old, viewed: 10, all: true, out: 40, each: time.Hour}); like(kindShow, some) >= all {
		t.Error("all of one season counts as the whole show")
	}
}

func TestLearnsHowMuchThereIsOfAShow(t *testing.T) {
	t.Parallel()
	f, h := some(t, nil)
	f.episodes = map[string][]obj{"s1": someEpisodes("s1", 20)}
	l := &learner{Supervisor: h.Supervisor, seen: map[feed.Key]*viewing{
		{Kind: kindShow, ID: "s1"}: {name: "Left", watched: true, viewed: 8, at: testNow.AddDate(0, 0, -90)},
		{Kind: kindShow, ID: "s2"}: {name: "Not seen"},
		{Kind: kindFilm, ID: "f1"}: {name: "Halfway", part: 0.5, at: testNow.AddDate(0, 0, -1)},
	}, wanted: map[feed.Key]int{}}
	if err := l.measure(t.Context()); err != nil {
		t.Fatal(err)
	}
	if v := l.seen[feed.Key{Kind: kindShow, ID: "s1"}]; v.out != 20 || v.each != 50*time.Minute {
		t.Errorf("%d episodes of %v", v.out, v.each)
	}
	if v := l.seen[feed.Key{Kind: kindShow, ID: "s2"}]; v.out != 0 {
		t.Error("asked about a show that wasn't watched")
	}
	got := map[string]float64{}
	for _, taste := range l.tastes() {
		got[taste.Name] = taste.Like
	}
	if len(got) != 2 || got["Left"] <= got["Halfway"] || got["Halfway"] <= 0 {
		t.Errorf("got %v", got)
	}
}
