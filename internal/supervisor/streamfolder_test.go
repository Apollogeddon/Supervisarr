package supervisor

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

const streamsAt = "/media/streams"

// told is a harness whose client downloads whatever isn't in the folder for streams.
func told(t *testing.T, client *fakeTorrents, radarr, sonarr *fakeArr, on []string, change func(*config.Config)) *harness {
	t.Helper()
	client.streamsFrom = streamsAt
	return newHarness(t, radarr, sonarr, on, func(c *config.Config) {
		c.Torrent.URL, c.Torrent.StreamFolder = client.serve(t), streamsAt+"/"
		if change != nil {
			change(c)
		}
	})
}

// coming is a film that is on its way with the torrent abc, which its app grabbed by itself.
func coming(state string) *fakeArr {
	q := onItsWay(5, 0, "abc", "M")
	if q["trackedDownloadState"] = state; state == "importPending" {
		q["status"], q["sizeleft"] = "completed", 0
	}
	return &fakeArr{titles: []obj{movie(1, nil)}, queue: []obj{q}, history: []obj{grabbedEvent(0, "abc", "M")}}
}

func toStreams(hashes ...string) (out []string) {
	for _, h := range hashes {
		out = append(out, h+" "+streamsAt)
	}
	return out
}

func TestStreamsWhatItGrabs(t *testing.T) {
	t.Parallel()
	for name, late := range map[string]bool{"at once": false, "once the client has it": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := &fakeTorrents{files: holding("M.mkv")}
			r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {with(release("a", 50), obj{"infoHash": "abc"})}}}
			arrives := func() {
				r.queue, r.history = []obj{onItsWay(5, 0, "abc", "a")}, []obj{grabbedEvent(0, "abc", "a")}
			}
			if !late {
				r.onGrab = func(string) { arrives() }
			}
			h := told(t, client, r, nil, []string{"m1"}, nil)
			h.pass(t)
			if late {
				equal(t, "before it's there", client.places, nil)
				arrives()
				h.clock = h.clock.Add(SwapEvery)
				h.Swaps(t.Context()) // which doesn't wait for a pass
			}
			equal(t, "moved", client.places, toStreams("abc"))
			// Nothing is asked again of one that is there.
			for range 3 {
				h.later(t, 5*time.Minute)
			}
			equal(t, "moved later", client.places, toStreams("abc"))
		})
	}
}

// The client can download everything to the folder that Keep it saves in.
func TestStreamsFromTheFolderForSaving(t *testing.T) {
	t.Parallel()
	client := &fakeTorrents{files: holding("M.mkv")}
	h := told(t, client, coming("downloading"), nil, []string{"m1"}, func(c *config.Config) { c.Torrent.SaveFolder = "/downloads" })
	h.pass(t)
	equal(t, "moved", client.places, toStreams("abc"))
}

// Keep it can be pressed before the client was told, or after.
func TestKeepsWhatWasJustGrabbed(t *testing.T) {
	t.Parallel()
	for _, late := range []bool{true, false} {
		client := &fakeTorrents{files: holding("M.mkv")}
		h := told(t, client, coming("downloading"), nil, []string{"m1"}, keeping(t, nil))
		h.radarr.roots, h.radarr.free, h.radarr.mounted = []string{"/tv", "/films", "/cartoons"}, 1<<50, true
		var want []string
		if late {
			h.pass(t)
			want = toStreams("abc")
		}
		equal(t, "moved", client.places, want)
		if err := h.Keep(t.Context(), kindFilm, 1); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			h.later(t, 5*time.Minute)
		}
		equal(t, "moved after Keep it", client.places, want)
	}
}

func TestStreamsASeasonThatItGrabs(t *testing.T) {
	t.Parallel()
	client := &fakeTorrents{files: holding("S.S01E01.mkv", "S.S01E02.mkv")}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil), episode(2, nil)}, season: []obj{with(pack("a", 50, 1, 2), obj{"infoHash": "abc"})}, names: map[string]obj{"S.S01E01": understood(1), "S.S01E02": understood(2)}}
	s.onGrab = func(string) {
		s.queue = []obj{onItsWay(5, 1, "abc", "a"), onItsWay(6, 2, "abc", "a")}
		s.history = []obj{grabbedEvent(1, "abc", "a"), grabbedEvent(2, "abc", "a")}
	}
	h := told(t, client, nil, s, []string{"s1"}, nil)
	h.pass(t)
	equal(t, "moved", client.places, toStreams("abc"))
}

// It was stopped after the grab, or the app grabbed by itself. By the next pass the download can be finished.
func TestStreamsWhatWasMissed(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"downloading", "importPending"} {
		for _, own := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, grabbed by its app %t", state, own), func(t *testing.T) {
				t.Parallel()
				client := &fakeTorrents{files: holding("M.mkv")}
				h := told(t, client, coming(state), nil, []string{"m1"}, nil)
				if !own {
					if err := h.noteTorrent(t.Context(), "abc", false); err != nil {
						t.Fatal(err)
					}
				}
				h.restarts()
				h.pass(t)
				equal(t, "moved", client.places, toStreams("abc"))
			})
		}
	}
}

func TestStreamsBeforeItImports(t *testing.T) {
	t.Parallel()
	l := livingWith(t, true, true, map[int]string{0: "old"}, nil, func(l *living, c *config.Config) {
		c.Torrent.StreamFolder, l.client.streamsFrom = streamsAt, streamsAt
	})
	l.client.told = map[string]string{"old": streamsAt}
	l.client.refuse = http.StatusConflict
	l.inPack = []obj{{"path": "/dl/new/x.mkv", "movie": obj{"id": 1}, "size": 5}}
	l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
	l.sends("new", 0.5, []int{0}, "new/x.mkv")
	l.swapTo(t, partOf("new", 0))
	l.Swaps(t.Context())
	l.arrives("new")
	l.client.refuse = 0
	l.restarts() // so that only the pass knows of it
	var order []string
	w := &wrong{}
	l.through(t, w)
	see := w.see
	w.see = func(r *http.Request) {
		if r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/setLocation") || strings.HasSuffix(r.URL.Path, "/command")) {
			order = append(order, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
		}
		see(r)
	}
	l.pass(t)
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(order) < 2 || order[0] != "setLocation" || !slices.Contains(order, "command") {
		t.Errorf("did %v", order)
	}
	equal(t, "moved", l.client.places, toStreams("new"))
}

// What is downloaded would be lost from the disk.
func TestLeavesDownloadsWhereTheyAre(t *testing.T) {
	t.Parallel()
	note := func(key string) func(*testing.T, *harness) {
		return func(t *testing.T, h *harness) {
			t.Helper()
			if err := h.store.SetSearched(t.Context(), key, testNow); err != nil {
				t.Fatal(err)
			}
		}
	}
	permanent := func(c *config.Config) {
		keeping(t, nil)(c)
		c.Radarr.RootFolder = "/streams"
		c.Libraries.Permanent = []config.Library{{Name: "Films", Type: config.Movies}}
	}
	for name, tt := range map[string]struct {
		change func(*config.Config)
		title  obj
		begin  func(*testing.T, *harness)
		says   string
	}{
		"in download mode":         {change: func(c *config.Config) { c.Watchlist.Mode = config.Download }},
		"without the setting":      {change: func(c *config.Config) { c.Torrent.StreamFolder = "" }},
		"kept":                     {title: obj{"tags": []int{}}},
		"in a permanent folder":    {change: permanent, title: obj{"path": "/films/M"}},
		"in no folder for streams": {change: permanent, title: obj{"path": "/elsewhere/M"}},
		"one the client had":       {begin: note(hadKey("abc")), says: "had it before"},
		"being imported":           {begin: note(takingKey("abc")), says: "being imported"},
		"imported already": {begin: func(_ *testing.T, h *harness) {
			h.radarr.others = []obj{{"movieId": 9, "eventType": "downloadFolderImported", "downloadId": "ABC", "date": testNow}}
		}, says: "was imported"},
		"what Keep off replaces": {begin: func(t *testing.T, h *harness) {
			t.Helper()
			if err := h.store.SetKeepOff(t.Context(), "movie/9", store.KeepOff{Kind: kindFilm, ID: 9, Title: "Another", At: testNow, Since: testNow, Stage: store.OffTidying, Old: []string{"ABC"}}); err != nil {
				t.Fatal(err)
			}
		}, says: "the copy on disk of Another"},
		"kept a moment ago": {begin: func(t *testing.T, h *harness) {
			t.Helper()
			if err := h.store.AddKeep(t.Context(), "movie/1", store.Keep{Kind: kindFilm, ID: 1, At: testNow}); err != nil {
				t.Fatal(err)
			}
		}},
		"one that is saved": {begin: func(t *testing.T, h *harness) {
			t.Helper()
			if err := h.store.SetSaving(t.Context(), "movie/9", store.Saving{Kind: kindFilm, ID: 9, At: testNow, Stage: store.SaveSaving, Torrents: []store.SavingTorrent{{Hash: "abc"}}}); err != nil {
				t.Fatal(err)
			}
		}},
		"a dry run": {change: func(c *config.Config) { c.DryRun = true }, says: "would have a torrent streamed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := &fakeTorrents{files: holding("M.mkv")}
			r := coming("downloading")
			with(r.titles[0], tt.title)
			r.free, r.mounted, r.roots = 1<<50, true, []string{"/tv", "/streams", "/films"}
			h := told(t, client, r, nil, []string{"m1"}, tt.change)
			var log bytes.Buffer
			h.log = slog.New(slog.NewTextHandler(&log, nil))
			if tt.begin != nil {
				tt.begin(t, h)
			}
			lib, err := h.library(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.change != nil && len(h.cfg.Libraries.Permanent) > 0 {
				h.rooted = []shelf{{Library: h.cfg.Libraries.Permanent[0], root: "/films"}}
				h.permanent = map[string]string{"Films": "/films"}
			}
			for range 3 {
				if err := h.streamQueued(t.Context(), lib); err != nil {
					t.Fatal(err)
				}
			}
			equal(t, "moved", client.places, nil)
			if n := strings.Count(log.String(), tt.says); tt.says != "" && n != 1 {
				t.Errorf("said it %d times: %s", n, log.String())
			} else if tt.says == "" && log.Len() > 0 {
				t.Errorf("said %s", log.String())
			}
		})
	}
}

// The other app has the same torrent for a title that is kept.
func TestLeavesATorrentThatIsShared(t *testing.T) {
	t.Parallel()
	client := &fakeTorrents{files: holding("M.mkv")}
	s := &fakeArr{titles: []obj{series(1, obj{"tags": []int{}})}, queue: []obj{with(onItsWay(6, 1, "abc", "S"), obj{"movieId": 0})}}
	h := told(t, client, coming("downloading"), s, []string{"m1"}, nil)
	h.pass(t)
	equal(t, "moved", client.places, nil)
}

func TestTriesAgainWhenTheClientRefusesToStream(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusConflict, http.StatusForbidden, http.StatusInternalServerError} {
		client := &fakeTorrents{files: holding("M.mkv"), refuse: status}
		r := coming("downloading")
		h := told(t, client, r, nil, []string{"m1"}, nil)
		// It's downloaded meanwhile, for longer than one that stands still may take.
		for i := range 90 {
			r.queue[0]["sizeleft"] = 90 - i
			h.later(t, 5*time.Minute)
		}
		if len(client.places) != 0 || len(r.writes) != 0 || len(r.searches) != 0 || h.reasons(t) != "" {
			t.Errorf("%d: moved %v, wrote %v, searched %v, said %s", status, client.places, r.writes, r.searches, h.reasons(t))
		}
		d, err := h.Details(t.Context(), kindFilm, 1)
		if err != nil || d.State != Coming || d.Download.Left != 1 {
			t.Errorf("%d: is %s with %+v, %v", status, d.State, d.Download, err)
		}
		client.refuse = 0
		h.later(t, 5*time.Minute)
		equal(t, "moved", client.places, toStreams("abc"))
	}
}

func TestAStreamStartsOverAsOne(t *testing.T) {
	t.Parallel()
	client := &fakeTorrents{files: holding("M.mkv"), refuse: http.StatusConflict}
	r := coming("downloading")
	h := told(t, client, r, nil, []string{"m1"}, nil)
	for h.clock.Sub(testNow) < h.cfg.Releases.StalledAfter-10*time.Minute {
		h.later(t, 5*time.Minute)
	}
	client.refuse = 0
	for range 10 {
		h.later(t, 5*time.Minute)
	}
	if len(r.writes) != 0 || h.reasons(t) != "" {
		t.Errorf("wrote %v, said %s", r.writes, h.reasons(t))
	}
}

func TestAsksTheClientNothingWithoutADownload(t *testing.T) {
	t.Parallel()
	client := &fakeTorrents{files: holding("M.mkv")}
	r := coming("downloading")
	h := told(t, client, r, nil, []string{"m1"}, nil)
	h.pass(t)
	count := h.counted(t)
	lib, err := h.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	count()
	look := func() (map[string]int, int) {
		if err := h.streamQueued(t.Context(), lib); err != nil {
			t.Fatal(err)
		}
		return count()
	}
	if of, all := look(); all != 2 {
		t.Errorf("%d requests while it's on its way: %v", all, of)
	}
	r.queue = nil
	if of, all := look(); all != 1 {
		t.Errorf("%d requests with an empty queue: %v", all, of)
	}
	r.titles[0]["tags"] = []int{}
	if lib, err = h.library(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	count()
	if of, all := look(); all != 0 {
		t.Errorf("%d requests without a stream: %v", all, of)
	}
}

// The stream of a title that Keep is turned off for is one, and the copy on disk that it replaces isn't.
func TestStreamsWhatWasKeptWithOneClient(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		d := newDisked(t, true, false, map[int]string{0: "old"}, func(c *config.Config) { c.Torrent.StreamFolder = streamsAt })
		d.client.streamsFrom = streamsAt
		d.finds("new", 50, nil)
		d.gets("new", 0.5)
		d.turnOff(t)
		for range 40 {
			if restart {
				d.restarts() // before every look, none of which is a pass
			}
			d.Swaps(t.Context())
			d.clock = d.clock.Add(SwapEvery)
		}
		equal(t, "grabbed", d.grabs, []string{"new"})
		equal(t, "moved", d.client.places, toStreams("new"))
	}
}
