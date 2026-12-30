package supervisor

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

const gb = int64(1e9)

// stub is an app that answers each path with the same thing, or fails when it has nothing to say.
type stub struct {
	mu    sync.Mutex
	says  map[string]any
	asked []string
}

func (s *stub) set(path string, says any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.says[path] = says
}

func (s *stub) serve(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/api/v3/")
		s.asked = append(s.asked, r.Method+" "+path)
		if path == "filesystem" {
			path += r.URL.Query().Get("path")
		}
		says, ok := s.says[path]
		if !ok || says == nil {
			http.Error(w, "broken", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(says)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func indexer(name, address string) obj {
	return obj{"name": name, "enableRss": true, "enableAutomaticSearch": true, "enableInteractiveSearch": true, "supportsSearch": true, "fields": []obj{{"name": "baseUrl", "value": address}, {"name": "apiKey", "value": "secret"}}}
}

func says(source, kind, text string) obj { return obj{"source": source, "type": kind, "message": text} }

func unimported(hash, state string, extra obj) obj {
	out := obj{"id": 1, "downloadId": hash, "title": hash + ".release", "trackedDownloadState": state, "trackedDownloadStatus": "warning", "statusMessages": []obj{{"title": "x", "messages": []string{"Not an upgrade http://x/?apikey=abc123"}}}}
	maps.Copy(out, extra)
	return out
}

// well is a Radarr or Sonarr without problems. Only Sonarr says how big a folder's disk is.
func well(path, root string, title obj, folder obj) *stub {
	return &stub{says: map[string]any{
		"health":            []obj{},
		"indexer":           []obj{indexer("One", "http://p/1/"), indexer("Two", "http://p/2/")},
		"rootfolder":        []obj{folder},
		"diskspace":         []obj{{"path": "/", "freeSpace": 500 * gb, "totalSpace": 1000 * gb}, {"path": "/media", "freeSpace": 700 * gb, "totalSpace": 2000 * gb}},
		path:                []obj{title},
		"tag":               []obj{{"id": 7, "label": "stream"}},
		"queue":             obj{"totalRecords": 0, "records": []obj{}},
		"filesystem" + root: obj{"directories": []obj{{"name": "x"}}},
		"history/series":    []obj{},
		"system/status":     obj{"version": map[string]string{"movie": "7.1.2", "series": "5.0.0"}[path]},
	}}
}

type health struct {
	*checkup
	radarr, sonarr *stub
	clock          time.Time
	log            bytes.Buffer
}

func newHealth(t *testing.T, change func(*config.Config)) *health {
	t.Helper()
	h := &health{
		clock:  testNow,
		radarr: well("movie", "/media/films", obj{"id": 1, "title": "Film", "tmdbId": 1, "path": "/media/films/Film", "hasFile": true, "tags": []int{7}}, obj{"path": "/media/films", "accessible": true, "freeSpace": 700 * gb}),
		sonarr: well("series", "/media/shows", obj{"id": 1, "title": "Show", "tvdbId": 1, "path": "/media/shows/Show", "statistics": obj{"episodeFileCount": 2}, "tags": []int{7}}, obj{"path": "/media/shows", "accessible": true, "freeSpace": 700*gb + 1000, "totalSpace": 2000 * gb}),
	}
	s := newHarness(t, nil, nil, nil, func(c *config.Config) {
		c.Radarr = config.Arr{URL: h.radarr.serve(t), APIKey: "key"}
		c.Sonarr = config.Arr{URL: h.sonarr.serve(t), APIKey: "key"}
		if change != nil {
			change(c)
		}
	})
	s.now = func() time.Time { return h.clock }
	s.log = slog.New(slog.NewTextHandler(&h.log, nil))
	h.checkup = s.newCheckup()
	return h
}

// after looks again once some time went by, and returns what was logged as well.
func (h *health) after(t *testing.T, wait time.Duration) (Health, string) {
	t.Helper()
	h.clock = h.clock.Add(wait)
	h.log.Reset()
	h.look(t.Context())
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.health, h.log.String()
}

func TestHealthy(t *testing.T) {
	t.Parallel()
	h := newHealth(t, nil)
	if !h.health.At.IsZero() {
		t.Error("known before the first look")
	}
	got, log := h.after(t, 0)
	if len(h.troubles(got)) != 0 || log != "" {
		t.Errorf("problems: %+v\n%s", got, log)
	}
	// Both have the same indexers, and libraries on the same disk.
	if len(got.Indexers) != 2 || !slices.Equal(got.Indexers[0].Apps, []string{"Radarr", "Sonarr"}) {
		t.Errorf("indexers: %+v", got.Indexers)
	}
	if len(got.Disks) != 1 || !slices.Equal(got.Disks[0].Folders, []string{"/media/films", "/media/shows"}) || !slices.Equal(got.Disks[0].Apps, []string{"Radarr", "Sonarr"}) || got.Disks[0].Total != 2000*gb {
		t.Errorf("disks: %+v", got.Disks)
	}
	for _, app := range []*stub{h.radarr, h.sonarr} {
		for _, asked := range app.asked {
			if !strings.HasPrefix(asked, "GET ") || strings.Contains(asked, "release") || strings.Contains(asked, "test") {
				t.Errorf("asked for %s", asked)
			}
		}
	}
}

func TestIndexersOff(t *testing.T) {
	t.Parallel()
	h := newHealth(t, nil)
	// The same name at another address is another indexer.
	h.sonarr.set("indexer", []obj{indexer("One", "http://p/1"), indexer("Two", "http://elsewhere/")})
	one := []obj{
		says("IndexerStatusCheck", "warning", "Indexers unavailable due to failures: One"),
		says("IndexerRssCheck", "warning", "All rss-capable indexers are temporarily unavailable due to recent indexer errors"),
	}
	h.radarr.set("health", one)
	h.sonarr.set("health", one)
	got, log := h.after(t, 0)
	if len(got.Indexers) != 3 || !slices.Equal(got.Indexers[0].Off, []string{"Radarr", "Sonarr"}) || len(got.NoIndexer) != 0 || len(got.Messages) != 0 {
		t.Errorf("one off: %+v", got)
	}
	if strings.Count(log, "switched off after failures") != 1 || strings.Contains(log, "http") {
		t.Errorf("log: %s", log)
	}
	if got, log = h.after(t, time.Hour); log != "" || !got.Indexers[0].Since.Equal(testNow) {
		t.Errorf("logged again, or since %s: %s", got.Indexers[0].Since, log)
	}

	h.radarr.set("health", []obj{
		says("IndexerLongTermStatusCheck", "error", "All indexers are unavailable due to failures for more than 6 hours"),
		says("IndexerSearchCheck", "warning", "All search-capable indexers are temporarily unavailable due to recent indexer errors"),
	})
	h.radarr.set("movie", []obj{{"id": 1, "title": "Film", "tmdbId": 1, "tags": []int{7}, "isAvailable": true, "digitalRelease": "2020-01-01T00:00:00Z"}})
	h.radarr.set("history/movie", []obj{})
	got, log = h.after(t, time.Hour)
	if !slices.Equal(got.NoIndexer, []NoIndexer{{"Radarr", false}}) || len(got.Messages) != 0 || !strings.Contains(log, "no indexer is working") {
		t.Errorf("all off: %+v\n%s", got, log)
	}
	d, err := h.Details(t.Context(), kindFilm, 1)
	if err != nil || d.State != Looking || !d.NoIndexer {
		t.Errorf("the film that waits: %+v, %v", d.TitleStatus, err)
	}

	h.radarr.set("health", []obj{})
	h.sonarr.set("health", []obj{})
	if got, log = h.after(t, time.Hour); len(h.troubles(got)) != 0 || strings.Count(log, "an indexer is back on") != 2 || strings.Count(log, "an indexer is working again") != 1 {
		t.Errorf("over: %s", log)
	}
	h.radarr.set("indexer", []obj{{"name": "One", "enableRss": true, "supportsSearch": true}})
	h.radarr.set("health", []obj{says("IndexerSearchCheck", "warning", "No indexers available with Interactive Search enabled")})
	if got, _ = h.after(t, 0); !slices.Equal(got.NoIndexer, []NoIndexer{{"Radarr", true}}) || len(got.Messages) != 0 {
		t.Errorf("none to search with: %+v", got)
	}
}

func TestMessages(t *testing.T) {
	t.Parallel()
	h := newHealth(t, nil)
	clock := says("SystemTimeCheck", "error", "System time is off by more than 1 day")
	h.radarr.set("health", []obj{
		says("UpdateCheck", "warning", "New update is available: 9"),
		says("Anything", "notice", "Just so you know"),
		says("ProxyCheck", "warning", "Failed to test proxy: http://user:hunter2@proxy/?apikey=abc123"),
		says("RootFolderCheck", "error", "Missing root folder: /media/films"),
		says("RootFolderCheck", "error", "Missing root folder: /elsewhere"),
		clock,
	})
	h.sonarr.set("health", []obj{clock})
	got, log := h.after(t, 0)
	if len(got.Messages) != 3 || !got.Messages[0].Error || !got.Messages[1].Error || got.Messages[2].Error {
		t.Fatalf("messages: %+v", got.Messages)
	}
	if m := got.Messages[1]; !slices.Equal(m.Apps, []string{"Radarr", "Sonarr"}) {
		t.Errorf("said by both: %+v", m)
	}
	h.sonarr.set("health", []obj{says("IndexerRssCheck", "error", "No indexers available with RSS sync enabled")})
	if again, _ := h.after(t, 0); len(again.Messages) != 3 {
		t.Errorf("a choice is taken for a problem: %+v", again.Messages)
	}
	for _, secret := range []string{"hunter2", "abc123"} {
		if strings.Contains(got.Messages[2].Text+log, secret) {
			t.Errorf("shows %s", secret)
		}
	}
}

func TestDisks(t *testing.T) {
	t.Parallel()
	folder := func(path string, free, total int64) obj {
		return obj{"path": path, "accessible": true, "freeSpace": free, "totalSpace": total}
	}
	h := newHealth(t, nil)
	h.sonarr.set("series", []obj{})
	h.radarr.set("movie", []obj{})
	h.radarr.set("rootfolder", []obj{
		{"path": "/media/films", "accessible": true, "freeSpace": 700 * gb},
		{"path": "/media/stream", "accessible": true, "freeSpace": 100000 * gb}, // a mount that isn't among the disks
	})
	h.sonarr.set("rootfolder", []obj{
		folder("/big", 101*gb, 8000*gb), folder("/big and low", 99*gb, 8000*gb), folder("/small", 21*gb, 200*gb),
		folder("/small and low", 19*gb, 200*gb), folder("/full", 0, 500*gb), folder("/none", 0, 0), folder("/made up", 9000*gb, 9000*gb),
	})
	got, _ := h.after(t, 0)
	var low []string
	for _, d := range got.Disks {
		if d.Low {
			low = append(low, d.Folders...)
		}
	}
	if !slices.Equal(low, []string{"/full", "/small and low", "/big and low"}) || len(got.Disks) != 6 {
		t.Errorf("low: %q of %+v", low, got.Disks)
	}
	// It doesn't come and go around the limit.
	h.sonarr.set("rootfolder", []obj{folder("/big and low", 101*gb, 8000*gb)})
	if got, _ = h.after(t, time.Minute); !got.Disks[0].Low {
		t.Error("fine again after a gigabyte")
	}
	h.sonarr.set("rootfolder", []obj{folder("/big and low", 120*gb, 8000*gb)})
	if got, log := h.after(t, time.Minute); got.Disks[0].Low || !strings.Contains(log, "enough space again") {
		t.Errorf("still low: %s", log)
	}

	h = newHealth(t, func(c *config.Config) {
		c.Watchlist.Mode, c.Download.MinFreeSpaceGB = config.Download, 150
	})
	h.sonarr.set("rootfolder", []obj{folder("/shows", 140*gb, 8000*gb)})
	if got, _ = h.after(t, 0); !got.Disks[0].Low {
		t.Error("not low while downloads are on hold for it")
	}
}

func TestFolders(t *testing.T) {
	t.Parallel()
	h := newHealth(t, nil)
	gone := obj{"path": "/media/films", "accessible": false}
	h.radarr.set("rootfolder", []obj{gone})
	h.sonarr.set("filesystem/media/shows", obj{"directories": []obj{}})
	got, log := h.after(t, 0)
	if len(got.Folders) != 2 || !got.Folders[0].Settling || !got.Folders[1].Settling || log != "" {
		t.Errorf("at once: %+v\n%s", got.Folders, log)
	}
	if got, log = h.after(t, 5*time.Minute); !got.Folders[0].Settling || log != "" {
		t.Errorf("after five minutes: %+v\n%s", got.Folders, log)
	}
	got, log = h.after(t, 6*time.Minute)
	if f := got.Folders[0]; f.Settling || !f.Missing || f.Titles != 1 || !f.Since.Equal(testNow) || got.Folders[1].Missing || got.Folders[1].Settling {
		t.Errorf("after eleven minutes: %+v", got.Folders)
	}
	if strings.Count(log, "level=WARN") != 2 {
		t.Errorf("log: %s", log)
	}
	// The client was down in between: its folder gets the time again.
	h.back = h.clock
	if got, _ = h.after(t, 5*time.Minute); !got.Folders[0].Settling {
		t.Error("no time after a restart")
	}
	// An empty folder without titles is only new.
	h.sonarr.set("series", []obj{})
	if got, _ = h.after(t, time.Hour); len(got.Folders) != 1 {
		t.Errorf("a new folder: %+v", got.Folders)
	}
}

func TestTorrentClientBack(t *testing.T) {
	t.Parallel()
	up := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("v5.3"))
	}))
	defer srv.Close()
	h := newHealth(t, func(c *config.Config) { c.Torrent.URL = srv.URL })
	h.radarr.set("health", []obj{says("DownloadClientCheck", "error", "Unable to communicate with it")})
	if got, _ := h.after(t, 0); !h.down || len(got.Messages) != 1 {
		t.Errorf("down %v, and what Radarr says is lost: %+v", h.down, got.Messages)
	}
	up = true
	if got, _ := h.after(t, time.Minute); h.down || !h.back.Equal(h.clock) || len(got.Messages) != 1 {
		t.Errorf("down %v, back at %s: %+v", h.down, h.back, got.Messages)
	}
}

func TestRefusedDownloads(t *testing.T) {
	t.Parallel()
	names := func(got Health) (out []string) {
		for _, r := range got.Refused {
			out = append(out, r.Name)
		}
		return out
	}
	set := func(h *health) {
		h.radarr.set("queue", obj{"totalRecords": 4, "records": []obj{
			unimported("film", "importPending", obj{"movieId": 1}), unimported("unknown", "importBlocked", nil),
			unimported("waiting", "importPending", obj{"trackedDownloadStatus": "ok"}), unimported("busy", "downloading", nil),
		}})
		h.sonarr.set("queue", obj{"totalRecords": 1, "records": []obj{unimported("pack", "importPending", obj{"seriesId": 1})}})
	}
	// A stream is swapped by itself after six hours.
	h := newHealth(t, nil)
	set(h)
	if got, log := h.after(t, 0); len(got.Refused) != 0 || log != "" {
		t.Errorf("at once: %q\n%s", names(got), log)
	}
	got, log := h.after(t, 31*time.Minute)
	if !slices.Equal(names(got), []string{"unknown.release"}) || got.Refused[0].ID != 0 || got.Refused[0].Title != "" || strings.Contains(log+got.Refused[0].Reasons[0], "abc123") {
		t.Errorf("after half an hour: %+v\n%s", got.Refused, log)
	}
	if got, _ = h.after(t, 6*time.Hour); !slices.Equal(names(got), []string{"film.release", "unknown.release", "pack.release"}) || got.Refused[0].ID != 1 || got.Refused[0].Title != "Film" {
		t.Errorf("after six hours: %+v", got.Refused)
	}

	// Nothing else deals with a download, except for a pack that has done its work.
	h = newHealth(t, func(c *config.Config) { c.Watchlist.Mode = config.Download })
	set(h)
	h.after(t, 0)
	if got, _ = h.after(t, 31*time.Minute); !slices.Equal(names(got), []string{"film.release", "unknown.release", "pack.release"}) {
		t.Errorf("in download mode: %q", names(got))
	}
	h.sonarr.set("history/series", []obj{{"downloadId": "pack", "eventType": "downloadFolderImported"}})
	if got, _ = h.after(t, time.Minute); slices.Contains(names(got), "pack.release") {
		t.Error("a pack that was imported in part isn't left to be cleared")
	}

	h.radarr.set("queue", obj{"totalRecords": 0, "records": []obj{}})
	if _, log = h.after(t, time.Minute); !strings.Contains(log, "is dealt with") {
		t.Errorf("not logged as over: %s", log)
	}
}

func TestVersions(t *testing.T) {
	t.Parallel()
	h := newHealth(t, nil)
	h.radarr.set("system/status", obj{"version": "8.0.0.1"})
	h.sonarr.set("system/status", obj{"version": "4.0.20.1"})
	got, log := h.after(t, 0)
	if want := []Version{{"Radarr", "8.0.0.1", arr.TooNew}, {"Sonarr", "4.0.20.1", arr.Limited}}; !slices.Equal(got.Versions, want) {
		t.Errorf("versions: %+v", got.Versions)
	}
	if strings.Count(log, "WARN") != 2 || !strings.Contains(log, "newer than any version") || !strings.Contains(log, "packs of several seasons") {
		t.Errorf("log: %s", log)
	}
	if _, log = h.after(t, time.Minute); log != "" {
		t.Errorf("logged again: %s", log)
	}
	h.radarr.set("system/status", obj{"version": "7.1.2.1"})
	if got, log = h.after(t, time.Minute); len(got.Versions) != 1 || strings.Count(log, "no longer has that version") != 1 {
		t.Errorf("after an update: %+v\n%s", got.Versions, log)
	}
}

func TestUnknownHealth(t *testing.T) {
	t.Parallel()
	h := newHealth(t, nil)
	off := []obj{says("IndexerStatusCheck", "error", "All indexers are unavailable due to failures")}
	h.radarr.set("health", off)
	h.after(t, 0)
	for path := range h.radarr.says {
		h.radarr.set(path, nil)
	}
	got, log := h.after(t, time.Minute)
	if len(got.Unknown) == 0 || slices.ContainsFunc([]string{CheckIndexers, CheckDisks, CheckFolders, CheckDownloads, CheckMessages}, func(check string) bool { return !slices.Equal(got.Silent(check), []string{"Radarr"}) }) {
		t.Errorf("unknown: %+v", got.Unknown)
	}
	if !got.Unchecked("Radarr") || got.Unchecked("Sonarr") {
		t.Error("which app didn't answer isn't known")
	}
	// Sonarr's still show.
	if len(got.Indexers) != 2 || len(got.Disks) != 1 {
		t.Errorf("the rest: %+v", got)
	}
	if strings.Count(log, "\n") != 1 || !strings.Contains(log, "could not check") {
		t.Errorf("an unknown state is logged as something else: %s", log)
	}
	if _, log = h.after(t, time.Minute); log != "" {
		t.Errorf("logged again: %s", log)
	}
	fine := well("movie", "/media/films", obj{"id": 1}, obj{"path": "/media/films", "accessible": true, "freeSpace": 700 * gb})
	for path, says := range fine.says {
		h.radarr.set(path, says)
	}
	h.radarr.set("health", off)
	if got, log = h.after(t, time.Minute); strings.Contains(log, "WARN") || !strings.Contains(log, "again") || !got.Indexers[0].Since.Equal(testNow) {
		t.Errorf("a problem that went on starts again: %s", log)
	}
}

// A swap's download is finished but not imported until the swap says so, which is no problem.
func TestSwapsAreNoTrouble(t *testing.T) {
	t.Parallel()
	h := newHealth(t, func(c *config.Config) { c.Watchlist.Mode = config.Download })
	h.radarr.set("queue", obj{"totalRecords": 2, "records": []obj{unimported("NEW", "importPending", obj{"movieId": 1}), unimported("other", "importBlocked", nil)}})
	h.radarr.set("filesystem/media/films", obj{"directories": []obj{}})
	swap := func(state string, ended bool) {
		t.Helper()
		r := store.Replacing{Kind: kindFilm, ID: 1, Title: "Film", Parts: []store.Part{{Hash: "new", Ended: ended, Moving: []store.Moving{{File: 3, State: state}}}}}
		if err := h.store.SetReplacing(t.Context(), "film", r); err != nil {
			t.Fatal(err)
		}
	}
	swap(store.Importing, false)
	h.after(t, 0)
	got, log := h.after(t, 7*time.Hour)
	if len(got.Refused) != 1 || got.Refused[0].Name != "other.release" || strings.Contains(log, "NEW") {
		t.Errorf("the swap's download needs a look: %+v\n%s", got.Refused, log)
	}
	if len(got.Folders) != 0 || strings.Contains(log, "folder") {
		t.Errorf("the folder of the only film, which is being replaced: %+v\n%s", got.Folders, log)
	}

	// Another title in the folder should still be there.
	film := obj{"id": 1, "title": "Film", "tmdbId": 1, "path": "/media/films/Film", "hasFile": true}
	h.radarr.set("movie", []obj{film, {"id": 2, "title": "Other", "tmdbId": 2, "path": "/media/films/Other", "hasFile": true}})
	if got, _ = h.after(t, time.Minute); len(got.Folders) != 1 {
		t.Error("an empty folder goes unnoticed as one of its films is being replaced")
	}
	h.radarr.set("movie", []obj{film})

	// What the swap leaves behind gets the usual time from then on.
	swap(store.Kept, true)
	if got, _ = h.after(t, time.Minute); len(got.Refused) != 1 || len(got.Folders) != 1 || !got.Folders[0].Settling {
		t.Errorf("right after the swap: %+v", got)
	}
	if got, _ = h.after(t, 31*time.Minute); len(got.Refused) != 2 || got.Folders[0].Settling {
		t.Errorf("long after the swap: %+v", got)
	}
}

// What both apps have is one problem, also while one of them doesn't answer.
func TestSharedProblemsGoOn(t *testing.T) {
	t.Parallel()
	h := newHealth(t, nil)
	clock := []obj{says("SystemTimeCheck", "error", "System time is off")}
	low := func(path string) []obj {
		return []obj{{"path": path, "accessible": true, "freeSpace": 20 * gb, "totalSpace": 2000 * gb}}
	}
	h.radarr.set("health", clock)
	h.sonarr.set("health", clock)
	h.radarr.set("rootfolder", low("/media/films"))
	h.sonarr.set("rootfolder", low("/media/shows"))
	about := func(log string) int { return strings.Count(log, "reports a problem") + strings.Count(log, "disk") }
	if _, log := h.after(t, 0); about(log) != 2 {
		t.Fatalf("at first: %s", log)
	}
	for _, app := range []*stub{h.radarr, h.sonarr} {
		folders := app.says["rootfolder"]
		app.set("health", nil)
		app.set("rootfolder", nil)
		for range 2 {
			if _, log := h.after(t, time.Minute); strings.Contains(log, "problem") || strings.Contains(log, "low on space") || strings.Contains(log, "enough space") {
				t.Errorf("one app is silent: %s", log)
			}
		}
		app.set("health", clock)
		app.set("rootfolder", folders)
		if _, log := h.after(t, time.Minute); strings.Contains(log, "problem") || strings.Contains(log, "low on space") || strings.Contains(log, "enough space") {
			t.Errorf("both answer again: %s", log)
		}
	}
	// It's over in one app, and then in the other.
	h.sonarr.set("health", []obj{})
	if _, log := h.after(t, time.Minute); strings.Contains(log, "problem") {
		t.Errorf("over in Sonarr only: %s", log)
	}
	h.radarr.set("health", []obj{})
	if _, log := h.after(t, time.Minute); strings.Count(log, "no longer reports") != 1 {
		t.Errorf("over in both: %s", log)
	}
}

func TestTellsEveryMissingFolder(t *testing.T) {
	t.Parallel()
	h := newHealth(t, nil)
	h.radarr.set("health", []obj{says("RootFolderCheck", "error", "Multiple root folders are missing: /media/films | /elsewhere")})
	if got, _ := h.after(t, 0); len(got.Messages) != 1 {
		t.Error("no word of a folder that isn't among the libraries")
	}
	h.radarr.set("health", []obj{says("RootFolderCheck", "error", "Missing root folder: /media/films2")})
	if got, _ := h.after(t, 0); len(got.Messages) != 1 {
		t.Error("takes one folder for another")
	}
}

func TestFoldersOfStreams(t *testing.T) {
	t.Parallel()
	film := func(id int, tags ...int) obj {
		return obj{"id": id, "title": "Film", "tmdbId": id, "path": "/media/films/Film", "hasFile": true, "tags": tags}
	}
	for name, tt := range map[string]struct {
		mode   config.Mode
		movies []obj
		tags   any
		want   bool
	}{
		"streams":                {config.Stream, []obj{film(1, 7)}, []obj{{"id": 7, "label": "stream"}}, true},
		"one that is kept":       {config.Stream, []obj{film(1, 7), film(2)}, []obj{{"id": 7, "label": "stream"}}, false},
		"downloads":              {config.Download, []obj{film(1, 7)}, []obj{{"id": 7, "label": "stream"}}, false},
		"it isn't known":         {config.Stream, []obj{film(1, 7)}, nil, false},
		"a folder without films": {config.Stream, []obj{}, []obj{{"id": 7, "label": "stream"}}, false},
	} {
		h := newHealth(t, func(c *config.Config) { c.Watchlist.Mode = tt.mode })
		h.radarr.set("rootfolder", []obj{{"path": "/media/films", "accessible": false}})
		h.radarr.set("movie", tt.movies)
		h.radarr.set("tag", tt.tags)
		if got, _ := h.after(t, 0); len(got.Folders) != 1 || got.Folders[0].Streams != tt.want {
			t.Errorf("%s: %+v", name, got.Folders)
		}
	}
}

func TestClientThatRemovesDownloads(t *testing.T) {
	t.Parallel()
	for _, mode := range []config.Mode{config.Stream, config.Download} {
		h := newHealth(t, func(c *config.Config) { c.Watchlist.Mode = mode })
		h.radarr.set("health", []obj{says(removes, "warning", "It is set to remove completed downloads")})
		if got, _ := h.after(t, 0); len(got.Messages) != 1 || got.Messages[0].Act != (mode == config.Stream) {
			t.Errorf("%s: %+v", mode, got.Messages)
		}
	}
}

func TestLooksAgainSoonAfterNoAnswer(t *testing.T) {
	t.Parallel()
	h := newHealth(t, nil)
	if wait := h.untilNextLook(h.look(t.Context())); wait != h.cfg.Interval {
		t.Errorf("when all is well it waits %v", wait)
	}
	h.sonarr.set("health", nil)
	if wait := h.untilNextLook(h.look(t.Context())); wait != lookAgain {
		t.Errorf("without an answer it waits %v", wait)
	}
	h.cfg.Interval = time.Second
	if wait := h.untilNextLook(h.look(t.Context())); wait != time.Second {
		t.Errorf("with a shorter interval it waits %v", wait)
	}
}
