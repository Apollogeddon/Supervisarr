package supervisor

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

type obj = map[string]any

// fakeArr is a Radarr or Sonarr server with canned replies. It records every write and search.
type fakeArr struct {
	titles   []obj // movies or series
	episodes []obj
	queue    []obj
	history  []obj
	others   []obj // the history of titles that the test isn't about
	files    []obj // episode files
	season   []obj
	seasons  map[string][]obj // by season, in place of season
	single   map[string][]obj // by episode ID, or by "movie"
	refuse   map[string]bool  // release GUIDs that fail to grab
	free     int64
	off      string   // an indexer that is switched off
	roots    []string // root folders, or only /tv
	noTag    bool
	copies   bool     // hard links are off
	slow     bool     // season searches never answer
	unknown  bool     // Sonarr's lookup finds nothing
	adds     bool     // a title that is added is there from then on, with ID 7
	genres   []string // of every title that is looked up
	lookups  int
	found    map[int]obj // what Radarr's lookup says of a film
	onSearch func()
	onDelete func() // of a file or download
	onGrab   func(guid string)
	blind    bool            // it doesn't look into videos
	sweeps   bool            // it deletes the folders that it empties
	terms    []obj           // its rules for words in names
	blocked  []obj           // its blocklist
	labels   []obj           // what it was told of files
	onSend   func(body obj)  // a release to grab
	onImport func(file obj)  // by hand
	onClear  func(id string) // of a queue entry, however it's removed
	broken   map[string]bool // "METHOD path" of the calls that fail
	against  []obj           // what it has against importing a file
	unread   bool            // it can't open the files that it's asked about
	busy     bool            // its commands never end

	tags       []obj            // beside the one called stream
	clients    []obj            // its download clients
	folders    map[string][]obj // what is in a folder
	mounted    bool             // its root folders are there
	mayErase   bool             // titles may be removed with their files
	onAdd      func(title obj)
	commands   []obj // that it has yet to do
	onCommands func()
	onWrite    func(path string, body obj)
	flaky      func() (before, after bool) // whether a write fails before it does anything, or only its answer is lost
	writing    *sync.Mutex                 // held while flaky decides on a write and it's done, as nobody may be waiting for that
	added      int

	stubborn bool // it goes on monitoring what it's told not to

	writes   []string
	bodies   []obj
	grabs    []string
	delays   []obj          // its delay profiles
	formats  []obj          // the custom formats themselves
	extra    []obj          // formats of the profile beside its own
	names    map[string]obj // what it makes of file names
	inPack   []obj          // the files of a pack from before
	wanted   []any          // the episodes that each grab was for, or nil for all of them
	searches []string
}

// asked is held to note a search, as one that was given up on may still be there when the next comes.
var asked sync.Mutex

// monitor changes whether it monitors some episodes, by their IDs.
func (f *fakeArr) monitor(ids []any, on bool) {
	f.episodes = slices.Clone(f.episodes)
	for i, e := range f.episodes {
		if slices.ContainsFunc(ids, func(id any) bool { return fmt.Sprint(id) == fmt.Sprint(e["id"]) }) && (on || !f.stubborn) {
			f.episodes[i] = with(maps.Clone(e), obj{"monitored": on})
		}
	}
}

func (f *fakeArr) serve(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	reply := func(pattern string, body func(*http.Request) any) {
		mux.HandleFunc("GET /api/v3/"+pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Api-Key") != "key" {
				t.Errorf("%s: no API key", r.URL.Path)
			}
			_ = json.NewEncoder(w).Encode(body(r))
		})
	}
	reply("indexer", func(*http.Request) any {
		return []obj{
			{"name": "One", "enableInteractiveSearch": true, "supportsSearch": true},
			{"name": "Two", "enableInteractiveSearch": true, "supportsSearch": true},
		}
	})
	reply("health", func(*http.Request) any {
		if f.off == "" {
			return []obj{}
		}
		return []obj{{"source": "IndexerStatusCheck", "type": "warning", "message": "Indexers unavailable due to failures: " + f.off}}
	})
	titles := func(*http.Request) any { return f.titles }
	reply("movie", titles)
	reply("series", titles)
	reply("series/{id}", func(r *http.Request) any {
		i := slices.IndexFunc(f.titles, func(o obj) bool { return fmt.Sprint(o["id"]) == r.PathValue("id") })
		return with(obj{"seasons": []obj{{"seasonNumber": 1}, {"seasonNumber": 2}}}, f.titles[max(i, 0)])
	})
	reply("series/lookup", func(r *http.Request) any {
		f.lookups++
		if f.unknown {
			return []obj{}
		}
		return []obj{{"title": "Looked up", "tvdbId": 2, "tmdbId": 20, "genres": f.genres, "seasons": []obj{{"seasonNumber": 1}}}}
	})
	reply("movie/lookup/tmdb", func(r *http.Request) any {
		f.lookups++
		id, _ := strconv.Atoi(r.URL.Query().Get("tmdbId"))
		return with(obj{"title": "Looked up", "tmdbId": id, "genres": f.genres}, f.found[id])
	})
	reply("movie/lookup", func(*http.Request) any {
		return []obj{{"title": "One", "tmdbId": 1}, {"title": "Two", "tmdbId": 2}}
	})
	reply("parse", func(r *http.Request) any {
		name := r.URL.Query().Get("title")
		if p, ok := f.names[name]; ok {
			return p
		}
		return obj{"title": name}
	})
	reply("manualimport", func(r *http.Request) any {
		if folder := r.URL.Query().Get("folder"); folder != "/downloads/pack" && !strings.HasPrefix(folder, "/dl/") || r.URL.Query().Has("seriesId") {
			t.Errorf("looked in %s", r.URL)
		}
		return f.inPack
	})
	reply("system/status", func(*http.Request) any { return obj{"version": "7.1.0"} })
	reply("episode", func(*http.Request) any { return f.episodes })
	reply("episodefile", func(*http.Request) any { return f.files })
	reply("moviefile", func(*http.Request) any { return f.files })
	mux.HandleFunc("GET /api/v3/movie/{id}", func(w http.ResponseWriter, r *http.Request) {
		i := slices.IndexFunc(f.titles, func(o obj) bool { return fmt.Sprint(o["id"]) == r.PathValue("id") })
		if i < 0 {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(f.titles[i])
	})
	reply("command", func(*http.Request) any {
		if f.onCommands != nil {
			f.onCommands()
		}
		return append([]obj{}, f.commands...)
	})
	reply("command/{id}", func(*http.Request) any { return obj{"status": map[bool]string{true: "started"}[f.busy]} })
	mux.HandleFunc("POST /api/v3/manualimport", func(w http.ResponseWriter, _ *http.Request) {
		if f.unread {
			http.Error(w, "no such file", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode([]obj{{"rejections": f.against}})
	})
	reply("queue", func(*http.Request) any { return obj{"records": f.queue} })
	reply("history/movie", func(*http.Request) any { return f.history })
	reply("history/series", func(*http.Request) any { return f.history })
	reply("history", func(r *http.Request) any {
		out := []obj{}
		for _, h := range slices.Concat(f.history, f.others) {
			if h["downloadId"] == r.URL.Query().Get("downloadId") { // it minds the case
				out = append(out, h)
			}
		}
		return obj{"totalRecords": len(out), "records": out}
	})
	reply("delayprofile", func(*http.Request) any { return append([]obj{}, f.delays...) })
	reply("releaseprofile", func(*http.Request) any { return append([]obj{}, f.terms...) })
	reply("blocklist", func(*http.Request) any { return obj{"records": f.blocked} })
	reply("qualitydefinition", func(*http.Request) any {
		return []obj{{"quality": obj{"id": 3}, "minSize": 1, "maxSize": 100}, {"quality": obj{"id": 7}}}
	})
	reply("qualityprofile", func(*http.Request) any {
		return []obj{{"id": 1, "name": "other"}, {"id": 2, "name": "default", "cutoff": 3, "cutoffFormatScore": 150, "formatItems": append(slices.Clone(f.extra), obj{"format": 5, "score": 100}, obj{"format": 6, "score": 60}, obj{"format": 7, "score": 10}), "items": []obj{
			{"allowed": true, "quality": obj{"id": 7}},
			{"allowed": false, "quality": obj{"id": 1}},
			{"allowed": true, "items": []obj{{"allowed": true, "quality": obj{"id": 3}}}},
		}}}
	})
	reply("customformat", func(*http.Request) any { return append([]obj{}, f.formats...) })
	reply("rootfolder", func(*http.Request) any {
		out := []obj{}
		for _, path := range f.roots {
			out = append(out, obj{"path": path, "freeSpace": f.free, "accessible": f.mounted})
		}
		if len(out) == 0 {
			return []obj{{"path": "/tv", "freeSpace": f.free}}
		}
		return out
	})
	reply("config/mediamanagement", func(*http.Request) any {
		return obj{"id": 1, "copyUsingHardlinks": !f.copies, "deleteEmptyFolders": f.sweeps, "enableMediaInfo": !f.blind, "recycleBin": "/bin"}
	})
	mux.HandleFunc("PUT /api/v3/config/mediamanagement/1", func(_ http.ResponseWriter, r *http.Request) {
		var body obj
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["recycleBin"] != "/bin" {
			t.Errorf("lost the other settings: %v", body)
		}
		f.copies, f.sweeps = body["copyUsingHardlinks"] != true, body["deleteEmptyFolders"] == true
	})
	for _, kind := range []string{"moviefile", "episodefile"} {
		mux.HandleFunc("PUT /api/v3/"+kind+"/bulk", func(_ http.ResponseWriter, r *http.Request) {
			var body []obj
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.labels = append(f.labels, body...)
		})
	}
	reply("tag", func(*http.Request) any {
		if f.noTag {
			return []obj{}
		}
		return append([]obj{{"id": 7, "label": "stream"}}, f.tags...)
	})
	reply("downloadclient", func(*http.Request) any { return append([]obj{}, f.clients...) })
	reply("filesystem", func(r *http.Request) any {
		return obj{"directories": append([]obj{}, f.folders[strings.TrimRight(r.URL.Query().Get("path"), "/")]...)}
	})
	mux.HandleFunc("GET /api/v3/mediacover/{id}/poster-250.jpg", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "key" || r.PathValue("id") != "1" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("poster"))
	})
	mux.HandleFunc("GET /api/v3/release", func(w http.ResponseWriter, r *http.Request) {
		asked.Lock()
		f.searches = append(f.searches, r.URL.RawQuery)
		asked.Unlock()
		if f.onSearch != nil {
			f.onSearch()
		}
		q := r.URL.Query()
		out := f.single["movie"]
		switch {
		case q.Has("seasonNumber"):
			if f.slow {
				<-r.Context().Done()
				return
			}
			out = f.season
			if f.seasons != nil {
				out = f.seasons[q.Get("seasonNumber")]
			}
		case q.Has("episodeId"):
			out = f.single[q.Get("episodeId")]
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/api/v3/", func(w http.ResponseWriter, r *http.Request) {
		var body obj
		_ = json.NewDecoder(r.Body).Decode(&body)
		path := strings.TrimPrefix(r.URL.Path, "/api/v3/")
		if path == "release" {
			guid, _ := body["guid"].(string)
			f.grabs = append(f.grabs, guid)
			f.wanted = append(f.wanted, body["episodeIds"])
			if f.onSend != nil {
				f.onSend(body)
			}
			if f.refuse[guid] {
				w.WriteHeader(http.StatusConflict)
			} else if f.onGrab != nil {
				f.onGrab(guid)
			}
			return
		}
		what, _, _ := strings.Cut(path, "/")
		if r.Method == http.MethodDelete && (what == "queue" || what == "moviefile" || what == "episodefile") {
			f.writes, f.bodies = append(f.writes, "DELETE "+path+"?"+r.URL.RawQuery), append(f.bodies, nil)
			if f.onDelete != nil {
				f.onDelete()
			}
			if f.onClear != nil {
				f.onClear(strings.TrimPrefix(path, "queue/"))
			}
			return
		}
		if r.Method == http.MethodDelete && r.URL.Query().Get("deleteFiles") != "false" && !f.mayErase {
			t.Errorf("%s would delete files", r.URL)
		}
		if r.Method == http.MethodDelete {
			_, id, _ := strings.Cut(path, "/")
			f.titles = slices.DeleteFunc(slices.Clone(f.titles), func(o obj) bool { return fmt.Sprint(o["id"]) == id })
		}
		if f.adds && r.Method == http.MethodPost && (path == "movie" || path == "series") {
			body["id"] = 7 + f.added
			f.added++
			if f.onAdd != nil {
				f.onAdd(body)
			}
			f.titles = append(slices.Clone(f.titles), body)
		}
		if ids, _ := cmp.Or(body["movieIds"], body["seriesIds"]).([]any); f.adds && body["applyTags"] != nil && len(ids) == 1 {
			f.retag(fmt.Sprint(ids[0]), body["applyTags"] == "add", body["tags"])
		}
		if ids, _ := body["episodeIds"].([]any); path == "episode/monitor" {
			f.monitor(ids, body["monitored"] == true)
		}
		f.writes = append(f.writes, r.Method+" "+path)
		f.bodies = append(f.bodies, body)
		if f.onWrite != nil {
			f.onWrite(path, body)
		}
		if files, _ := body["files"].([]any); body["name"] == "ManualImport" && f.onImport != nil {
			for _, one := range files {
				file, _ := one.(obj)
				f.onImport(file)
			}
		}
		_, _ = w.Write([]byte(`{"id": 7}`))
	})
	f.writing = &sync.Mutex{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.broken[r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v3/")] {
			http.Error(w, "restarting", http.StatusServiceUnavailable)
			return
		}
		if f.flaky != nil && r.Method != http.MethodGet && !strings.HasSuffix(r.URL.Path, "/manualimport") {
			f.writing.Lock()
			defer f.writing.Unlock()
			before, after := f.flaky()
			if after {
				mux.ServeHTTP(httptest.NewRecorder(), r)
			}
			if before || after {
				http.Error(w, "restarting", http.StatusServiceUnavailable)
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// retag adds tags to a title, or removes them.
func (f *fakeArr) retag(id string, add bool, change any) {
	list := func(v any) (out []int) {
		b, _ := json.Marshal(v)
		_ = json.Unmarshal(b, &out)
		return out
	}
	for _, o := range f.titles {
		if fmt.Sprint(o["id"]) != id {
			continue
		}
		tags := slices.DeleteFunc(list(o["tags"]), func(t int) bool { return slices.Contains(list(change), t) })
		if add {
			tags = append(tags, list(change)...)
		}
		o["tags"] = tags
	}
}

// servePlex serves a watchlist whose rating keys are "m<tmdb>" for movies and "s<tvdb>" for
// shows. An ID of 0 is one that Plex doesn't know.
func servePlex(t *testing.T, keys ...string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key, ok := strings.CutPrefix(r.URL.Path, "/library/metadata/"); ok {
			scheme := map[byte]string{'m': "tmdb://", 's': "tvdb://"}[key[0]]
			guids := []obj{{"id": "imdb://tt1"}}
			if key[1:] != "0" {
				guids = append(guids, obj{"id": scheme + key[1:]})
			}
			_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Metadata": []obj{{"guid": "plex://movie/" + key, "Guid": guids}}}})
			return
		}
		if r.URL.Path == "/library/search" {
			// The first of each has the name and not the ID.
			kind, found := plex.Movie, []string{"m99", "m2"}
			if r.URL.Query().Get("searchTypes") == "tv" {
				kind, found = plex.Show, []string{"s0", "s2"}
			}
			results := []obj{}
			for _, k := range found {
				results = append(results, obj{"Metadata": obj{"ratingKey": k, "guid": "plex://movie/" + k, "title": r.URL.Query().Get("query"), "type": kind}})
			}
			_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"SearchResults": []obj{{"id": "external", "SearchResult": results}}}})
			return
		}
		if r.Method == http.MethodPut && r.URL.Path == "/actions/addToWatchlist" {
			keys = append(keys, r.URL.Query().Get("ratingKey"))
			return
		}
		if r.Method == http.MethodPut && r.URL.Path == "/actions/removeFromWatchlist" {
			keys = slices.DeleteFunc(keys, func(k string) bool { return k == r.URL.Query().Get("ratingKey") })
			return
		}
		start, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Start"))
		items := []obj{}
		for _, k := range keys[start:] {
			items = append(items, obj{"ratingKey": k, "guid": "plex://movie/" + k, "title": k, "type": map[byte]string{'m': plex.Movie, 's': plex.Show}[k[0]]})
		}
		_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"totalSize": len(keys), "Metadata": items}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

type harness struct {
	*Supervisor
	radarr, sonarr *fakeArr
	clock          time.Time
	dir            string // of the database
}

var testNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

// newHarness returns a live supervisor in stream mode; change adjusts its config.
func newHarness(t *testing.T, radarr, sonarr *fakeArr, watchlist []string, change func(*config.Config)) *harness {
	t.Helper()
	cfg := config.Default()
	cfg.DryRun = false
	cfg.Watchlist = config.Watchlist{Mode: config.Stream, Tag: "stream", Follow: config.FollowOff}
	cfg.Stream.Ahead = 0
	cfg.Releases.SearchGap = 0
	for _, a := range []struct {
		fake *fakeArr
		cfg  *config.Arr
	}{{radarr, &cfg.Radarr}, {sonarr, &cfg.Sonarr}} {
		if a.fake != nil {
			*a.cfg = config.Arr{URL: a.fake.serve(t), APIKey: "key", QualityProfile: "default"}
		}
	}
	if change != nil {
		change(&cfg)
	}
	if f, ok := fakeClients.Load(cfg.Torrent.URL); ok {
		client, _ := f.(*fakeTorrents)
		client.apps = slices.DeleteFunc([]*fakeArr{radarr, sonarr}, func(a *fakeArr) bool { return a == nil })
	}
	dir := t.TempDir()
	st, err := store.Open(context.Background(), dir, "synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := &harness{radarr: radarr, sonarr: sonarr, clock: testNow, dir: dir}
	h.Supervisor = New(cfg, plex.New(servePlex(t, watchlist...), "token"), st, slog.New(slog.DiscardHandler))
	if sonarr != nil && sonarr.slow {
		h.Supervisor.sonarr.SearchTimeout = 200 * time.Millisecond
	}
	h.now = func() time.Time { return h.clock }
	h.sleep = noSleep
	return h
}

func (h *harness) pass(t *testing.T) {
	t.Helper()
	if err := h.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func movie(id int, extra obj) obj {
	return with(obj{"id": id, "tmdbId": id, "title": "M", "tags": []int{7}, "isAvailable": true}, extra)
}

func series(id int, extra obj) obj {
	return with(obj{"id": id, "tvdbId": id, "title": "S", "tags": []int{7}}, extra)
}

func episode(id int, extra obj) obj {
	return with(obj{"id": id, "seasonNumber": 1, "episodeNumber": id, "airDateUtc": "2020-01-01T00:00:00Z"}, extra)
}

func release(guid string, seeders any, episodes ...int) obj {
	mapped := []obj{}
	for _, e := range episodes {
		mapped = append(mapped, obj{"id": e})
	}
	return obj{"guid": guid, "indexerId": 1, "title": guid, "seeders": seeders, "approved": true, "mappedEpisodeInfo": mapped}
}

func pack(guid string, seeders any, episodes ...int) obj {
	return with(release(guid, seeders, episodes...), obj{"fullSeason": true})
}

// seriesPack is turned down the way Sonarr does it, with any other reasons it has.
func seriesPack(guid string, seeders any, episodes []int, reasons ...string) obj {
	why := append([]string{"Multi-season release, not grabbed automatically. Grab it from interactive search to import all seasons"}, reasons...)
	return with(pack(guid, seeders, episodes...), obj{"approved": false, "rejections": why})
}

func with(o, extra obj) obj {
	for k, v := range extra {
		o[k] = v
	}
	return o
}
