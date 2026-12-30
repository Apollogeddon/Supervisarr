package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// disked is a fake app with a disk, of which it only knows what is in a title's own folder, as the real ones.
type disked struct {
	t *testing.T
	*living
	kept    *fakeTorrents // the client of the downloads, or the same as client
	disk    map[string]onFile
	records map[string]int // the ID of each file that it knows, by its path
	last    int
	film    bool
	checks  func(deleted string)
	about   obj // more about every file, as its app has it
	size    int // of what it imports
}

type onFile struct {
	ids  []int
	hash string // that it came from
	size int
}

const (
	keptIn   = "/kept/"
	streamIn = "/streams/"
)

// newDisked returns one with a title that its app looks after, with those files from the hashes that they map to.
func newDisked(t *testing.T, film, apart bool, episodes map[int]string, change func(*config.Config)) *disked {
	t.Helper()
	d := &disked{t: t, disk: map[string]onFile{}, records: map[string]int{}, film: film, kept: &fakeTorrents{more: map[string][]obj{}}}
	more := obj{"tags": []int{}, "monitored": true, "path": keptIn + "Signal Hill", "qualityProfileId": 1, "tmdbId": 2, "tvdbId": 2, "title": "Signal Hill"}
	d.living = livingWith(t, film, true, map[int]string{}, more, func(_ *living, c *config.Config) {
		keeping(t, func(c *config.Config) {
			c.Radarr.RootFolder, c.Sonarr.RootFolder = streamIn, streamIn
			c.Libraries.Permanent = []config.Library{{Name: "Films", Type: config.Movies}, {Name: "Series", Type: config.Shows}}
			c.Stream.Ahead = 0
		})(c)
		if change != nil {
			change(c)
		}
	})
	if !apart {
		d.kept = d.client
	}
	d.kept.apps = []*fakeArr{d.fakeArr}
	d.roots, d.adds = []string{streamIn, keptIn, "/films", "/cartoons", "/series"}, true
	d.plex = plex.New(servePlex(t), "token")
	d.clock = testNow.Add(-240 * time.Hour)
	for _, id := range slices.Sorted(maps.Keys(episodes)) {
		hash := episodes[id]
		if id != 0 {
			d.episodes = append(d.episodes, obj{"id": id, "seasonNumber": id / 100, "episodeNumber": id % 100, "monitored": true, "airDateUtc": "2020-01-01T00:00:00Z"})
		}
		if hash == "" {
			continue
		}
		d.past("grabbed", "Old "+hash, hash, id, "")
		d.past("downloadFolderImported", "Old "+hash, hash, id, fmt.Sprintf("/dl/%s/%d.mkv", hash, id))
		d.disk[fmt.Sprintf("%sSignal Hill/%d.mkv", keptIn, id)] = onFile{[]int{id}, hash, 1000}
		d.kept.more[hash] = lists(1, "Old "+hash+"/x.mkv")
	}
	d.disk[streamIn+"Another/x.mkv"] = onFile{} // or the folder would be empty, which counts as missing
	d.scan()
	d.clock = testNow
	d.onWrite = func(p string, body obj) {
		if root, ok := body["rootFolderPath"].(string); ok {
			d.titles[0]["path"] = path.Join(root, path.Base(fmt.Sprint(d.titles[0]["path"])))
		}
		for _, key := range []string{"monitored", "qualityProfileId"} {
			if v, ok := body[key]; ok && strings.HasSuffix(p, "editor") {
				d.titles[0][key] = v
			}
		}
		if name := fmt.Sprint(body["name"]); strings.HasPrefix(name, "Rescan") {
			d.scan()
		}
	}
	d.onImport = func(f obj) {
		hash, ids := fmt.Sprint(f["downloadId"]), []any{0.0}
		if !film {
			ids, _ = f["episodeIds"].([]any)
		}
		var has []int
		for _, one := range ids {
			n, _ := one.(float64)
			has = append(has, int(n))
			d.past("downloadFolderImported", "New", hash, int(n), fmt.Sprint(f["path"]))
		}
		for p := range d.records {
			if slices.ContainsFunc(d.disk[p].ids, func(id int) bool { return slices.Contains(has, id) }) {
				if !strings.HasPrefix(p, d.folder()+"/") {
					delete(d.records, p) // it only looks for the old file in the title's folder
					continue
				}
				d.erase(p)
			}
		}
		d.disk[path.Join(d.folder(), path.Base(fmt.Sprint(f["path"])))] = onFile{has, strings.ToLower(hash), max(d.size, 1)}
		d.scan()
	}
	clears := d.onClear
	d.onClear = func(id string) {
		_, file, ok := strings.Cut(id, "file/")
		if !ok {
			clears(id)
			return
		}
		for p, n := range d.records {
			if fmt.Sprint(n) == file {
				if d.checks != nil {
					d.checks(p)
				}
				d.erase(p)
			}
		}
		d.list()
	}
	return d
}

func (d *disked) folder() string { return fmt.Sprint(d.titles[0]["path"]) }

func (d *disked) erase(p string) {
	for _, id := range d.disk[p].ids {
		d.past("episodeFileDeleted", "", "", id, "")
	}
	delete(d.disk, p)
	delete(d.records, p)
}

// scan has the app notice what is in the title's folder, unless there's nothing in its root folder.
func (d *disked) scan() {
	root := path.Dir(d.folder()) + "/"
	if !slices.ContainsFunc(slices.Collect(maps.Keys(d.disk)), func(p string) bool { return strings.HasPrefix(p, root) }) {
		return
	}
	d.list()
}

func (d *disked) list() {
	folder := d.folder() + "/"
	for p := range d.records {
		if _, there := d.disk[p]; !there || !strings.HasPrefix(p, folder) {
			delete(d.records, p)
		}
	}
	d.files = nil
	for _, e := range d.episodes {
		e["hasFile"], e["episodeFileId"] = false, 0
	}
	d.titles[0]["hasFile"], d.titles[0]["movieFile"] = false, obj{}
	for _, p := range slices.Sorted(maps.Keys(d.disk)) {
		f := d.disk[p]
		if !strings.HasPrefix(p, folder) {
			continue
		}
		if d.records[p] == 0 {
			d.last++
			d.records[p] = d.last
		}
		id := d.records[p]
		d.files = append(d.files, with(obj{"id": id, "relativePath": strings.TrimPrefix(p, folder), "size": f.size, "dateAdded": d.clock.Format(time.RFC3339)}, d.about))
		d.titles[0]["hasFile"], d.titles[0]["movieFile"] = true, obj{"id": id}
		for _, e := range d.episodes {
			if n, _ := e["id"].(int); slices.Contains(f.ids, n) {
				e["hasFile"], e["episodeFileId"] = true, id
			}
		}
	}
	d.titles[0]["statistics"] = obj{"episodeFileCount": len(d.files), "sizeOnDisk": 1000 * len(d.files)}
}

// holds lists what is on the disk, but for the title that isn't about this.
func (d *disked) holds() string {
	var out []string
	for p, f := range d.disk {
		if !strings.Contains(p, "Another") {
			out = append(out, p+"="+f.hash)
		}
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// finds has the indexers offer one release for all of it.
func (d *disked) finds(guid string, seeders int, extra obj) {
	r := with(obj{"infoHash": guid, "protocol": "torrent", "quality": obj{"quality": obj{"id": 3, "name": "WEBDL-1080p"}}, "rejections": []string{"WEBDL-1080p is not wanted in profile"}}, extra)
	if d.film {
		d.single = map[string][]obj{"movie": {with(release(guid, seeders), r)}}
		d.names[guid] = obj{"title": guid, "movie": obj{"id": 1}}
		return
	}
	var ids []int
	for _, e := range d.episodes {
		id, _ := e["id"].(int)
		ids = append(ids, id)
	}
	d.season = []obj{with(pack(guid, seeders, ids...), r)}
	d.named(ids...)
}

// gets has the release arrive as it's grabbed.
func (d *disked) gets(guid string, progress float64) {
	ids, files := []int{0}, []string{guid + "/" + guid + ".mkv"}
	if !d.film {
		ids, files = nil, nil
		for _, e := range d.episodes {
			id, _ := e["id"].(int)
			ids, files = append(ids, id), append(files, fmt.Sprintf("%s/%d.mkv", guid, id))
		}
	}
	d.sends(guid, progress, ids, files...)
	// The apps pick the client by the tags that the title had when they searched.
	searched := ""
	d.onSearch = func() { searched = fmt.Sprint(d.titles[0]["tags"]) }
	grabbed := d.onGrab
	d.onGrab = func(guid string) {
		if searched != "[7]" {
			d.t.Errorf("%s went to the client for downloads", guid)
		}
		grabbed(guid)
	}
	d.inPack = []obj{{"path": "/dl/" + guid + "/" + guid + ".mkv", "movie": obj{"id": 1}, "size": 5}}
}

func (d *disked) kind() string {
	if d.film {
		return kindFilm
	}
	return kindShow
}

func (d *disked) turnOff(t *testing.T) {
	t.Helper()
	if err := d.KeepOff(t.Context(), d.kind(), 1); err != nil {
		t.Fatal(err)
	}
}

func (d *disked) offOf(t *testing.T) *Off {
	t.Helper()
	off, err := d.offState(t.Context(), d.kind(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return off
}

func (d *disked) watched(t *testing.T) (out []string) {
	t.Helper()
	items, err := d.plex.Watchlist(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range items {
		out = append(out, i.RatingKey)
	}
	return out
}

func (d *disked) isKept(t *testing.T, name string) {
	t.Helper()
	if d.folder() != keptIn+"Signal Hill" || fmt.Sprint(d.titles[0]["tags"]) != "[]" || fmt.Sprint(d.titles[0]["qualityProfileId"]) != "1" || d.titles[0]["monitored"] != true || d.titles[0]["hasFile"] != true {
		t.Errorf("%s: isn't as it was: %v", name, d.titles[0])
	}
	if got := d.watched(t); len(got) != 0 {
		t.Errorf("%s: left %v on the watchlist", name, got)
	}
}

func (d *disked) isStream(t *testing.T, name string) {
	t.Helper()
	if d.folder() != streamIn+"Signal Hill" || fmt.Sprint(d.titles[0]["tags"]) != "[7]" || fmt.Sprint(d.titles[0]["qualityProfileId"]) != "2" || d.titles[0]["monitored"] != false {
		t.Errorf("%s: isn't supervisarr's: %v", name, d.titles[0])
	}
	if got := d.watched(t); len(got) != 1 {
		t.Errorf("%s: the watchlist has %v", name, got)
	}
}

func TestStreamsWhatWasKept(t *testing.T) {
	t.Parallel()
	for _, film := range []bool{true, false} {
		for _, apart := range []bool{true, false} {
			name := fmt.Sprintf("film %t, two clients %t", film, apart)
			had := map[int]string{101: "old", 102: "old", 201: "other"}
			want := "/streams/Signal Hill/101.mkv=new /streams/Signal Hill/102.mkv=new /streams/Signal Hill/201.mkv=new"
			gone := []string{"old", "other"}
			if film {
				had, want, gone = map[int]string{0: "old"}, "/streams/Signal Hill/new.mkv=new", []string{"old"}
			}
			d := newDisked(t, film, apart, had, nil)
			d.finds("new", 50, nil)
			d.gets("new", 0.5)
			d.checks = func(p string) {
				if n := strings.Count(d.holds(), "=new"); strings.HasPrefix(p, keptIn) && n != len(had) {
					t.Errorf("%s: deleted %s with %d streams there", name, p, n)
				}
			}
			before := d.holds()
			d.turnOff(t)
			if off := d.offOf(t); off == nil || off.Step != OffFinding {
				t.Errorf("%s: at %+v", name, off)
			}
			d.goOn(5 * time.Minute)
			if off := d.offOf(t); off == nil || off.Step != OffStreaming || !off.Known || off.Percent != 50 || d.holds() != before {
				t.Errorf("%s: on its way it's at %+v, with %s", name, off, d.holds())
			}
			if err := d.swapNow(t); !errors.Is(err, ErrSwapping) {
				t.Errorf("%s: swapped meanwhile: %v", name, err)
			}
			if err := d.Remove(t.Context(), d.kind(), 1); !errors.Is(err, ErrTurning) || d.holds() != before || len(d.watched(t)) != 1 {
				t.Errorf("%s: removed meanwhile: %v", name, err)
			}
			d.arrives("new")
			d.goOn(10 * time.Minute)
			if d.holds() != want || d.offOf(t) != nil {
				t.Errorf("%s: has %s, at %+v: %q", name, d.holds(), d.offOf(t), d.told(t))
			}
			d.isStream(t, name)
			if apart {
				gone = nil // supervisarr doesn't know that client
			}
			slices.Sort(d.kept.deleted)
			if !slices.Equal(d.kept.deleted, gone) || apart && len(d.client.deleted) != 0 {
				t.Errorf("%s: deleted %v, and %v of the streams", name, d.kept.deleted, d.client.deleted)
			}
			d.pass(t)
			d.goOn(time.Minute)
			if offs, _ := d.store.KeepOffs(t.Context()); len(offs) != 0 || len(d.grabs) != 1 || d.holds() != want {
				t.Errorf("%s: left %+v, grabbed %v", name, offs, d.grabs)
			}
		}
	}
}

// swapNow tries to begin another swap.
func (d *disked) swapNow(t *testing.T) error {
	t.Helper()
	return d.begin(t.Context(), store.Replacing{Kind: d.kind(), ID: 1})
}

func TestKeepsWhatHasNoGoodStream(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		find func(*disked)
		why  string
	}{
		"nothing":       {func(*disked) {}, "No stream of it was found. Try again another day."},
		"few seeders":   {func(d *disked) { d.finds("new", 1, nil) }, "Too few people share the best stream: 1, and your settings ask for 10. Try again another day."},
		"a bad quality": {func(d *disked) { d.finds("new", 50, obj{"quality": obj{"quality": obj{"id": 1, "name": "SDTV"}}}) }, "The best stream was turned down: not one of the qualities you use. Try again another day."},
		"a bad score": {func(d *disked) {
			d.finds("new", 50, obj{"rejections": []string{"Custom Formats [French] have score -9 below Series' profile minimum 0"}})
		}, "The best stream was turned down: marked down by your profile: French. Try again another day."},
		"the wrong kind":  {func(d *disked) { d.finds("new", 50, obj{"quality": obj{"quality": obj{"id": 1, "name": "CAM"}}}) }, whyNoStream},
		"the same as now": {func(d *disked) { d.finds("old", 50, nil) }, whyNoStream},
		"usenet":          {func(d *disked) { d.finds("new", 50, obj{"protocol": "usenet"}) }, whyNoStream},
		"not all of it": {func(d *disked) {
			d.finds("new", 50, nil)
			d.season = []obj{with(pack("new", 50, 101), obj{"infoHash": "new", "quality": obj{"quality": obj{"id": 3}}})}
		}, "No stream has everything you have: 1 of 2 episodes are missing. Try again another day."},
		"not on Plex": {func(d *disked) { d.finds("new", 50, nil); d.titles[0]["tvdbId"] = 3 }, whyNotOnPlex},
	} {
		d := newDisked(t, false, true, map[int]string{101: "old", 102: "old"}, nil)
		tt.find(d)
		before := d.holds()
		d.turnOff(t)
		d.goOn(5 * time.Minute)
		if off := d.offOf(t); off == nil || off.Why != tt.why {
			t.Errorf("%s: says %+v", name, off)
		}
		if d.holds() != before || len(d.grabs) != 0 || len(d.kept.deleted) != 0 || slices.Contains(d.writes, "DELETE episodefile/1") {
			t.Errorf("%s: has %s, grabbed %v", name, d.holds(), d.grabs)
		}
		d.isKept(t, name)
		d.goOn(tellFor + time.Hour)
		if d.offOf(t) != nil {
			t.Errorf("%s: still says %+v", name, d.offOf(t))
		}
	}
}

func TestPutsItBackWhenTheStreamFails(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		film  bool
		fails func(*disked)
	}{
		"it can't be read":  {true, func(d *disked) { d.against = []obj{{"reason": "Sample"}}; d.arrives("new") }},
		"it goes away":      {true, func(d *disked) { d.arrives("new"); delete(d.client.more, "new"); d.queue = nil }},
		"it lacks one":      {false, func(d *disked) { d.arrives("new"); d.client.more["new"] = d.client.more["new"][:1] }},
		"you keep it again": {false, func(d *disked) { _ = d.Keep(context.Background(), kindShow, 1) }},
	} {
		had := map[int]string{101: "old", 102: "old"}
		if tt.film {
			had = map[int]string{0: "old"}
		}
		d := newDisked(t, tt.film, true, had, nil)
		d.finds("new", 50, nil)
		d.gets("new", 0.5)
		before := d.holds()
		d.turnOff(t)
		d.goOn(2 * time.Minute)
		if len(d.grabs) != 1 {
			t.Fatalf("%s: grabbed %v", name, d.grabs)
		}
		tt.fails(d)
		d.goOn(5 * time.Hour)
		if d.holds() != before || len(d.kept.deleted) != 0 {
			t.Errorf("%s: has %s, deleted %v", name, d.holds(), d.kept.deleted)
		}
		d.isKept(t, name)
		off := d.offOf(t)
		if mine := strings.HasPrefix(name, "you"); mine != (off == nil) || !mine && !strings.HasPrefix(off.Why, "The stream didn't work") {
			t.Errorf("%s: says %+v", name, off)
		}
		if d.client.more["new"] != nil {
			t.Errorf("%s: the stream's torrent is still there", name)
		}
	}
}

// An app that is pointed elsewhere forgets which release a file is from, and guesses.
func TestSaysAgainWhatTheFilesAre(t *testing.T) {
	t.Parallel()
	known := obj{"quality": obj{"quality": obj{"id": 7, "name": "Bluray-1080p"}}, "languages": []obj{{"id": 1, "name": "English"}}, "releaseGroup": "Grp"}
	guess := obj{"quality": obj{"quality": obj{"id": 3, "name": "WEBDL-1080p"}}, "languages": []obj{{"id": 1, "name": "English"}}}
	for name, tt := range map[string]struct {
		film  bool
		sweep bool // the user has it on
		fails bool
	}{
		"a film": {film: true}, "a show": {}, "folders deleted anyway": {sweep: true}, "a stream that fails": {fails: true},
	} {
		had := map[int]string{101: "old", 102: "old"}
		if tt.film {
			had = map[int]string{0: "old"}
		}
		d := newDisked(t, tt.film, true, had, nil)
		d.sweeps, d.about = tt.sweep, known
		d.scan()
		d.finds("new", 50, nil)
		d.gets("new", 0.5)
		moved, imported := d.onWrite, d.onImport
		d.onWrite = func(p string, body obj) {
			if body["rootFolderPath"] != nil {
				d.about = guess
			}
			moved(p, body)
		}
		d.onImport = func(f obj) { d.about = known; imported(f) }
		d.checks = func(p string) {
			if strings.HasPrefix(p, keptIn) && !d.sweeps {
				t.Errorf("%s: its folder stays when %s goes", name, p)
			}
		}
		d.turnOff(t)
		d.goOn(2 * time.Minute)
		if tt.fails {
			_ = d.Keep(t.Context(), d.kind(), 1)
		} else {
			d.arrives("new")
		}
		d.goOn(10 * time.Minute)
		if d.offOf(t) != nil || d.sweeps != tt.sweep || len(d.labels) != len(had) {
			t.Errorf("%s: at %+v, deletes folders %t, labels %v", name, d.offOf(t), d.sweeps, d.labels)
		}
		for _, l := range d.labels {
			i := slices.IndexFunc(d.files, func(f obj) bool { return fmt.Sprint(f["id"]) == fmt.Sprint(l["id"]) })
			quality, _ := l["quality"].(obj)
			is, _ := quality["quality"].(obj)
			if i < 0 || is["name"] != "Bluray-1080p" || l["releaseGroup"] != "Grp" || l["sceneName"] == nil {
				t.Errorf("%s: told %v of %v", name, l, d.files)
			}
		}
	}
}

// It stopped while the setting was on, and the title isn't live when it starts again.
func TestPutsTheSettingForFoldersBackAnyway(t *testing.T) {
	t.Parallel()
	d := newDisked(t, false, true, map[int]string{101: "old"}, nil)
	d.finds("new", 50, nil)
	d.turnOff(t)
	offs, err := d.store.KeepOffs(t.Context())
	if err != nil || len(offs) != 1 {
		t.Fatal(offs, err)
	}
	for key, k := range offs {
		k.Sweeping = true
		if err := d.store.SetKeepOff(t.Context(), key, k); err != nil {
			t.Fatal(err)
		}
	}
	d.sweeps, d.cfg.Watchlist.Only = true, []string{"another title"}
	d.Swaps(t.Context())
	if d.sweeps || len(d.grabs) != 0 {
		t.Errorf("deletes folders %t, grabbed %v", d.sweeps, d.grabs)
	}
}

func TestPlexForgetsTheFilesThatWereOnDisk(t *testing.T) {
	t.Parallel()
	gone := func(file string) obj {
		return obj{"deletedAt": 5, "Media": []obj{{"Part": []obj{{"file": file}}}}}
	}
	there := obj{"Media": []obj{{"Part": []obj{{"file": keptIn + "Another/x.mkv"}}}}}
	unseen := []obj{there, {"Media": []obj{{"Part": []obj{{"file": keptIn + "Signal Hill/101.mkv"}}}}}}
	ours := []obj{gone(keptIn + "Signal Hill/101.mkv"), {"Media": []obj{{"deletedAt": 5, "Part": []obj{{"file": keptIn + "Signal Hill/102.mkv"}}}}}, there}
	for name, tt := range map[string]struct {
		trash, later []obj
		empties      int
	}{
		"at once":           {ours, nil, 1},
		"later":             {unseen, ours, 1},
		"never":             {unseen, unseen, 0},
		"by itself":         {unseen, []obj{there}, 0},
		"not listed":        {[]obj{there}, nil, 0},
		"not with another":  {append([]obj{gone(keptIn + "Signal Hill Two/1.mkv")}, ours...), nil, 0},
		"not what it hides": {append([]obj{{"deletedAt": 5}}, ours...), nil, 0},
	} {
		var mu sync.Mutex
		trash, empties, scans := tt.trash, 0, []string{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			out := obj{}
			switch r.Method + " " + r.URL.Path {
			case "GET /library/sections":
				all := []obj{plexLibrary("Kept", "show", keptIn), plexLibrary("Kept Films", "movie", keptIn), plexLibrary("Series", "show", "/series"), plexLibrary("Films", "movie", "/films")}
				for i, l := range all {
					l["key"] = fmt.Sprint(i + 1)
				}
				out["Directory"] = all
			case "GET /library/sections/1/all":
				if r.URL.Query().Get("type") == "4" {
					out["Metadata"] = trash
				}
			case "GET /library/sections/1/refresh":
				scans = append(scans, r.URL.Query().Get("path"))
				return
			case "PUT /library/sections/1/emptyTrash":
				empties++
				return
			default:
				if r.Method != http.MethodGet || strings.HasSuffix(r.URL.Path, "/refresh") {
					t.Errorf("%s: %s %s", name, r.Method, r.URL)
				}
			}
			_ = json.NewEncoder(w).Encode(obj{"MediaContainer": out})
		}))
		t.Cleanup(srv.Close)
		d := newDisked(t, false, true, map[int]string{101: "old", 102: "old"}, func(c *config.Config) { c.Plex.URL = srv.URL })
		d.finds("new", 50, nil)
		d.gets("new", 0.5)
		d.turnOff(t)
		d.goOn(2 * time.Minute)
		d.arrives("new")
		d.goOn(10 * time.Minute)
		d.isStream(t, name)
		if d.offOf(t) != nil {
			t.Errorf("%s: shows %+v", name, d.offOf(t))
		}
		if tt.later != nil {
			mu.Lock()
			if empties != 0 || !slices.Equal(scans, []string{keptIn + "Signal Hill"}) {
				t.Errorf("%s: emptied %d times too early, scanned %v", name, empties, scans)
			}
			trash = tt.later
			mu.Unlock()
		}
		for range 30 {
			d.clock = d.clock.Add(time.Hour)
			d.goOn(time.Minute)
		}
		mu.Lock()
		if empties != tt.empties {
			t.Errorf("%s: emptied %d times, want %d", name, empties, tt.empties)
		}
		mu.Unlock()
		if offs, _ := d.store.KeepOffs(t.Context()); slices.ContainsFunc(slices.Collect(maps.Values(offs)), func(k store.KeepOff) bool { return k.Trash }) {
			t.Errorf("%s: still at %+v", name, offs)
		}
	}
}

// Whatever step it stops at, and whether that was done or not, there is always a copy and it ends the same.
func TestGoesOnAfterARestartHalfway(t *testing.T) {
	t.Parallel()
	const want = "/streams/Signal Hill/101.mkv=new /streams/Signal Hill/102.mkv=new"
	for _, done := range []bool{false, true} {
		for stop := 1; ; stop++ {
			name := fmt.Sprintf("stopped at %d, done %t", stop, done)
			d := newDisked(t, false, false, map[int]string{101: "old", 102: "old"}, nil)
			d.finds("new", 50, nil)
			d.gets("new", 1)
			d.checks = func(p string) {
				if strings.HasPrefix(p, keptIn) && !strings.Contains(d.holds(), want) {
					t.Errorf("%s: deleted %s without a stream", name, p)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			writes := 0
			d.flaky = func() (before, after bool) {
				if writes++; writes < stop {
					return false, false
				}
				if writes == stop && done {
					cancel()
					return false, true
				}
				cancel()
				return true, false
			}
			d.turnOff(t)
			for range 40 {
				d.Swaps(ctx)
				d.writing.Lock() // a write that was given up on may still be going
				if len(d.grabs) == 1 {
					d.arrives("new")
				}
				d.clock = d.clock.Add(15 * time.Second)
				d.writing.Unlock()
			}
			over := ctx.Err() == nil
			cancel()
			// Nothing but the database is left of what it knew.
			d.flaky, d.read, d.streams = nil, map[string]readFiles{}, map[string]*streamHunt{}
			d.arrives("new")
			d.goOn(30 * time.Minute)
			d.arrives("new")
			d.goOn(90 * time.Minute)
			if d.holds() != want || !slices.Equal(d.kept.deleted, []string{"old"}) || d.offOf(t) != nil || d.sweeps {
				t.Errorf("%s: has %s, deleted %v, says %+v: %q", name, d.holds(), d.kept.deleted, d.offOf(t), d.told(t))
			}
			d.isStream(t, name)
			if over {
				if stop < 8 {
					t.Errorf("only %d writes", stop)
				}
				break
			}
		}
	}
}

// Radarr doesn't notice that files are gone while the root folder is empty.
func TestStreamsIntoAnEmptyFolder(t *testing.T) {
	t.Parallel()
	d := newDisked(t, true, false, map[int]string{0: "old"}, nil)
	delete(d.disk, streamIn+"Another/x.mkv")
	d.finds("new", 50, nil)
	d.gets("new", 1)
	d.turnOff(t)
	d.goOn(2 * time.Minute)
	d.arrives("new")
	d.goOn(10 * time.Minute)
	if d.holds() != "/streams/Signal Hill/new.mkv=new" || !slices.Equal(d.kept.deleted, []string{"old"}) {
		t.Errorf("has %s, deleted %v: %q", d.holds(), d.kept.deleted, d.told(t))
	}
}

func TestTurnsKeepOffBeforeAnythingIsDownloaded(t *testing.T) {
	t.Parallel()
	for _, moved := range []bool{false, true} {
		d := newDisked(t, true, true, map[int]string{}, nil)
		d.disk[streamIn+"Signal Hill/s.mkv"] = onFile{[]int{0}, "s", 1}
		d.titles[0]["path"], d.titles[0]["tags"] = streamIn+"Signal Hill", []int{7}
		d.plex = plex.New(servePlex(t, "m2"), "token")
		d.scan()
		ctx := t.Context()
		if err := d.Keep(ctx, kindFilm, 1); err != nil {
			t.Fatal(err)
		}
		if moved {
			if err := d.findLibraries(serverWide(ctx)); err != nil {
				t.Fatal(err)
			}
			d.pass(t)
			if d.folder() == streamIn+"Signal Hill" {
				t.Fatal("it never moved")
			}
		}
		d.turnOff(t)
		d.pass(t)
		d.goOn(5 * time.Minute)
		if d.folder() != streamIn+"Signal Hill" || fmt.Sprint(d.titles[0]["tags"]) != "[7]" || d.titles[0]["hasFile"] != true || d.titles[0]["monitored"] != false && moved {
			t.Errorf("moved %t: %v", moved, d.titles[0])
		}
		if keeps, _ := d.store.Keeps(ctx); len(keeps) != 0 || d.offOf(t) != nil || len(d.grabs) != 0 || d.holds() != "/streams/Signal Hill/s.mkv=s" {
			t.Errorf("moved %t: keeps %v, says %+v, has %s", moved, keeps, d.offOf(t), d.holds())
		}
	}
}

func TestRefusesToTurnKeepOff(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change func(*config.Config)
		begin  func(*disked)
		want   error
	}{
		"in download mode":  {func(c *config.Config) { c.Watchlist.Mode = config.Download }, func(*disked) {}, ErrNoStreams},
		"while it's coming": {nil, func(d *disked) { d.queue = []obj{{"id": 5, "seriesId": 1, "episodeId": 101, "downloadId": "A"}} }, ErrStillComing},
		"with specials":     {nil, func(d *disked) { d.episodes[1]["seasonNumber"] = 0 }, ErrSpecials},
		"while it's swapped": {nil, func(d *disked) {
			_ = d.begin(context.Background(), store.Replacing{Kind: kindShow, ID: 1, Parts: []store.Part{{}}})
		}, ErrSwapping},
		"while it's removed": {nil, func(d *disked) {
			_ = d.store.SetRemoval(context.Background(), d.key(context.Background(), kindShow, 1), store.Removal{Kind: kindShow, ID: 1})
		}, ErrUnknownTitle},
		"of a stream":           {nil, func(d *disked) { d.titles[0]["tags"] = []int{7} }, ErrUnknownTitle},
		"for one not in Radarr": {nil, func(d *disked) { d.titles[0]["id"] = 4 }, ErrUnknownTitle},
	} {
		d := newDisked(t, false, true, map[int]string{101: "old", 102: "old"}, tt.change)
		tt.begin(d)
		if err := d.KeepOff(t.Context(), kindShow, 1); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v", name, err)
		}
		if offs, _ := d.store.KeepOffs(t.Context()); len(offs) != 0 {
			t.Errorf("%s: noted %+v", name, offs)
		}
	}
}

func TestADryRunStreamsNothingAgain(t *testing.T) {
	t.Parallel()
	d := newDisked(t, false, true, map[int]string{101: "old"}, func(c *config.Config) { c.DryRun = true })
	d.finds("new", 50, nil)
	d.turnOff(t)
	d.goOn(5 * time.Minute)
	if len(d.writes) != 0 || len(d.grabs) != 0 || !slices.Equal(d.told(t), []string{"stream again Signal Hill: you turned Keep off"}) {
		t.Errorf("wrote %v, grabbed %v, told %q", d.writes, d.grabs, d.told(t))
	}
}

// The watchlist can be read before the title went on it.
func TestStaysThoughTheWatchlistIsOld(t *testing.T) {
	t.Parallel()
	d := newDisked(t, false, true, map[int]string{101: "old"}, nil)
	d.finds("new", 50, nil)
	d.gets("new", 1)
	d.turnOff(t)
	d.goOn(2 * time.Minute)
	d.arrives("new")
	d.goOn(5 * time.Minute)
	d.isStream(t, "after")
	lib, err := d.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	other := []title{{plex.Item{Title: "Other", Type: plex.Show}, 50}}
	d.remove(t.Context(), other, lib)
	if letGo, err := d.isLetGo(t.Context(), kindShow, 1); err != nil || letGo {
		t.Fatalf("it was let go: %t, %v", letGo, err)
	}
	// Once it has been seen there, leaving it means what it always does.
	d.remove(t.Context(), append(other, title{plex.Item{Title: "Signal Hill", Type: plex.Show}, 2}), lib)
	d.remove(t.Context(), other, lib)
	if letGo, err := d.isLetGo(t.Context(), kindShow, 1); err != nil || !letGo || len(d.titles) != 1 {
		t.Errorf("let go %t, %v; has %v", letGo, err, d.titles)
	}
}

// The torrent that was still to be removed may be the one that is downloaded next.
func TestKeepsAgainWhatIsAStreamAgain(t *testing.T) {
	t.Parallel()
	d := newDisked(t, true, true, map[int]string{0: "old"}, nil)
	d.finds("new", 50, nil)
	d.gets("new", 0.5)
	d.turnOff(t)
	d.goOn(2 * time.Minute)
	d.kept.down = true
	d.arrives("new")
	d.goOn(5 * time.Minute)
	d.isStream(t, "after")
	if offs, _ := d.store.KeepOffs(t.Context()); len(offs) != 1 {
		t.Fatalf("left %+v", offs)
	}
	if len(d.kept.deleted) != 0 {
		t.Fatalf("deleted %v while the client was down", d.kept.deleted)
	}
	if err := d.Keep(t.Context(), kindFilm, 1); err != nil {
		t.Fatal(err)
	}
	d.kept.down = false
	d.goOn(5 * time.Minute)
	if offs, _ := d.store.KeepOffs(t.Context()); len(offs) != 0 || len(d.kept.deleted) != 0 {
		t.Errorf("left %+v, deleted %v", offs, d.kept.deleted)
	}
}

func TestOldGapsStayGaps(t *testing.T) {
	t.Parallel()
	// 102 was never there, and 103 was deleted.
	d := newDisked(t, false, true, map[int]string{101: "old", 102: "", 103: "old"}, nil)
	d.erase(keptIn + "Signal Hill/103.mkv")
	d.scan()
	d.finds("new", 50, nil)
	d.gets("new", 1)
	d.turnOff(t)
	d.goOn(2 * time.Minute)
	d.arrives("new")
	d.goOn(5 * time.Minute)
	for range 3 {
		d.clock = d.clock.Add(24 * time.Hour)
		d.pass(t)
	}
	if d.holds() != "/streams/Signal Hill/101.mkv=new" || len(d.grabs) != 1 {
		t.Errorf("has %s, grabbed %v", d.holds(), d.grabs)
	}
	// But the user can still have them.
	if err := d.GetAgain(t.Context(), kindShow, 1); err != nil {
		t.Fatal(err)
	}
	if had, err := d.had(t.Context(), 1); err != nil || had[102] || had[103] {
		t.Errorf("still counts as gone: %v %v", had, err)
	}
}
