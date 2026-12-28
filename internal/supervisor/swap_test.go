package supervisor

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func event(kind, source, hash string, episode int, at string) obj {
	return obj{"eventType": kind, "sourceTitle": source, "downloadId": hash, "episodeId": episode, "date": at}
}

func queued(id int, extra obj) obj {
	return with(obj{"id": id, "movieId": 1, "downloadId": "AA", "title": "from the client", "status": "warning", "size": 100, "sizeleft": 60}, extra)
}

// dropDownload gives up on the download of an episode, as for one that has stalled.
func (h *harness) dropDownload(t *testing.T, episode int) {
	t.Helper()
	it, err := h.item(t.Context(), kindShow, 1, episode)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.swap(t.Context(), it, "no progress with"); err != nil {
		t.Fatal(err)
	}
}

// Without a torrent client to ask, it stays there.
const dropQuery = "?blocklist=false&removeFromClient=false&skipRedownload=true"

func TestSwapsAStalledDownload(t *testing.T) {
	t.Parallel()
	r := &fakeArr{
		titles:  []obj{movie(1, nil)},
		queue:   []obj{queued(4, nil), queued(5, obj{"movieId": 2, "downloadId": "BB", "status": "downloading"})},
		history: []obj{event("grabbed", "stuck", "AA", 0, "2026-06-01T00:00:00Z")},
		single:  map[string][]obj{"movie": {release("stuck", 90), release("good", 50)}},
	}
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	r.onDelete = func() { r.queue = r.queue[1:] }
	left := 60
	watch := func(d time.Duration, other bool) {
		for end := h.clock.Add(d); h.clock.Before(end); h.clock = h.clock.Add(5 * time.Minute) {
			if other {
				left--
				r.queue[len(r.queue)-1]["sizeleft"] = 1000 + left
			}
			h.pass(t)
		}
	}
	watch(6*time.Hour, true)
	if len(r.writes) != 0 {
		t.Fatalf("swapped too early: %v", r.writes)
	}
	watch(5*time.Minute, true)
	if !slices.Equal(r.writes, []string{"DELETE queue/4" + dropQuery}) || !slices.Equal(r.grabs, []string{"good"}) {
		t.Errorf("wrote %v, grabbed %v", r.writes, r.grabs)
	}
	if d, _ := h.Decisions(t.Context(), 9); len(d) != 2 || d[1].Reason != "no progress for 6h with stuck" {
		t.Errorf("decisions: %+v", d)
	}
}

func TestLeavesDownloadsThatOnlyLookStalled(t *testing.T) {
	t.Parallel()
	two := []obj{queued(4, nil), queued(5, obj{"movieId": 2, "downloadId": "BB"})}
	for name, tt := range map[string]struct {
		queue  []obj
		change func(*config.Config)
		gap    bool
	}{
		"every download stopped": {queue: two},
		"paused":                 {queue: []obj{queued(4, obj{"status": "paused"})}},
		"waiting its turn":       {queue: []obj{queued(4, obj{"status": "queued"})}},
		"waiting for import":     {queue: []obj{queued(4, obj{"sizeleft": 0})}},
		"not ours":               {queue: []obj{queued(4, obj{"movieId": 2})}},
		"turned off":             {queue: []obj{queued(4, nil)}, change: func(c *config.Config) { c.Releases.StalledAfter = 0 }},
		"dry run":                {queue: []obj{queued(4, nil)}, change: func(c *config.Config) { c.DryRun = true }},
		"nobody was watching":    {queue: []obj{queued(4, nil)}, gap: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := &fakeArr{titles: []obj{movie(1, nil), movie(2, obj{"tags": []int{}})}, queue: tt.queue}
			h := newHarness(t, r, nil, []string{"m1"}, tt.change)
			h.pass(t)
			for range 3 * 7 {
				h.clock = h.clock.Add(20 * time.Minute)
				if !tt.gap {
					h.pass(t)
				}
			}
			h.pass(t)
			if len(r.writes) != 0 {
				t.Errorf("wrote %v", r.writes)
			}
			d, _ := h.Decisions(t.Context(), 9)
			swaps := slices.IndexFunc(d, func(d store.Decision) bool {
				return d.Action == "swap" && strings.Contains(d.Reason, "from the client")
			})
			if (swaps >= 0) != (name == "dry run") {
				t.Errorf("decisions: %+v", d)
			}
		})
	}
}

func TestSwapsAStreamThatCannotBeImported(t *testing.T) {
	t.Parallel()
	refused := obj{"status": "completed", "sizeleft": 0, "trackedDownloadState": "importPending", "trackedDownloadStatus": "warning"}
	for name, tt := range map[string]struct {
		extra    obj
		imported bool
		change   func(*config.Config)
		want     bool
	}{
		"refused":                       {want: true},
		"only waiting its turn":         {extra: obj{"trackedDownloadStatus": "ok"}},
		"a pack with episodes that did": {imported: true},
		"in download mode":              {change: func(c *config.Config) { c.Watchlist.Mode = config.Download }},
	} {
		t.Run(name, func(t *testing.T) {
			s := &fakeArr{
				titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil)},
				queue:   []obj{with(with(queued(4, obj{"seriesId": 1, "episodeId": 1}), refused), tt.extra)},
				history: []obj{event("grabbed", "odd", "AA", 1, "2026-06-01T00:00:00Z")},
			}
			if tt.imported {
				s.history = append(s.history, event("downloadFolderImported", "odd", "AA", 2, "2026-06-01T01:00:00Z"))
			}
			h := newHarness(t, nil, s, []string{"s1"}, tt.change)
			s.onDelete = func() { s.queue = nil }
			for i := range 6*3 + 1 {
				if len(s.writes) != 0 {
					t.Fatalf("swapped too early: %v", s.writes)
				}
				// Sonarr tries again now and then, for over an hour here.
				state := "importPending"
				if i >= 6 && i < 12 {
					state = "importing"
				}
				s.queue[0]["trackedDownloadState"] = state
				h.pass(t)
				h.clock = h.clock.Add(20 * time.Minute)
			}
			var want []string
			if tt.want {
				want = []string{"DELETE queue/4" + dropQuery}
			}
			equal(t, "writes", s.writes, want)
			if d, _ := h.Decisions(t.Context(), 9); tt.want && (len(d) == 0 || !slices.ContainsFunc(d, func(d store.Decision) bool { return d.Reason == "could not be imported for 6h: odd" })) {
				t.Errorf("decisions: %+v", d)
			}
		})
	}
}

// A swap can be called off, or be of another title, by the time that its download turns out to be stuck.
func TestASwapThatIsGoneDoesntEndTheLookForStalledDownloads(t *testing.T) {
	t.Parallel()
	waits := func(id int, hash string, left int) obj {
		return obj{"id": id, "movieId": id, "downloadId": hash, "size": 100, "sizeleft": left, "status": "downloading"}
	}
	r := &fakeArr{titles: []obj{movie(1, nil), movie(2, nil), movie(3, nil)}, queue: []obj{waits(2, "ABC", 50), waits(3, "DEF", 50)}}
	h := newHarness(t, r, nil, []string{"m1", "m2", "m3"}, nil)
	of := store.Replacing{Kind: kindFilm, ID: 1, Title: "M", Known: 1, At: testNow, Parts: []store.Part{{Hash: "abc", Grabbed: testNow, Moving: []store.Moving{{File: 1}}}}}
	if err := h.store.SetReplacing(t.Context(), h.swapKey(t.Context(), kindFilm, 1), of); err != nil {
		t.Fatal(err)
	}
	lib, err := h.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		r.queue[1]["sizeleft"] = 40 - i
		if err := h.swapStalled(t.Context(), lib); err != nil {
			t.Fatalf("look %d: %v", i, err)
		}
		h.clock = h.clock.Add(10 * time.Minute)
	}
}
