package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// pickTag is the ID of the tag that suggestions get. 7 is that of the user's titles.
const pickTag = 8

// home is a Plex server that keeps its collections the way a real one does.
type home struct {
	held     map[string][]obj // by library
	leaves   map[string][]obj // episodes, by show
	made     []*made
	sessions []obj
	history  []obj
	calls    []string
	order    map[string][]string // the rows of each library, by what they show
	broken   string              // the path that fails
	next     int
}

type made struct {
	key, library, title string
	items               []string
}

func (p *home) serve(t *testing.T) string {
	t.Helper()
	keys := func(r *http.Request) []string {
		uri := r.URL.Query().Get("uri")
		list, ok := strings.CutPrefix(uri, "server://box/com.plexapp.plugins.library/library/metadata/")
		if !ok {
			t.Errorf("asked for %s", uri)
		}
		return strings.Split(list, ",")
	}
	find := func(r *http.Request) *made {
		i := slices.IndexFunc(p.made, func(m *made) bool { return m.key == r.PathValue("id") })
		if i < 0 {
			t.Errorf("no such collection: %s", r.URL)
			return &made{}
		}
		return p.made[i]
	}
	mux := http.NewServeMux()
	answer := func(pattern string, body func(*http.Request) obj) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				p.calls = append(p.calls, r.Method+" "+r.URL.Path)
			}
			_ = json.NewEncoder(w).Encode(obj{"MediaContainer": body(r)})
		})
	}
	answer("GET /library/sections", func(*http.Request) obj {
		return obj{"Directory": []obj{with(plexLibrary("Films", "movie", "/films"), obj{"key": "1"}), with(plexLibrary("Shows", "show", "/shows"), obj{"key": "2"})}}
	})
	answer("GET /library/sections/{id}/all", func(r *http.Request) obj { return obj{"Metadata": p.held[r.PathValue("id")]} })
	answer("GET /library/sections/{id}/collections", func(r *http.Request) obj {
		out := []obj{}
		for _, m := range p.made {
			if m.library == r.PathValue("id") {
				out = append(out, obj{"ratingKey": m.key, "title": m.title})
			}
		}
		return obj{"Metadata": out}
	})
	answer("GET /identity", func(*http.Request) obj { return obj{"machineIdentifier": "box"} })
	answer("GET /status/sessions", func(*http.Request) obj { return obj{"Metadata": p.sessions} })
	answer("GET /status/sessions/history/all", func(*http.Request) obj { return obj{"totalSize": len(p.history), "Metadata": p.history} })
	answer("GET /library/metadata/{id}/allLeaves", func(r *http.Request) obj { return obj{"Metadata": p.leaves[r.PathValue("id")]} })
	mux.HandleFunc("GET /library/metadata/{id}", func(w http.ResponseWriter, r *http.Request) {
		for _, held := range p.held {
			for _, o := range held {
				if o["ratingKey"] == r.PathValue("id") {
					_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Metadata": []obj{o}}})
					return
				}
			}
		}
		http.NotFound(w, r)
	})
	answer("GET /library/collections/{id}/children", func(r *http.Request) obj {
		out := []obj{}
		for _, key := range find(r).items {
			out = append(out, obj{"ratingKey": key})
		}
		return obj{"Metadata": out}
	})
	answer("POST /library/collections", func(r *http.Request) obj {
		p.next++
		q := r.URL.Query()
		if want := map[string]string{"1": "1", "2": "2"}[q.Get("sectionId")]; q.Get("type") != want || q.Get("smart") != "0" {
			t.Errorf("made a collection with %s", r.URL.RawQuery)
		}
		m := &made{key: fmt.Sprint(900 + p.next), library: q.Get("sectionId"), title: q.Get("title"), items: keys(r)}
		p.made = append(p.made, m)
		return obj{"Metadata": []obj{{"ratingKey": m.key, "title": m.title}}}
	})
	answer("PUT /library/collections/{id}/items", func(r *http.Request) obj {
		m := find(r)
		m.items = append(m.items, keys(r)...)
		return obj{}
	})
	answer("DELETE /library/collections/{id}/items/{item}", func(r *http.Request) obj {
		m := find(r)
		m.items = slices.DeleteFunc(m.items, func(key string) bool { return key == r.PathValue("item") })
		return obj{}
	})
	answer("DELETE /library/collections/{id}", func(r *http.Request) obj {
		gone := find(r)
		p.made = slices.DeleteFunc(p.made, func(m *made) bool { return m == gone })
		return obj{}
	})
	answer("POST /hubs/sections/{id}/manage", func(r *http.Request) obj {
		q := r.URL.Query()
		if q.Get("promotedToOwnHome") != "1" || q.Get("promotedToRecommended") != "1" || q.Get("promotedToSharedHome") != "0" {
			t.Errorf("promoted with %s", r.URL.RawQuery)
		}
		return obj{}
	})
	answer("PUT /hubs/sections/{id}/manage/{hub}/move", func(r *http.Request) obj {
		name := func(hub string) string {
			for _, m := range p.made {
				if hub == "custom.collection."+m.library+"."+m.key {
					return m.title
				}
			}
			t.Errorf("no such row: %q", hub)
			return ""
		}
		if p.order == nil {
			p.order = map[string][]string{}
		}
		at, library := 0, r.PathValue("id")
		if after := r.URL.Query().Get("after"); after != "" {
			at = slices.Index(p.order[library], name(after)) + 1
		}
		p.order[library] = slices.Insert(p.order[library], at, name(r.PathValue("hub")))
		return obj{}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != "token" {
			t.Errorf("%s: no token", r.URL.Path)
		}
		if p.broken != "" && strings.HasSuffix(r.URL.Path, p.broken) {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// picking is supervisarr with a feed, and an app, a torrent client and a Plex server for it.
type picking struct {
	*harness
	app    *fakeArr // of the kind that is tested
	client *fakeTorrents
	home   *home
	kind   string
}

const oldTitle = 50 // a title of somebody else's, which was there before

func newPicking(t *testing.T, kind string, ids []int, change func(*config.Config)) *picking {
	t.Helper()
	p := &picking{kind: kind, client: &fakeTorrents{more: map[string][]obj{}}, home: &home{held: map[string][]obj{}, leaves: map[string][]obj{}}}
	root, section := "/films", "1"
	if kind == kindShow {
		root, section = "/shows", "2"
	}
	other := obj{"id": oldTitle, "tmdbId": oldTitle, "tvdbId": oldTitle, "title": "Other", "tags": []int{}, "path": root + "/Other", "hasFile": true, "statistics": obj{"episodeFileCount": 9}}
	p.app = &fakeArr{
		adds: true, roots: []string{root}, mounted: true, titles: []obj{other}, names: map[string]obj{},
		tags: []obj{{"id": pickTag, "label": "supervisarr-picks"}}, folders: map[string][]obj{root: {{"path": root + "/Other"}}},
		single: map[string][]obj{},
	}
	p.app.onAdd = func(o obj) {
		o["isAvailable"], o["path"] = true, fmt.Sprintf("%s/T%v%v", root, o["tmdbId"], o["tvdbId"])
	}
	var r, s *fakeArr
	if kind == kindFilm {
		r = p.app
	} else {
		s = p.app
	}
	p.harness = newHarness(t, r, s, nil, func(c *config.Config) {
		c.ForYou, c.ForYouRows = true, config.Default().ForYouRows
		c.ForYouRows.Enabled = true
		c.Plex = config.Plex{URL: p.home.serve(t), Token: "token"}
		c.TorrentClient.URL = p.client.serve(t)
		c.Stream.Ahead = 3
		if change != nil {
			change(c)
		}
	})
	p.home.held[section] = []obj{plexTitle("500", oldTitle)}
	p.suggest(t, ids...)
	return p
}

func plexTitle(key string, id int) obj {
	return obj{"ratingKey": key, "title": fmt.Sprintf("T%d", id), "Media": []obj{{"id": 1}}, "guid": "plex://movie/x" + key, "Guid": []obj{{"id": fmt.Sprintf("tmdb://%d", id)}, {"id": fmt.Sprintf("tvdb://%d", id)}}}
}

func (p *picking) plexID(id int) string { return p.kind[:1] + fmt.Sprint(id) }

// suggest has the feed suggest titles, the best first.
func (p *picking) suggest(t *testing.T, ids ...int) {
	t.Helper()
	row := feed.Row{Heading: feed.FilmsForYou}
	if p.kind == kindShow {
		row.Heading = feed.ShowsForYou
	}
	for _, id := range ids {
		row.Picks = append(row.Picks, feed.Pick{Title: feed.Title{Key: feed.Key{Kind: p.kind, ID: p.plexID(id)}, Name: fmt.Sprintf("T%d", id)}, Reason: "like others"})
	}
	other := feed.Row{Heading: "Hidden gems", Picks: []feed.Pick{{Title: feed.Title{Key: feed.Key{Kind: p.kind, ID: p.plexID(99)}, Name: "T99"}}}}
	body, err := json.Marshal(savedFeed{Rows: []feed.Row{other, row}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.store.SaveFeed(t.Context(), body, p.clock); err != nil {
		t.Fatal(err)
	}
}

// has returns what the app has by TMDB's or TVDB's ID, or nil.
func (p *picking) has(id int) obj {
	for _, o := range p.app.titles {
		if fmt.Sprint(o["tmdbId"]) == fmt.Sprint(id) || fmt.Sprint(o["tvdbId"]) == fmt.Sprint(id) {
			return o
		}
	}
	return nil
}

func (p *picking) saved(t *testing.T, id int) store.Pick {
	t.Helper()
	picks, err := p.store.Picks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range picks {
		if x.Known == id {
			return x
		}
	}
	return store.Pick{}
}

func (p *picking) onList(t *testing.T) []string {
	t.Helper()
	items, err := p.plex.Watchlist(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, i := range items {
		out = append(out, i.RatingKey)
	}
	return out
}

func (p *picking) marksOf(t *testing.T) map[string]store.Mark {
	t.Helper()
	marks, err := p.marked(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]store.Mark{}
	for key, m := range marks {
		out[key.ID] = m
	}
	return out
}

// arrives has the download of a film come in, as Radarr, the client and Plex would say.
func (p *picking) arrives(id int) {
	o := p.has(id)
	at := p.clock.Format(time.RFC3339)
	o["hasFile"], o["movieFile"] = true, obj{"id": 300, "dateAdded": at}
	p.app.files = []obj{{"id": 300, "dateAdded": at}}
	p.app.history = []obj{
		with(event("grabbed", "good", "AA", 0, at), obj{"movieId": o["id"]}), with(event("downloadFolderImported", "good", "AA", 0, at), obj{"movieId": o["id"]}),
	}
	p.client.more["aa"] = lists(1, "good/x.mkv")
	p.app.folders["/films"] = append(p.app.folders["/films"], obj{"path": o["path"]})
	p.home.held["1"] = append(p.home.held["1"], plexTitle("600", id))
}

// goodFilm is a release that is fit for a suggestion.
func goodFilm() obj { return with(release("good", 50), obj{"infoHash": "AA"}) }

// inPlexNow returns supervisarr with a film that was suggested, fetched and shown in the row.
func inPlexNow(t *testing.T, change func(*config.Config)) *picking {
	t.Helper()
	p := newPicking(t, kindFilm, []int{2}, change)
	p.app.single["movie"] = []obj{goodFilm()}
	p.pass(t)
	if p.has(2) == nil || len(p.app.grabs) != 1 {
		t.Fatalf("added %v and grabbed %v", p.has(2), p.app.grabs)
	}
	p.arrives(2)
	p.clock = p.clock.Add(time.Hour)
	p.pass(t)
	if got := p.saved(t, 2); got.Arrived.IsZero() || len(p.home.made) != 1 {
		t.Fatalf("not in Plex: %+v", got)
	}
	return p
}

func TestARowOnHome(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, nil)
	if got := fmt.Sprint(p.has(2)["tags"]); got != fmt.Sprint([]int{pickTag}) {
		t.Errorf("tagged %s", got)
	}
	equal(t, "watchlist", p.onList(t), nil)
	equal(t, "calls", p.home.calls, []string{"POST /library/collections", "POST /hubs/sections/1/manage", "PUT /hubs/sections/1/manage/custom.collection.1.901/move"})
	if m := p.home.made[0]; m.title != "Films for you" || !slices.Equal(m.items, []string{"600"}) {
		t.Errorf("made %+v", m)
	}
	p.pass(t)
	if len(p.home.calls) != 3 {
		t.Errorf("went on with %v", p.home.calls[3:])
	}

	// It isn't one of the user's titles anywhere.
	st, err := p.Status(t.Context())
	if err != nil || len(st.Titles) != 0 {
		t.Errorf("status has %+v and %v", st.Titles, err)
	}
	if kept, err := p.KeptTitles(t.Context()); err != nil || len(kept) != 0 {
		t.Errorf("kept has %+v and %v", kept, err)
	}
	if _, err := p.Kept(t.Context(), kindFilm, 7); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("it has a page: %v", err)
	}
	if pages := p.Pages(t.Context()); len(pages) != 1 {
		t.Errorf("pages for %+v", pages)
	}
	found, err := p.Find(t.Context(), "two")
	if err != nil || slices.ContainsFunc(found, func(f Found) bool { return f.Have }) {
		t.Errorf("found %+v and %v", found, err)
	}
}

func TestOffByDefault(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindFilm, []int{2}, func(c *config.Config) { c.ForYouRows.Enabled = false })
	p.app.single["movie"] = []obj{goodFilm()}
	p.pass(t)
	equal(t, "writes", p.app.writes, nil)
	equal(t, "calls", p.home.calls, nil)
}

func TestADryRunOnlySaysWhatItWouldPick(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*config.Config){
		"dry run": func(c *config.Config) { c.DryRun, c.ForYouRows.Films = true, 2 },
		"only":    only("tmdb:77"),
	} {
		t.Run(name, func(t *testing.T) {
			p := newPicking(t, kindFilm, []int{2, 3, 4}, change)
			p.app.single["movie"] = []obj{goodFilm()}
			p.pass(t)
			p.pass(t)
			equal(t, "writes", p.app.writes, nil)
			equal(t, "searches", p.app.searches, nil)
			equal(t, "calls", p.home.calls, nil)
			if picks, err := p.store.Picks(t.Context()); err != nil || len(picks) > 0 {
				t.Errorf("saved %+v and %v", picks, err)
			}
			decisions, err := p.Decisions(t.Context(), 10)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range decisions {
				if d.Action == "pick" && d.DryRun {
					got = append(got, d.Title)
				}
			}
			slices.Sort(got)
			want := []string{"T2", "T3"}
			if name == "only" {
				want = append(want, "T4")
			}
			equal(t, "picked", got, want)
		})
	}
}

func TestTheNextBestWithoutAGoodCopy(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindFilm, []int{2, 3, 4, 5, 6, 8}, func(c *config.Config) { c.ForYouRows.PerDay = 1 })
	p.app.single["movie"] = []obj{release("weak", 2)}
	p.pass(t)
	equal(t, "grabs", p.app.grabs, nil)
	equal(t, "writes", p.app.writes, []string{"POST movie", "DELETE movie/7"})
	if got := p.saved(t, 2); got.Live() {
		t.Errorf("still at it: %+v", got)
	}
	p.app.single["movie"] = []obj{goodFilm()}
	p.pass(t)
	equal(t, "grabs", p.app.grabs, []string{"good"})
	if p.has(3) == nil || p.has(2) != nil {
		t.Errorf("has %v", p.app.titles)
	}
	// One a day is all.
	p.arrives(3)
	p.pass(t)
	if len(p.app.titles) != 2 {
		t.Errorf("picked another on the same day: %v", p.app.titles)
	}
	p.clock = p.clock.Add(25 * time.Hour)
	p.app.single["movie"], p.app.history = nil, nil // the fake has only one for all of them
	for range 6 {
		p.pass(t)
	}
	if n := len(p.app.searches); n != 5 {
		t.Errorf("searched %d times in two days", n)
	}
	if p.saved(t, 2).At != testNow {
		t.Error("tried the first again")
	}
}

func TestWatchlistFirst(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindFilm, []int{2}, nil)
	if err := p.plex.AddToWatchlist(t.Context(), "m9"); err != nil {
		t.Fatal(err)
	}
	p.app.single["movie"] = []obj{goodFilm()}
	p.pass(t)
	var order []string
	for _, b := range p.app.bodies {
		if b["tmdbId"] != nil {
			order = append(order, fmt.Sprint(b["tmdbId"], b["tags"]))
		}
	}
	equal(t, "added", order, []string{"9 [7]", "2 [8]"})
}

func TestAPickBecomesYours(t *testing.T) {
	t.Parallel()
	for name, do := range map[string]func(t *testing.T, p *picking){
		"played":  func(_ *testing.T, p *picking) { p.home.held["1"][1]["viewCount"] = 1 },
		"started": func(_ *testing.T, p *picking) { p.home.held["1"][1]["viewOffset"] = 60000 },
		"on the watchlist": func(t *testing.T, p *picking) {
			t.Helper()
			if err := p.plex.AddToWatchlist(t.Context(), "m2"); err != nil {
				t.Fatal(err)
			}
		},
		"asked for": func(t *testing.T, p *picking) {
			t.Helper()
			if _, err := p.Request(t.Context(), kindFilm, 2); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := inPlexNow(t, nil)
			do(t, p)
			p.app.writes, p.app.bodies = nil, nil
			p.pass(t)
			p.pass(t)
			equal(t, "watchlist", p.onList(t), []string{"m2"})
			equal(t, "writes", p.app.writes, []string{"PUT movie/editor", "PUT movie/editor"})
			got := fmt.Sprint(p.app.bodies[0]["applyTags"], p.app.bodies[0]["tags"], p.app.bodies[1]["applyTags"], p.app.bodies[1]["tags"])
			if got != "add[7]remove[8]" {
				t.Errorf("changed the tags with %s", got)
			}
			if x := p.saved(t, 2); x.Live() || !x.Yours {
				t.Errorf("saved %+v", x)
			}
			if len(p.home.made) != 0 {
				t.Errorf("left %+v", p.home.made[0])
			}
			// It's one of the user's for good.
			p.clock = p.clock.Add(30 * 24 * time.Hour)
			p.pass(t)
			if p.has(2) == nil {
				t.Error("removed it")
			}
			equal(t, "deleted", p.client.deleted, nil)
		})
	}
}

func TestKeepsAPick(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, func(c *config.Config) {
		c.Libraries.Permanent = []config.Library{{Name: "Films", Type: config.Movies}}
	})
	if err := p.KeepNew(t.Context(), kindFilm, 2); err != nil {
		t.Fatal(err)
	}
	keeps, err := p.store.Keeps(t.Context())
	if err != nil || len(keeps) != 1 || !p.saved(t, 2).Yours {
		t.Errorf("keeps %v and %v", keeps, err)
	}
}

func TestUnplayedAfterTwoWeeks(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, nil)
	p.app.mayErase = true
	p.app.writes = nil
	p.clock = p.clock.Add(13 * 24 * time.Hour)
	p.app.single["movie"] = nil
	p.pass(t)
	equal(t, "writes", p.app.writes, nil)
	p.clock = p.clock.Add(25 * time.Hour)
	p.app.onDelete = nil
	p.pass(t)
	if p.has(2) != nil {
		t.Fatal("it's still there")
	}
	// Radarr forgets it along with the title.
	p.app.history = nil
	p.clock = p.clock.Add(time.Hour)
	p.pass(t)
	equal(t, "writes", p.app.writes, []string{"DELETE movie/7"})
	equal(t, "torrents", p.client.deleted, []string{"aa"})
	if len(p.home.made) != 0 {
		t.Errorf("left an empty row: %+v", p.home.made[0])
	}
	if marks := p.marksOf(t); len(marks) != 0 {
		t.Errorf("marked %v", marks)
	}
	p.pass(t)
	if p.has(2) != nil {
		t.Error("picked it again at once")
	}
}

// Everything that keeps a pick from being removed with its files.
func TestNeverRemovesWhatYouMayWant(t *testing.T) {
	t.Parallel()
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, do := range map[string]func(t *testing.T, p *picking){
		"played":                 func(_ *testing.T, p *picking) { p.home.held["1"][1]["viewCount"] = 1 },
		"played in part":         func(_ *testing.T, p *picking) { p.home.held["1"][1]["viewOffset"] = 5 },
		"played long ago":        func(_ *testing.T, p *picking) { p.home.held["1"][1]["lastViewedAt"] = 5 },
		"without a file in Plex": func(_ *testing.T, p *picking) { p.home.held["1"][1]["deletedAt"] = 5 },
		"rated":                  func(_ *testing.T, p *picking) { p.home.held["1"][1]["userRating"] = 8 },
		"playing now":            func(_ *testing.T, p *picking) { p.home.sessions = []obj{{"ratingKey": "600"}} },
		"played by somebody else": func(_ *testing.T, p *picking) {
			p.home.history = []obj{{"accountID": 5, "type": "movie", "title": "x", "ratingKey": "600", "viewedAt": p.clock.Unix()}}
		},
		"played under another key": func(_ *testing.T, p *picking) {
			p.home.history = []obj{{"accountID": 5, "type": "movie", "title": "T2", "ratingKey": "1", "viewedAt": p.clock.Unix()}}
		},
		"on the watchlist":         func(t *testing.T, p *picking) { must(t, p.plex.AddToWatchlist(t.Context(), "m2")) },
		"a title without ID on it": func(t *testing.T, p *picking) { must(t, p.plex.AddToWatchlist(t.Context(), "m0")) },
		"to be kept": func(t *testing.T, p *picking) {
			must(t, p.store.AddKeep(t.Context(), "movie/7", store.Keep{Kind: kindFilm, ID: 7, At: p.clock.Add(24 * time.Hour)}))
		},
		"kept once": func(t *testing.T, p *picking) {
			must(t, p.store.Record(t.Context(), store.Decision{At: p.clock, Action: "keep", Kind: kindFilm, Title: "T2"}))
		},
		"another tag":            func(_ *testing.T, p *picking) { p.has(2)["tags"] = []int{pickTag, 9} },
		"no tag":                 func(_ *testing.T, p *picking) { p.has(2)["tags"] = []int{} },
		"both tags":              func(_ *testing.T, p *picking) { p.has(2)["tags"] = []int{pickTag, 7} },
		"monitored":              func(_ *testing.T, p *picking) { p.has(2)["monitored"] = true },
		"moved":                  func(_ *testing.T, p *picking) { p.has(2)["path"] = "/kept/T2" },
		"the root folder itself": func(_ *testing.T, p *picking) { p.has(2)["path"] = "/films/" },
		"a shared folder":        func(_ *testing.T, p *picking) { p.has(oldTitle)["path"] = fmt.Sprint(p.has(2)["path"], "/Other") },
		"another file": func(_ *testing.T, p *picking) {
			p.app.files = append(p.app.files, obj{"id": 301, "dateAdded": testNow})
		},
		"a newer file":                    func(_ *testing.T, p *picking) { p.app.files[0]["dateAdded"] = p.clock.Format(time.RFC3339) },
		"a file from nowhere":             func(_ *testing.T, p *picking) { p.app.history = nil },
		"a file from somebody's download": func(_ *testing.T, p *picking) { p.app.history[0]["sourceTitle"] = "theirs" },
		"no history":                      func(_ *testing.T, p *picking) { p.home.broken = "/history/all" },
		"no sessions":                     func(_ *testing.T, p *picking) { p.home.broken = "/status/sessions" },
		"no library":                      func(_ *testing.T, p *picking) { p.home.broken = "/sections/1/all" },
		"no libraries":                    func(_ *testing.T, p *picking) { p.home.broken = "/library/sections" },
		"no files":                        func(_ *testing.T, p *picking) { p.app.broken = map[string]bool{"GET moviefile": true} },
		"no history of downloads":         func(_ *testing.T, p *picking) { p.app.broken = map[string]bool{"GET history/movie": true} },
		"not in Plex any more":            func(_ *testing.T, p *picking) { p.home.held["1"] = p.home.held["1"][:1] },
		"another title in its place":      func(_ *testing.T, p *picking) { p.has(2)["id"] = 70 },
	} {
		t.Run(name, func(t *testing.T) {
			p := inPlexNow(t, nil)
			p.app.single["movie"] = nil
			p.clock = p.clock.Add(15 * 24 * time.Hour)
			do(t, p)
			for range 3 {
				_ = p.Pass(t.Context())
				p.clock = p.clock.Add(7 * time.Hour)
			}
			// The fake reports any removal with files.
			if p.has(2) == nil {
				t.Error("it was removed")
			}
			equal(t, "torrents", p.client.deleted, nil)
		})
	}
}

func TestKeepsThePickWhenItCantBeRemoved(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, nil)
	p.app.mayErase = true
	p.clock = p.clock.Add(15 * 24 * time.Hour)
	p.app.broken = map[string]bool{"DELETE movie/7": true}
	p.pass(t)
	if x := p.saved(t, 2); !x.Live() || !x.Leaving.IsZero() {
		t.Errorf("saved %+v", x)
	}
	equal(t, "torrents", p.client.deleted, nil)
}

func TestDeletedInPlex(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, nil)
	p.app.single["movie"] = nil
	p.home.held["1"] = p.home.held["1"][:1]
	p.pass(t)
	if len(p.marksOf(t)) > 0 || p.has(2) == nil {
		t.Fatal("it was too quick to believe it")
	}
	p.has(2)["hasFile"] = false // Radarr has looked
	p.clock = p.clock.Add(61 * time.Minute)
	p.pass(t)
	if got := p.marksOf(t)["m2"]; got != store.NotInterested {
		t.Errorf("marked %q", got)
	}
	if p.has(2) != nil {
		t.Error("it's still in Radarr")
	}
	p.app.history = nil
	p.clock = p.clock.Add(time.Hour)
	p.pass(t)
	equal(t, "torrents", p.client.deleted, []string{"aa"})
	if len(p.home.made) != 0 {
		t.Error("left an empty row")
	}
	p.clock = p.clock.Add(100 * 24 * time.Hour)
	p.pass(t)
	if p.has(2) != nil {
		t.Error("picked it again")
	}
}

// Some clients drop a torrent along with its last file.
func TestDeletedWithItsTorrent(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, func(c *config.Config) { c.Watchlist.Mode = config.Stream })
	p.app.single["movie"] = nil
	p.home.held["1"] = p.home.held["1"][:1]
	delete(p.client.more, "aa")
	p.has(2)["hasFile"] = false
	p.pass(t)
	if len(p.marksOf(t)) > 0 || p.has(2) == nil {
		t.Fatal("it was too quick to believe it")
	}
	p.clock = p.clock.Add(61 * time.Minute)
	p.pass(t)
	if got := p.marksOf(t)["m2"]; got != store.NotInterested || p.has(2) != nil {
		t.Errorf("marked %q", got)
	}
}

func TestManyGoneAtOnceAreLeftAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		others int
		apart  time.Duration // from when the first went to when the rest did
		back   bool          // one comes back
		marked int
	}{
		"two":                   {1, 0, false, 2},
		"three":                 {2, 0, false, 0},
		"three within the hour": {2, 50 * time.Minute, false, 0},
		"three, and one again":  {2, 0, true, 0},
		"three over the day":    {2, 5 * time.Hour, false, 3},
	} {
		t.Run(name, func(t *testing.T) {
			p := inPlexNow(t, func(c *config.Config) { c.Watchlist.Mode = config.Stream })
			p.app.single["movie"], p.app.history = nil, nil
			ids := []int{2}
			for id := 3; id < 3+tc.others; id++ {
				ids = append(ids, id)
				p.app.titles = append(p.app.titles, obj{"id": 20 + id, "tmdbId": id, "title": fmt.Sprintf("T%d", id), "tags": []int{pickTag}, "path": fmt.Sprintf("/films/T%d", id), "hasFile": true})
				p.home.held["1"] = append(p.home.held["1"], plexTitle(fmt.Sprint(600+id), id))
				pick := store.Pick{Kind: kindFilm, ID: p.plexID(id), Title: fmt.Sprintf("T%d", id), Known: id, App: 20 + id, Root: "/films", At: p.clock, Grabbed: p.clock}
				if err := p.store.SavePick(t.Context(), pick); err != nil {
					t.Fatal(err)
				}
			}
			p.pass(t)
			all := slices.Clone(p.home.held["1"])
			gone := func(id int) {
				p.has(id)["hasFile"] = false
				p.home.held["1"] = slices.DeleteFunc(slices.Clone(p.home.held["1"]), func(o obj) bool { return o["title"] == fmt.Sprintf("T%d", id) })
			}
			gone(2)
			if tc.apart > 0 {
				p.pass(t)
				p.clock = p.clock.Add(tc.apart)
			}
			for _, id := range ids[1:] {
				gone(id)
			}
			p.pass(t)
			if tc.back {
				p.home.held["1"] = all[:2]
			}
			for range 12 {
				p.clock = p.clock.Add(61 * time.Minute)
				p.pass(t)
			}
			if marks := p.marksOf(t); len(marks) != tc.marked {
				t.Errorf("marked %v", marks)
			}
			for _, id := range ids {
				if tc.marked == 0 && p.has(id) == nil {
					t.Errorf("T%d was removed", id)
				}
			}
			equal(t, "torrents", p.client.deleted, nil)
		})
	}
}

// What makes a pick that is gone from Plex look deleted, and isn't the user's doing.
func TestNotEverythingGoneIsDeleted(t *testing.T) {
	t.Parallel()
	gone := func(p *picking) { p.home.held["1"] = p.home.held["1"][:1] }
	noFile := func(p *picking) { p.has(2)["hasFile"] = false }
	for name, do := range map[string]struct{ first, later func(p *picking) }{
		"the library is missing":      {func(p *picking) { p.home.broken = "/library/sections" }, noFile},
		"the library can't be read":   {func(p *picking) { p.home.broken = "/sections/1/all" }, noFile},
		"the library is empty":        {func(p *picking) { p.home.held["1"] = nil }, noFile},
		"Plex still has it":           {func(p *picking) { gone(p); p.home.held["9"] = []obj{plexTitle("600", 2)} }, noFile},
		"Plex doesn't say":            {func(p *picking) { gone(p); p.home.broken = "/metadata/600" }, noFile},
		"Radarr still has the file":   {gone, func(*picking) {}},
		"it's back":                   {gone, func(p *picking) { noFile(p); p.home.held["1"] = append(p.home.held["1"], plexTitle("600", 2)) }},
		"the disk isn't there":        {gone, func(p *picking) { noFile(p); p.app.mounted = false }},
		"the folder is empty":         {gone, func(p *picking) { noFile(p); p.app.folders = nil }},
		"the other title is gone too": {gone, func(p *picking) { noFile(p); p.has(oldTitle)["hasFile"], p.has(oldTitle)["statistics"] = false, nil }},
		"Plex can't find the others":  {gone, func(p *picking) { noFile(p); p.home.held["1"][0]["deletedAt"] = 5 }},
		"the others are gone in Plex": {gone, func(p *picking) { noFile(p); p.home.held["1"] = nil }},
		"Radarr doesn't answer":       {gone, func(p *picking) { noFile(p); p.app.broken = map[string]bool{"GET rootfolder": true} }},
		"the client doesn't answer":   {gone, func(p *picking) { noFile(p); p.client.down = true }},
		"supervisarr dropped its torrent": {gone, func(p *picking) {
			noFile(p)
			if err := p.deleteTorrent(context.Background(), "AA"); err != nil {
				panic(err)
			}
			p.client.deleted = nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			p := inPlexNow(t, nil)
			p.app.single["movie"] = nil
			do.first(p)
			_ = p.Pass(t.Context())
			do.later(p)
			for range 4 {
				p.clock = p.clock.Add(61 * time.Minute)
				_ = p.Pass(t.Context())
			}
			if marks := p.marksOf(t); len(marks) > 0 {
				t.Errorf("marked %v", marks)
			}
			equal(t, "torrents", p.client.deleted, nil)
		})
	}
}

func TestRemovedInItsApp(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, nil)
	p.app.single["movie"] = nil
	before := p.app.titles
	// An app that has nothing at all has more on its mind.
	p.app.titles = nil
	p.pass(t)
	p.clock = p.clock.Add(2 * time.Hour)
	p.pass(t)
	if !p.saved(t, 2).Live() {
		t.Fatal("believed an empty app")
	}
	p.app.titles = before[:1]
	p.pass(t)
	p.clock = p.clock.Add(2 * time.Hour)
	p.pass(t)
	if got := p.marksOf(t)["m2"]; got != store.Had || p.saved(t, 2).Live() {
		t.Errorf("marked %q", got)
	}
	equal(t, "torrents", p.client.deleted, nil)
}

func TestLeavesFilesFromBefore(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindFilm, []int{2}, nil)
	p.app.single["movie"] = []obj{goodFilm()}
	p.app.folders["/films"] = append(p.app.folders["/films"], obj{"path": "/films/T2<nil>"})
	p.app.folders["/films/T2<nil>"] = []obj{{"path": "/films/T2<nil>/Extras"}}
	p.pass(t)
	equal(t, "grabs", p.app.grabs, nil)
	equal(t, "writes", p.app.writes, []string{"POST movie", "DELETE movie/7"})
	equal(t, "torrents", p.client.deleted, nil)
}

func TestOnlyTouchesItsOwnRow(t *testing.T) {
	t.Parallel()
	t.Run("by the same name", func(t *testing.T) {
		p := newPicking(t, kindFilm, []int{2}, nil)
		p.home.made = []*made{{key: "10", library: "1", title: "films for you", items: []string{"500"}}}
		p.app.single["movie"] = []obj{goodFilm()}
		p.pass(t)
		p.arrives(2)
		p.pass(t)
		p.pass(t)
		equal(t, "calls", p.home.calls, nil)
	})
	t.Run("renamed", func(t *testing.T) {
		p := inPlexNow(t, nil)
		p.home.made[0].title = "Mine"
		p.pass(t)
		if len(p.home.made) != 2 || p.home.made[1].title != "Films for you" {
			t.Fatalf("has %d rows", len(p.home.made))
		}
		p.home.held["1"][1]["viewCount"] = 1
		p.pass(t)
		if len(p.home.made) != 1 || p.home.made[0].title != "Mine" || len(p.home.made[0].items) != 1 {
			t.Errorf("left %+v", p.home.made)
		}
	})
	t.Run("a read that failed", func(t *testing.T) {
		p := inPlexNow(t, nil)
		for _, path := range []string{"/library/sections", "/sections/1/all", "/sections/1/collections", "/children"} {
			p.home.broken, p.home.calls = path, nil
			_ = p.Pass(t.Context())
			if equal(t, path, p.home.calls, nil); len(p.home.made) != 1 {
				t.Errorf("%s: the row is gone", path)
			}
		}
	})
}

func TestTheRowFollowsThePicks(t *testing.T) {
	t.Parallel()
	p := inPlexNow(t, nil)
	p.suggest(t, 3)
	p.app.history = nil // the fake has only one for all of them
	p.app.single["movie"] = []obj{with(release("next", 50), obj{"infoHash": "BB"})}
	p.pass(t)
	o := p.has(3)
	if o == nil {
		t.Fatal("no second pick")
	}
	o["hasFile"] = true
	p.home.held["1"] = append(p.home.held["1"], plexTitle("601", 3))
	p.home.calls = nil
	p.pass(t)
	equal(t, "row", p.home.made[0].items, []string{"600", "601"})
	p.home.held["1"][1]["viewCount"] = 1
	p.pass(t)
	equal(t, "row", p.home.made[0].items, []string{"601"})
	equal(t, "calls", p.home.calls, []string{"PUT /library/collections/901/items", "DELETE /library/collections/901/items/600"})
}

func TestNeedsTheSameClient(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindFilm, []int{2}, nil)
	p.app.single["movie"] = []obj{goodFilm()}
	p.app.clients = []obj{{"id": 1, "enable": true, "tags": []int{7}}, {"id": 2, "enable": true, "tags": []int{}}}
	p.pass(t)
	equal(t, "writes", p.app.writes, nil)
	p.app.clients[0]["tags"] = []int{7, pickTag}
	p.pass(t)
	equal(t, "grabs", p.app.grabs, []string{"good"})
}

func TestGivesUpOnADownload(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindFilm, []int{2}, nil)
	p.app.single["movie"] = []obj{goodFilm()}
	p.pass(t)
	p.app.single["movie"] = nil
	p.app.queue = []obj{with(onItsWay(11, 0, "aa", "good"), obj{"movieId": 7})}
	p.app.history = []obj{with(event("grabbed", "good", "AA", 0, testNow.Format(time.RFC3339)), obj{"movieId": 7})}
	p.client.more["aa"] = lists(0.5, "good/x.mkv")
	p.clock = p.clock.Add(47 * time.Hour)
	p.app.writes = nil
	p.pass(t)
	equal(t, "writes", p.app.writes, nil)
	p.clock = p.clock.Add(2 * time.Hour)
	p.pass(t)
	if len(p.app.writes) != 2 || !strings.HasPrefix(p.app.writes[0], "DELETE queue/11") || !strings.Contains(p.app.writes[0], "removeFromClient=true") || p.app.writes[1] != "DELETE movie/7" {
		t.Errorf("wrote %v", p.app.writes)
	}
}

func TestAShowStartsWithOneEpisode(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindShow, []int{2}, nil)
	p.app.episodes = airing([]obj{episode(1, nil), episode(2, nil), episode(3, nil)})
	p.app.season = []obj{release("e1", 50, 1), release("e2", 50, 2), release("e3", 50, 3)}
	p.app.single = map[string][]obj{"1": {release("e1", 50, 1)}}
	p.pass(t)
	equal(t, "grabs", p.app.grabs, []string{"e1"})

	o := p.has(2)
	o["statistics"] = obj{"episodeFileCount": 1}
	p.app.episodes[0]["hasFile"], p.app.episodes[0]["episodeFileId"] = true, 300
	p.home.held["2"] = append(p.home.held["2"], plexTitle("600", 2))
	p.home.leaves["600"] = []obj{{"ratingKey": "700"}}
	p.clock = p.clock.Add(time.Hour)
	p.pass(t)
	p.pass(t)
	equal(t, "grabs", p.app.grabs, []string{"e1"})
	if len(p.home.made) != 1 || p.home.made[0].title != "Shows for you" {
		t.Fatalf("made %+v", p.home.made)
	}

	// A minute of it is enough.
	p.home.leaves["600"][0]["viewOffset"] = 60000
	p.pass(t)
	equal(t, "watchlist", p.onList(t), []string{"s2"})
	p.app.single = map[string][]obj{"2": {release("e2", 50, 2)}, "3": {release("e3", 50, 3)}}
	p.clock = p.clock.Add(7 * time.Hour)
	p.pass(t)
	equal(t, "grabs", p.app.grabs, []string{"e1", "e2", "e3"})
}

func TestAShowTakesOneFileOfAPack(t *testing.T) {
	t.Parallel()
	p := newPicking(t, kindShow, []int{2}, nil)
	pack1, names := oneSeason()
	for key, o := range names {
		if o["series"] != nil {
			o["series"] = obj{"id": 7}
		}
		p.app.names[strings.Replace(key, "S S0", "Looked up S0", 1)] = o
	}
	p.client.files = pack1.files
	p.app.episodes = sixEpisodes()
	p.app.season = []obj{with(pack("s1", 50, allSix...), obj{"infoHash": "ABC"})}
	p.sleep = noSleep
	p.pass(t)
	equal(t, "grabs", p.app.grabs, []string{"s1"})
	equal(t, "files", p.client.chosen(), []string{"0"})

	// Two weeks on, it goes with its torrent.
	o, at := p.has(2), p.clock.Format(time.RFC3339)
	o["statistics"] = obj{"episodeFileCount": 1}
	p.app.episodes[0]["hasFile"], p.app.episodes[0]["episodeFileId"] = true, 300
	p.app.files = []obj{{"id": 300, "dateAdded": at}}
	p.app.history = []obj{event("grabbed", "s1", "ABC", 1, at), event("downloadFolderImported", "s1", "ABC", 1, at)}
	p.home.held["2"] = append(p.home.held["2"], plexTitle("600", 2))
	p.home.leaves["600"] = []obj{{"ratingKey": "700"}}
	p.clock = p.clock.Add(time.Hour)
	p.pass(t)

	// Not while there is a second episode of it, though.
	o["statistics"] = obj{"episodeFileCount": 2}
	p.clock = p.clock.Add(15 * 24 * time.Hour)
	p.app.season, p.app.writes = nil, nil
	p.pass(t)
	equal(t, "writes", p.app.writes, nil)
	o["statistics"] = obj{"episodeFileCount": 1}
	p.app.mayErase = true
	p.clock = p.clock.Add(7 * time.Hour)
	p.pass(t)
	p.app.history = nil
	p.clock = p.clock.Add(time.Hour)
	p.pass(t)
	equal(t, "writes", p.app.writes, []string{"DELETE series/7"})
	equal(t, "torrents", p.client.deleted, []string{"abc"})
}

func TestTheFeedIsntTaughtByPicks(t *testing.T) {
	t.Parallel()
	key := feed.Key{Kind: kindFilm, ID: "m2"}
	for name, tc := range map[string]struct {
		view   viewing
		wanted bool
		want   int
	}{
		"left alone": {viewing{}, false, 0}, "watched": {viewing{watched: true}, false, 1}, "wanted": {viewing{}, true, 1},
	} {
		l := &learner{seen: map[feed.Key]*viewing{key: &tc.view}, picked: map[feed.Key]bool{key: true}, wanted: map[feed.Key]int{}, held: map[feed.Key]bool{key: true}}
		l.Supervisor = &Supervisor{now: time.Now}
		if tc.wanted {
			l.wanted[key] = 0
		}
		if got := l.had(); len(got) != tc.want {
			t.Errorf("%s: remembers %+v", name, got)
		}
	}
}
