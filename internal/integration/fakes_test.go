package integration

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The info hashes of the releases that should win.
const (
	episode1   = "abcdef0000000000000000000000000000000003"
	episode2   = "abcdef0000000000000000000000000000000004"
	movieWeb   = "abcdef0000000000000000000000000000000006"
	wholeShow  = "abcdef0000000000000000000000000000000007"
	collection = "abcdef0000000000000000000000000000000010"
	wrongPack  = "abcdef0000000000000000000000000000000011"
)

const caps = `<caps><server/><limits max="100" default="100"/><searching><search available="yes" supportedParams="q"/>` +
	`<tv-search available="yes" supportedParams="q,season,ep"/><movie-search available="yes" supportedParams="q"/></searching>` +
	`<categories><category id="5000" name="TV"><subcat id="5040" name="HD"/></category>` +
	`<category id="2000" name="Movies"><subcat id="2040" name="HD"/></category></categories></caps>`

// fakes stands in for Plex, an indexer and qBittorrent, on one address.
type fakes struct {
	nine map[int]time.Time // when the episodes of the finished show were watched, by their IDs in Sonarr, or nil when Plex lacks it
	url  string

	mu         sync.Mutex
	password   string // of the torrent client, or "" for none
	watchlist  []string
	findable   []string // the keys of what Plex finds, whatever it's asked
	libraries  []any
	lists      bool // whether the libraries show the videos in their folders
	categories map[string]map[string]string
	grabs      []string
	torrents   []map[string]any // what qBittorrent has
	films      string           // the title of a collection that the indexer has as well
	pack       string           // the title of the only pack that it has, if not the usual ones
	packHash   string
	quiet      bool             // the indexer doesn't say the hashes, which are only in what it links to
	files      []map[string]any // of the torrent
	folder     string           // where those are
	dropped    []string         // the hashes of the torrents deleted from it
	known      map[string]bool  // the hashes that were ever added, as others aren't there yet
	many       map[string]*torrent
	results    func(query url.Values) string // what the indexer finds, if not the usual

	streams string          // the folder that it streams from, for a client that downloads all else
	told    map[string]bool // what was moved there, by hash
}

// torrent is one of many that the client gets when they're added, by hash.
type torrent struct {
	name     string
	folder   string // that its own is in
	files    []map[string]any
	category string
	added    bool
	to       string // the folder that it's being moved to
	since    time.Time
}

// downloads is how long a torrent takes that nobody has streamed.
const downloads = 15 * time.Second

// eachClient runs a test with a client that streams what it gets, and with one that has to be told to, by moving it
// to a folder. Both are the only client of the apps, and have no tag.
func eachClient(t *testing.T, test func(t *testing.T, streams string)) {
	t.Helper()
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	t.Run("streams by itself", func(t *testing.T) { test(t, "") })
	t.Run("streams when told", func(t *testing.T) { test(t, t.TempDir()) })
}

// wasTold checks that a client that waits for it was told to stream each of these, or none.
func (f *fakes) wasTold(t *testing.T, want bool, hashes ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range hashes {
		if f.streams != "" && f.told[h] != want {
			t.Errorf("%s was told to be streamed: %t", h, !want)
		}
	}
}

// offer has a torrent with those files ready for when it's added. done is how far it then is.
func (f *fakes) offer(t *testing.T, hash, name, folder string, video []byte, done float64, files ...string) {
	t.Helper()
	x := &torrent{name: name, folder: folder}
	for i, file := range files {
		path := filepath.Join(folder, name, file)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, video, 0o600)); err != nil {
			t.Fatal(err)
		}
		x.files = append(x.files, map[string]any{"index": i, "name": name + "/" + file, "size": len(video), "progress": done, "priority": 1})
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.many == nil {
		f.many = map[string]*torrent{}
	}
	f.many[hash] = x
}

// finish has one of many arrive.
func (f *fakes) finish(hash string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, file := range f.many[hash].files {
		file["progress"] = 1.0
	}
}

// lacks takes files out of one of many, before it's added.
func (f *fakes) lacks(t *testing.T, hash string, files ...int) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	x := f.many[hash]
	for _, i := range slices.Backward(files) {
		if err := os.Remove(filepath.Join(x.folder, x.files[i]["name"].(string))); err != nil {
			t.Fatal(err)
		}
		x.files = slices.Delete(x.files, i, i+1)
	}
	for i := range x.files {
		x.files[i]["index"] = i
	}
}

// forget has the client lose all of its torrents.
func (f *fakes) forget() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.many {
		x.added = false
	}
}

// has lists which of many the client has.
func (f *fakes) has() (out []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for hash, x := range f.many {
		if x.added {
			out = append(out, hash)
		}
	}
	slices.Sort(out)
	return out
}

// info is what the client says of a torrent. One that waits to be told what to stream downloads the rest.
func (f *fakes) info(x *torrent, hash string) map[string]any {
	most := 1.0
	if f.streams != "" && !f.told[hash] {
		most = min(1, time.Since(x.since).Seconds()/downloads.Seconds())
	}
	size, got := 0.0, 0.0
	for _, f := range x.files {
		n, _ := f["size"].(int)
		p, _ := f["progress"].(float64)
		p = min(p, most)
		if f["priority"] != 0 {
			size, got = size+float64(n), got+float64(n)*p
		}
	}
	state := "downloading"
	if got == size {
		state = "stalledUP"
	}
	if x.to != "" {
		state = "moving"
	}
	content := filepath.Join(x.folder, x.name)
	if len(x.files) == 1 { // as qBittorrent does, also with a folder around it
		content = filepath.Join(x.folder, x.files[0]["name"].(string))
	}
	return map[string]any{
		"hash": hash, "name": x.name, "category": x.category, "state": state, "size": size, "progress": got / max(size, 1), "eta": 60,
		"save_path": x.folder, "content_path": content, "ratio": 0, "seeding_time": 0,
	}
}

// finishTorrent leaves qBittorrent with one torrent that is done.
func (f *fakes) finishTorrent(name, hash, category, folder string) {
	f.setTorrent(name, hash, category)
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, v := range map[string]any{"state": "uploading", "progress": 1.0, "eta": 0, "save_path": folder, "content_path": filepath.Join(folder, name)} {
		f.torrents[0][k] = v
	}
}

// setFiles has qBittorrent know the files of its torrent, which are in folder.
func (f *fakes) setFiles(t *testing.T, folder string, video []byte, names ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.folder, f.files = folder, nil
	for i, name := range names {
		path := filepath.Join(folder, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, video, 0o600)); err != nil {
			t.Fatal(err)
		}
		f.files = append(f.files, map[string]any{"index": i, "name": name, "size": len(video), "progress": 1, "priority": 1})
	}
}

// setTorrent leaves qBittorrent with one stalled torrent.
func (f *fakes) setTorrent(name, hash, category string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.torrents = []map[string]any{{
		"hash": hash, "name": name, "category": category, "state": "stalledDL", "size": 1000, "progress": 0.4, "eta": 8640000,
		"save_path": "/tmp", "content_path": "/tmp/" + name, "ratio": 0, "seeding_time": 0,
	}}
}

func (f *fakes) setWatchlist(keys ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watchlist = keys
}

func (f *fakes) addLibrary(title, kind, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.libraries = append(f.libraries, map[string]any{"key": strconv.Itoa(len(f.libraries) + 1), "title": title, "type": kind, "Location": []any{map[string]string{"path": path}}})
}

// takeGrabs returns the hashes of the torrents added since the last call.
func (f *fakes) takeGrabs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.grabs
	f.grabs = nil
	return out
}

func result(title string, seeders int, id string, category int) string {
	magnet := "magnet:?xt=urn:btih:" + id + "&amp;dn=x"
	attr := func(name string, value any) string {
		return fmt.Sprintf(`<torznab:attr name="%s" value="%v"/>`, name, value)
	}
	return fmt.Sprintf(`<item><title>%s</title><guid>%s</guid><pubDate>Mon, 01 Dec 2025 10:00:00 +0000</pubDate><size>1500000000</size><link>%s</link>`+
		`<enclosure url="%s" length="1500000000" type="application/x-bittorrent"/>`, title, id, magnet, magnet) +
		attr("category", category) + attr("seeders", seeders) + attr("peers", seeders+1) + attr("infohash", id) + `</item>`
}

// hash has letters, as the apps write those as capitals and a torrent client doesn't.
func hash(n int) string { return fmt.Sprintf("abcdef%034x", n) }

func startFakes(t *testing.T) *fakes {
	t.Helper()
	f := &fakes{told: map[string]bool{}, categories: map[string]map[string]string{}, known: map[string]bool{}}
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

	mux.HandleFunc("GET /library/sections/watchlist/all", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		items := []map[string]string{}
		for _, k := range f.watchlist {
			items = append(items, map[string]string{"ratingKey": k, "title": k, "type": map[byte]string{'m': "movie", 's': "show"}[k[0]]})
		}
		write(w, map[string]any{"MediaContainer": map[string]any{"totalSize": len(items), "Metadata": items}})
	})
	mux.HandleFunc("PUT /actions/removeFromWatchlist", func(_ http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.watchlist = slices.DeleteFunc(slices.Clone(f.watchlist), func(k string) bool { return k == r.URL.Query().Get("ratingKey") })
	})
	mux.HandleFunc("GET /library/sections/{key}/all", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		items := []any{}
		for _, one := range f.libraries {
			l := one.(map[string]any)
			if !f.lists || l["key"] != r.PathValue("key") {
				continue
			}
			at := l["Location"].([]any)[0].(map[string]string)["path"]
			_ = filepath.WalkDir(at, func(p string, _ os.DirEntry, _ error) error {
				if strings.HasSuffix(p, ".mkv") {
					items = append(items, map[string]any{"ratingKey": hex.EncodeToString([]byte(p)), "Media": []any{map[string]any{"id": 1, "Part": []any{map[string]string{"file": p}}}}})
				}
				return nil
			})
		}
		if f.nine != nil {
			items = append(items, map[string]any{
				"ratingKey": "nine", "Guid": []any{map[string]string{"id": fmt.Sprintf("tvdb://%d", finishedShow)}}, "leafCount": 9, "viewedLeafCount": len(f.nine), "lastViewedAt": time.Now().Unix(),
			})
		}
		write(w, map[string]any{"MediaContainer": map[string]any{"totalSize": len(items), "Metadata": items}})
	})
	mux.HandleFunc("GET /library/metadata/nine/allLeaves", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		items := []any{}
		for i := range 9 {
			e := map[string]any{"ratingKey": strconv.Itoa(11 + i), "parentIndex": i/3 + 1, "index": i%3 + 1}
			if at, ok := f.nine[11+i]; ok {
				e["viewCount"], e["lastViewedAt"] = 1, at.Unix()
			}
			items = append(items, e)
		}
		write(w, map[string]any{"MediaContainer": map[string]any{"Metadata": items}})
	})
	for path, watched := range map[string]bool{"GET /:/scrobble": true, "GET /:/unscrobble": false} {
		mux.HandleFunc(path, func(_ http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			defer f.mu.Unlock()
			id, _ := strconv.Atoi(r.URL.Query().Get("key"))
			if delete(f.nine, id); watched {
				f.nine[id] = time.Now()
			}
		})
	}
	mux.HandleFunc("DELETE /library/metadata/{key}", func(w http.ResponseWriter, r *http.Request) {
		p, err := hex.DecodeString(r.PathValue("key"))
		if err == nil {
			err = os.Remove(string(p))
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("GET /status/sessions", func(w http.ResponseWriter, _ *http.Request) {
		write(w, map[string]any{"MediaContainer": map[string]any{"size": 0}})
	})
	mux.HandleFunc("GET /library/sections/{key}/refresh", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /status/sessions/history/all", func(w http.ResponseWriter, _ *http.Request) {
		write(w, map[string]any{"MediaContainer": map[string]any{"totalSize": 0}})
	})
	mux.HandleFunc("GET /library/sections", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		write(w, map[string]any{"MediaContainer": map[string]any{"Directory": f.libraries}})
	})
	for _, path := range []string{"GET /library/sections/{key}/prefs", "GET /:/prefs"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			write(w, map[string]any{"MediaContainer": map[string]any{}})
		})
	}
	mux.HandleFunc("GET /library/metadata/{key}", func(w http.ResponseWriter, r *http.Request) {
		k := r.PathValue("key")
		id := map[byte]string{'m': "tmdb://", 's': "tvdb://"}[k[0]] + k[1:]
		write(w, map[string]any{"MediaContainer": map[string]any{"Metadata": []any{map[string]any{"Guid": []any{map[string]string{"id": id}}}}}})
	})

	mux.HandleFunc("GET /library/search", func(w http.ResponseWriter, r *http.Request) {
		kind, letter := "movie", "m"
		if r.URL.Query().Get("searchTypes") == "tv" {
			kind, letter = "show", "s"
		}
		found := []any{}
		for _, k := range f.findable {
			if strings.HasPrefix(k, letter) {
				found = append(found, map[string]any{"Metadata": map[string]string{"ratingKey": k, "guid": "plex://" + kind + "/" + k, "title": k, "type": kind}})
			}
		}
		write(w, map[string]any{"MediaContainer": map[string]any{"SearchResults": []any{map[string]any{"id": "external", "SearchResult": found}}}})
	})
	mux.HandleFunc("PUT /actions/{do}", func(_ http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		key := r.URL.Query().Get("ratingKey")
		f.watchlist = slices.DeleteFunc(slices.Clone(f.watchlist), func(k string) bool { return k == key })
		if r.PathValue("do") == "addToWatchlist" {
			f.watchlist = append(f.watchlist, key)
		}
	})
	mux.HandleFunc("GET /link", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "magnet:?xt=urn:btih:"+r.URL.Query().Get("id")+"&dn=x")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("GET /api", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		if q.Get("t") == "caps" {
			_, _ = w.Write([]byte(caps))
			return
		}
		results := result("Test Show S01 1080p BluRay x265-GRP", 2, hash(1), 5040) +
			result("Test Show S01E01 1080p BluRay x265-GRP", 3, hash(2), 5040) +
			result("Test Show S01E01 1080p WEB-DL x264-POP", 80, episode1, 5040) +
			result("Test Show S01E02 1080p WEB-DL x264-POP", 90, episode2, 5040)
		if strings.Contains(q.Get("q"), "Finished") {
			// Only shared as a whole, but for a season that hardly anyone has.
			// Small enough for Sonarr's own search, which has size limits for such short episodes.
			results = strings.ReplaceAll(result("Finished Show S01 1080p WEB-DL x265-GRP", 1, hash(8), 5040), "1500000000", "300000000") +
				result(wholeShowName, 40, wholeShow, 5040) +
				result("Finished Show S01-S03 CAM x264-BAD", 400, hash(9), 5040)
		}
		f.mu.Lock()
		if f.pack != "" {
			results = result(f.pack, 60, f.packHash, 5040)
		}
		if f.quiet {
			results = strings.ReplaceAll(results, `name="infohash"`, `name="nothing"`)
			results = strings.ReplaceAll(results, "magnet:?xt=urn:btih:", f.url+"/link?id=")
		}
		f.mu.Unlock()
		if strings.Contains(q.Get("cat"), "2040") {
			results = result("Test Movie 2020 1080p BluRay x265-GRP", 2, hash(5), 2040) +
				result("Test Movie 2020 1080p WEB-DL x264-POP", 70, movieWeb, 2040)
			f.mu.Lock()
			if f.films != "" {
				results = result(f.films, 60, collection, 2040)
			}
			f.mu.Unlock()
		}
		if f.results != nil {
			results = f.results(q)
		}
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss xmlns:torznab="http://torznab.com/schemas/2015/feed" version="2.0"><channel>%s</channel></rss>`, results)
	})

	text := func(path, body string) {
		mux.HandleFunc("/api/v2/"+path, func(w http.ResponseWriter, _ *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "x", Path: "/"})
			_, _ = w.Write([]byte(body))
		})
	}
	text("auth/login", "Ok.")
	text("app/version", "v5.1.0")
	text("app/webapiVersion", "2.11.4")
	text("app/preferences", `{"dht": true, "save_path": "/tmp"}`)
	mux.HandleFunc("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := []map[string]any{}
		for _, x := range f.torrents {
			if f.known[x["hash"].(string)] {
				out = append(out, x)
			}
		}
		for hash, x := range f.many {
			if want := r.FormValue("category"); x.added && (want == "" || want == x.category) {
				out = append(out, f.info(x, hash))
				if x.to != "" { // so it has by the next time
					if err := errors.Join(os.MkdirAll(x.to, 0o755), os.Rename(filepath.Join(x.folder, x.name), filepath.Join(x.to, x.name))); err != nil {
						t.Error(err)
					}
					x.folder, x.to = x.to, ""
				}
			}
		}
		write(w, out)
	})
	mux.HandleFunc("/api/v2/torrents/files", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if x := f.many[strings.ToLower(r.FormValue("hash"))]; x != nil && x.added {
			write(w, x.files)
			return
		}
		if hash := strings.ToLower(r.FormValue("hash")); len(f.torrents) == 0 || f.torrents[0]["hash"] != hash || !f.known[hash] {
			http.NotFound(w, r)
			return
		}
		write(w, f.files)
	})
	// As some clients do, it takes the files that aren't wanted out of the folder.
	mux.HandleFunc("/api/v2/torrents/filePrio", func(_ http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for id := range strings.SplitSeq(r.FormValue("id"), "|") {
			i, _ := strconv.Atoi(id)
			if x := f.many[strings.ToLower(r.FormValue("hash"))]; x != nil {
				x.files[i]["priority"], _ = strconv.Atoi(r.FormValue("priority"))
				continue
			}
			f.files[i]["priority"], _ = strconv.Atoi(r.FormValue("priority"))
			path := filepath.Join(f.folder, f.files[i]["name"].(string))
			from, to := path, path+".hidden"
			if f.files[i]["priority"] != 0 {
				from, to = to, from
			}
			if err := os.Rename(from, to); err != nil {
				t.Error(err)
			}
		}
	})
	mux.HandleFunc("/api/v2/torrents/setLocation", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if x := f.many[r.FormValue("hashes")]; x != nil && x.folder != r.FormValue("location") {
			if x.to = r.FormValue("location"); f.streams != "" && x.to == f.streams {
				f.told[r.FormValue("hashes")] = true
			}
		}
		_, _ = w.Write([]byte("Ok."))
	})
	mux.HandleFunc("/api/v2/torrents/delete", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if x := f.many[strings.ToLower(r.FormValue("hashes"))]; x != nil {
			if x.added = false; r.FormValue("deleteFiles") == "true" {
				_ = os.RemoveAll(filepath.Join(x.folder, x.name))
			}
		} else {
			f.torrents = nil
		}
		delete(f.known, strings.ToLower(r.FormValue("hashes")))
		f.dropped = append(f.dropped, strings.ToLower(r.FormValue("hashes"))+" "+r.FormValue("deleteFiles"))
		_, _ = w.Write([]byte("Ok."))
	})
	text("", "Ok.")
	mux.HandleFunc("/api/v2/torrents/createCategory", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		name := r.FormValue("category")
		f.categories[name] = map[string]string{"name": name, "savePath": ""}
		_, _ = w.Write([]byte("Ok."))
	})
	mux.HandleFunc("/api/v2/torrents/categories", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		write(w, f.categories)
	})
	mux.HandleFunc("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		magnet, err := url.Parse(r.FormValue("urls"))
		if err != nil {
			t.Errorf("added %q", r.FormValue("urls"))
			return
		}
		hash := strings.ToLower(strings.TrimPrefix(magnet.Query().Get("xt"), "urn:btih:"))
		if x := f.many[hash]; x != nil && x.added { // qBittorrent 5 says this, and 4 "Fails."
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.grabs, f.known[hash] = append(f.grabs, hash), true
		if x := f.many[hash]; x != nil {
			x.added, x.category, x.since = true, r.FormValue("category"), time.Now()
			delete(f.told, hash)
		}
		_, _ = w.Write([]byte("Ok."))
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		password := f.password
		f.mu.Unlock()
		if password == "" || !strings.HasPrefix(r.URL.Path, "/api/v2/") {
			mux.ServeHTTP(w, r)
			return
		}
		in, err := r.Cookie("SID")
		switch {
		case r.URL.Path == "/api/v2/auth/login" && r.FormValue("password") == password:
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: password, Path: "/"})
			_, _ = w.Write([]byte("Ok."))
		case r.URL.Path == "/api/v2/auth/login":
			_, _ = w.Write([]byte("Fails."))
		case err != nil || in.Value != password:
			w.WriteHeader(http.StatusForbidden)
		default:
			mux.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}
