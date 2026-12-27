package supervisor

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// These tests run something once for every request that it makes, with that request or what follows it going
// wrong, and then let it go on as usual. Whatever breaks, it must end as it would have, or with the old copies.

// The ways in which a request goes wrong.
const (
	refused = "refused"    // the server says that it can't
	cutOff  = "cut off"    // the server does it, but its answer doesn't arrive
	stopped = "stopped"    // supervisarr is stopped once the server has done it
	unheard = "unheard of" // the server doesn't know what it's asked about
	// Any other is a table that the database can't use from then on.
)

// wrong is what goes wrong, and when.
type wrong struct {
	how string
	at  int // the number of the request
	// only is the requests that count, or empty for all of them.
	only string

	mu    sync.Mutex
	on    bool
	count int
	where string // the request that it went wrong at
	stop  context.CancelFunc
	dir   string // of the database
	t     *testing.T
	see   func(*http.Request) // looks at every request before it's passed on
}

// hits reports whether this is the request that goes wrong.
func (w *wrong) hits(r *http.Request) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.see != nil {
		w.see(r)
	}
	where := r.Method + " " + r.URL.Path
	if w.only != "" && w.only != where {
		return false
	}
	if w.count++; !w.on || w.count != w.at {
		return false
	}
	w.where = where
	return true
}

// before puts something in front of a server that passes requests on until one is to go wrong.
func (w *wrong) before(address string) string {
	if address == "" {
		return ""
	}
	to, err := url.Parse(address)
	if err != nil {
		w.t.Fatal(err)
	}
	pass := httputil.NewSingleHostReverseProxy(to)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !w.hits(r) {
			pass.ServeHTTP(rw, r)
			return
		}
		switch w.how {
		case refused:
			http.Error(rw, "restarting", http.StatusServiceUnavailable)
		case unheard:
			http.Error(rw, "not in the cache", http.StatusNotFound)
		case cutOff:
			pass.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		case stopped:
			pass.ServeHTTP(httptest.NewRecorder(), r)
			w.stop()
			panic(http.ErrAbortHandler)
		default:
			w.table(w.how, w.how+"_lost")
			pass.ServeHTTP(rw, r)
		}
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // a cut off answer is a panic to it
	w.t.Cleanup(srv.Close)
	return srv.URL
}

// table renames a table under the database's feet.
func (w *wrong) table(from, to string) {
	db, err := sql.Open("sqlite", filepath.Join(w.dir, "supervisarr.db")+"?_pragma=busy_timeout(5000)")
	if err == nil {
		_, err = db.ExecContext(context.Background(), "ALTER TABLE "+from+" RENAME TO "+to)
		_ = db.Close()
	}
	if err != nil {
		w.t.Error(err)
	}
}

// during runs do with what is to go wrong, and reports whether it came to that.
func (w *wrong) during(do func(context.Context)) bool {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.stop, w.on, w.count = cancel, true, 0
	do(ctx)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.on = false
	if w.where != "" && w.how != refused && w.how != cutOff && w.how != stopped {
		w.table(w.how+"_lost", w.how)
	}
	return w.where != ""
}

// restarts is supervisarr starting again, with the same database.
func (h *harness) restarts() {
	h.Supervisor = New(h.cfg, h.plex, h.store, h.log)
	h.now = func() time.Time { return h.clock }
	h.sleep = noSleep
}

// through has everything but Plex go through w, and checks that no download goes that a file is from.
func (h *harness) through(t *testing.T, w *wrong) {
	w.t, w.dir = t, h.dir
	h.cfg.Radarr.URL, h.cfg.Sonarr.URL, h.cfg.TorrentClient.URL = w.before(h.cfg.Radarr.URL), w.before(h.cfg.Sonarr.URL), w.before(h.cfg.TorrentClient.URL)
	h.restarts()
	w.see = func(r *http.Request) {
		var hashes []string
		switch {
		case r.Method == http.MethodDelete && r.URL.Query().Get("removeFromClient") == "true":
			for _, a := range []*fakeArr{h.radarr, h.sonarr} {
				if a == nil {
					continue
				}
				for _, q := range a.queue {
					if strings.HasSuffix(r.URL.Path, "/queue/"+fmt.Sprint(q["id"])) {
						hashes = append(hashes, fmt.Sprint(q["downloadId"]))
					}
				}
			}
		case strings.HasSuffix(r.URL.Path, "/torrents/delete"):
			hashes = []string{r.FormValue("hashes")}
			r.Body = http.NoBody
			body := r.PostForm.Encode()
			r.Body, r.ContentLength = readCloser(body), int64(len(body))
		}
		for _, hash := range hashes {
			if id, plays := h.playing(hash); plays {
				t.Errorf("%s went, which %v plays from", hash, id)
			}
		}
	}
}

type stringBody struct{ *strings.Reader }

func (stringBody) Close() error { return nil }

func readCloser(s string) stringBody { return stringBody{strings.NewReader(s)} }

// playing returns an episode, or 0 for the film, whose file is from a download.
func (h *harness) playing(hash string) (any, bool) {
	for _, a := range []*fakeArr{h.radarr, h.sonarr} {
		if a == nil {
			continue
		}
		have := map[any]bool{}
		for _, e := range a.episodes {
			have[e["id"]] = e["hasFile"] == true
		}
		if a == h.radarr && len(a.titles) > 0 {
			have[0] = a.titles[0]["hasFile"] == true
		}
		for id, there := range have {
			from := ""
			for _, e := range a.history {
				if e["episodeId"] == id && e["eventType"] == "downloadFolderImported" {
					from = fmt.Sprint(e["downloadId"])
				}
			}
			if there && strings.EqualFold(from, hash) {
				return id, true
			}
		}
	}
	return nil, false
}

// everyWay runs one with each thing that can go wrong, at one request after another until it's through. one
// reports whether it came to that. They take turns, as all of them at every request takes minutes. With
// EVERY_STEP set they don't.
func everyWay(t *testing.T, tables []string, one func(t *testing.T, w *wrong) bool) {
	t.Helper()
	run := func(how string, from, by int) {
		if os.Getenv("EVERY_STEP") != "" {
			from, by = 1, 1
		}
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			for at := from; ; at += by {
				w, came := &wrong{how: how, at: at}, false
				// In a test of its own, so that its servers and database go once it's done.
				if !t.Run(strconv.Itoa(at), func(t *testing.T) { came = one(t, w) }) {
					t.Fatalf("at request %d, %s", at, w.where)
				}
				if !came {
					if at == from {
						t.Error("nothing went wrong")
					}
					return
				}
				if at > 1000 {
					t.Fatal("it never ends")
				}
			}
		})
	}
	requests := []string{refused, cutOff, stopped}
	for i, how := range requests {
		run(how, 1+i, len(requests))
	}
	for i, table := range tables {
		run(table, 1+i, 2*len(tables))
	}
}

// swapTables are what a swap keeps things in.
var swapTables = []string{"searches", "against", "replacing", "swapped", "packs", "decisions"}

// passTables are what a pass keeps things in.
var passTables = []string{"searches", "against", "replacing", "swapped", "packs", "decisions", "asks", "grabs"}

func TestPassesSurviveAnythingThatGoesWrong(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(t *testing.T) (h *harness, check func(*testing.T, *wrong)){
		"films from a collection": func(t *testing.T) (*harness, func(*testing.T, *wrong)) {
			torrents, names := twoFilms()
			one := movie(1, obj{"title": "One", "qualityProfileId": 2})
			two := movie(2, obj{"title": "Two", "qualityProfileId": 2, "isAvailable": false, "collection": obj{"title": "One Collection"}})
			r := &fakeArr{titles: []obj{one, two}, names: names, single: map[string][]obj{"movie": {release("weak", 2), films("One.Trilogy.1080p", 50, 7)}}}
			r.onGrab = func(guid string) {
				if guid != "weak" {
					r.queue = []obj{{"id": 5, "downloadId": "ABC", "title": guid, "outputPath": "/downloads/Films", "trackedDownloadState": "importBlocked"}}
				}
			}
			r.onImport = func(f obj) {
				r.titles[int(f["movieId"].(float64))-1]["hasFile"] = true
				two["isAvailable"] = true // which comes out later
			}
			r.onDelete = func() { r.queue = nil }
			h := newHarness(t, r, nil, []string{"m1", "m2"}, withTorrents(torrents.serve(t)))
			return h, func(t *testing.T, _ *wrong) {
				if one["hasFile"] != true || two["hasFile"] != true {
					t.Errorf("not every film is there, having grabbed %v", r.grabs)
				}
				if slices.Contains(torrents.chosen(), "2") && len(torrents.chosen()) < 3 {
					t.Errorf("chose %v", torrents.chosen())
				}
				untouchedFiles(t, r, torrents)
			}
		},
		"the next episodes of a pack": func(t *testing.T) (*harness, func(*testing.T, *wrong)) {
			torrents, names := oneSeason()
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(), names: names, season: []obj{hashed(pack("s1", 50, allSix...), "ABC")}}
			s.onGrab = func(string) {
				for id := range 7 {
					if id > 0 {
						s.queue = append(s.queue, with(onItsWay(100+id, id, "ABC", "s1"), obj{"trackedDownloadState": "importPending", "sizeleft": 0, "outputPath": "/downloads/Pack", "status": "completed"}))
						s.history = append(s.history, with(grabbedEvent(id, "ABC", "s1"), obj{"date": testNow}))
					}
				}
				for id := 1; id <= 3; id++ {
					s.episodes[id-1]["hasFile"] = true
					s.history = append(s.history, importedEvent(id, "ABC"))
				}
			}
			s.onDelete = func() { s.queue = nil }
			s.onImport = func(f obj) {
				for _, id := range f["episodeIds"].([]any) {
					n := int(id.(float64))
					s.episodes[n-1]["hasFile"] = true
					s.history = append(s.history, importedEvent(n, "ABC"))
				}
			}
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
			first := true
			s.onClear = func(string) {
				if first { // and the user has got further
					first = false
					if err := h.StartFrom(context.Background(), kindShow, 1, 2); err != nil {
						t.Error(err)
					}
				}
			}
			return h, func(t *testing.T, _ *wrong) {
				for id := 1; id <= 3; id++ {
					if s.episodes[id-1]["hasFile"] != true || torrents.files[id-1]["priority"] == 0 {
						t.Errorf("episode %d isn't there", id)
					}
				}
				untouchedFiles(t, s, torrents)
			}
		},
		"a pack in use without the next episodes": func(t *testing.T) (*harness, func(*testing.T, *wrong)) {
			torrents, s := inUse()
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
			h.startAtFour(t)
			return h, func(t *testing.T, _ *wrong) {
				if !slices.Contains(s.grabs, "s2") {
					t.Errorf("grabbed %v", s.grabs)
				}
				untouchedPack(t, h, torrents, s)
			}
		},
		"a pack with the wrong files": func(t *testing.T) (*harness, func(*testing.T, *wrong)) {
			torrents, s := inUse()
			s.history = nil
			s.episodes = sixEpisodes()
			torrents.files = holding("S01E01.mkv", "S01E02.mkv")
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
			h.startAtFour(t)
			return h, func(t *testing.T, w *wrong) {
				if w.how != refused && strings.HasSuffix(w.where, "POST /api/v3/release") {
					return // it can't tell that it was the one to grab it, and leaves it to the user
				}
				if !slices.Contains(s.grabs, "s2") {
					t.Errorf("grabbed %v", s.grabs)
				}
				for _, q := range s.queue {
					if q["downloadId"] == "ABC" {
						t.Error("the wrong one is still in the queue")
						break
					}
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			everyWay(t, passTables, func(t *testing.T, w *wrong) bool {
				h, check := set(t)
				h.through(t, w)
				if !w.during(func(ctx context.Context) {
					for range 3 {
						_ = h.Pass(ctx)
						h.clock = h.clock.Add(time.Minute)
					}
				}) {
					return false
				}
				h.restarts()
				for range 6 {
					h.pass(t)
					h.clock = h.clock.Add(time.Minute)
				}
				for range 6 { // longer than any wait after a search or a grab
					h.clock = h.clock.Add(8 * 24 * time.Hour)
					h.pass(t)
				}
				check(t, w)
				return true
			})
		})
	}
}

// untouchedFiles checks that no download went along with its files.
func untouchedFiles(t *testing.T, a *fakeArr, client *fakeTorrents) {
	t.Helper()
	for _, w := range a.writes {
		if strings.Contains(w, "removeFromClient=true") {
			t.Errorf("wrote %s", w)
		}
	}
	if len(client.deleted) > 0 {
		t.Errorf("deleted %v", client.deleted)
	}
}

// swapOf is a swap that is ready to go wrong, and where each episode's file is to be from in the end.
type swapOf struct {
	set  func(t *testing.T) (l *living, key string)
	want map[int]string
	gone []string        // the downloads that nothing needs in the end
	then func(l *living) // what happens once it's under way
}

func TestSwapsSurviveAnythingThatGoesWrong(t *testing.T) {
	t.Parallel()
	swaps := func(ctx context.Context, l *living, then func(*living)) {
		for i := range 6 {
			l.Swaps(ctx)
			l.clock = l.clock.Add(15 * time.Second)
			if i == 1 && then != nil {
				then(l)
			}
		}
	}
	film := func(client bool, progress float64) func(t *testing.T) (*living, string) {
		return func(t *testing.T) (*living, string) {
			l := newLiving(t, true, client, map[int]string{0: "old"})
			l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
			l.sends("new", progress, []int{0}, "new/new.mkv")
			l.inPack = []obj{{"path": "/dl/new/new.mkv", "movie": obj{"id": 1}, "size": 5}}
			return l, l.swapTo(t, partOf("new", 0))
		}
	}
	for name, c := range map[string]swapOf{
		"a film": {set: film(true, 1), want: map[int]string{0: "new"}, gone: []string{"old"}},
		"without a torrent client": {
			set: film(false, 0.5), want: map[int]string{0: "new"},
			then: func(l *living) { l.arrives("new") },
		},
		"with a program in it": {
			set: film(true, 0.5), want: map[int]string{0: "old"}, gone: []string{"new"},
			then: func(l *living) {
				if l.client.more["new"] != nil {
					l.client.more["new"] = lists(1, "new/new.mkv", "new/setup.exe")
				}
			},
		},
		"that the user stops": {
			set: film(true, 0.5), want: map[int]string{0: "old"}, gone: []string{"new"},
			then: func(l *living) { _ = l.StopSwap(context.Background(), kindFilm, 1) },
		},
		"that can't be written": {
			set: func(t *testing.T) (*living, string) {
				l, key := film(true, 1)(t)
				put := l.onImport
				l.onImport = func(f obj) {
					if f["path"] == "/dl/Old old/0.mkv" {
						put(f)
						return
					}
					l.titles = []obj{movie(1, obj{"qualityProfileId": 2})} // it deletes first
					l.past("movieFileDeleted", "x", "", 0, "")
				}
				return l, key
			},
			want: map[int]string{0: "old"}, gone: []string{"new"},
		},
		"a pack": {
			set: func(t *testing.T) (*living, string) {
				l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
				l.named(101, 102)
				l.sends("new", 1, []int{101, 102}, "new/101.mkv", "new/102.mkv")
				return l, l.swapTo(t, partOf("new", 101, 102))
			},
			want: map[int]string{101: "new", 102: "new"}, gone: []string{"old"},
		},
		"part of an old pack": {
			set: func(t *testing.T) (*living, string) {
				l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
				l.named(101)
				l.sends("new", 1, []int{101}, "new/101.mkv")
				return l, l.swapTo(t, partOf("new", 101))
			},
			want: map[int]string{101: "new", 102: "old"},
		},
		"a download that is on its way": {
			set: func(t *testing.T) (*living, string) {
				l := newLiving(t, false, true, map[int]string{101: ""})
				l.named(101)
				if err := l.noteTorrent(t.Context(), "slow", false); err != nil {
					t.Fatal(err)
				}
				l.sends("slow", 0.1, []int{101}, "slow/101.mkv")
				l.onGrab("slow")
				l.sends("new", 1, []int{101}, "new/101.mkv")
				return l, l.swapTo(t, partOf("new", 101))
			},
			want: map[int]string{101: "new"}, gone: []string{"slow"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			everyWay(t, swapTables, func(t *testing.T, w *wrong) bool {
				l, key := c.set(t)
				l.through(t, w)
				if !w.during(func(ctx context.Context) { swaps(ctx, l, c.then) }) {
					return false
				}
				l.restarts()
				if c.then != nil {
					l.goOn(time.Minute)
					c.then(l)
				}
				for range 20 {
					// Once it's over a step does nothing but see that, and there are hundreds of these.
					if r, there := l.pending(t, key); !there || !r.Ended.IsZero() {
						l.goOn(time.Minute)
						break
					}
					l.goOn(time.Minute)
				}
				for id, from := range c.want {
					if got := l.from(t, id); got != from {
						r, _ := l.pending(t, key)
						t.Errorf("%d is from %q, not %q: %+v, told %q", id, got, from, r, l.told(t))
					}
				}
				for _, hash := range c.gone {
					// One that it can't be sure of having brought stays, as when the client didn't say what it had.
					if ours, err := l.store.LastSearch(t.Context(), l.newKey(t.Context(), hash)); err != nil || !ours.IsZero() && l.client.more[hash] != nil {
						t.Errorf("%s is still there, %v", hash, err)
					}
				}
				if r, there := l.pending(t, key); there && r.Ended.IsZero() {
					t.Errorf("it isn't over: %+v", r)
				}
				return true
			})
		})
	}
}
