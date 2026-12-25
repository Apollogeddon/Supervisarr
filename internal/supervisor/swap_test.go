package supervisor

import (
	"errors"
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

const dropQuery = "?blocklist=false&removeFromClient=true&skipRedownload=true"

func TestSwapsAFileForAnotherRelease(t *testing.T) {
	r := &fakeArr{
		titles: []obj{movie(1, obj{"hasFile": true, "movieFile": obj{"id": 5}})},
		single: map[string][]obj{"movie": {with(release("bad", 90), obj{"title": "Film 2020 1080p-BAD"}), release("good", 50)}},
		history: []obj{
			event("grabbed", "Film.2020.1080p-BAD", "aa", 0, "2026-05-01T00:00:00Z"),
			event("downloadFolderImported", "Film.2020.1080p-BAD", "AA", 0, "2026-05-01T01:00:00Z"),
			event("grabbed", "Other", "bb", 0, "2026-04-01T00:00:00Z"),
		},
	}
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	h.pass(t)
	r.onDelete = func() {
		r.titles = []obj{movie(1, nil)}
		r.history = append(r.history, event("movieFileDeleted", "x", "", 0, h.clock.Add(5*time.Second).Format(time.RFC3339)))
	}
	if err := h.Swap(t.Context(), "movie", 1, 0); err != nil {
		t.Fatal(err)
	}
	h.clock = h.clock.Add(10 * time.Second)
	h.pass(t)
	if !slices.Equal(r.writes, []string{"DELETE moviefile/5?"}) || !slices.Equal(r.grabs, []string{"good"}) {
		t.Errorf("wrote %v, grabbed %v", r.writes, r.grabs)
	}
	if d, _ := h.Decisions(t.Context(), 9); len(d) != 2 || d[1].Action != "swap" || d[1].Reason != "you turned down Film.2020.1080p-BAD" {
		t.Errorf("decisions: %+v", d)
	}
	if err := h.Swap(t.Context(), "movie", 1, 0); !errors.Is(err, ErrNothingToSwap) {
		t.Errorf("without a file: %v", err)
	}
	// Later on, deleting the file still means that the user is done with it.
	h.clock = h.clock.Add(24 * time.Hour)
	r.history = append(r.history, event("movieFileDeleted", "x", "", 0, h.clock.Add(-time.Hour).Format(time.RFC3339)))
	h.pass(t)
	if len(r.grabs) != 1 {
		t.Errorf("fetched a deleted movie: %v", r.grabs)
	}
}

func TestSwapsOneEpisodeAndLeavesDeletedOnes(t *testing.T) {
	s := &fakeArr{
		titles: []obj{series(1, nil)},
		// Episodes 2 and 3 share a file, and the user deleted 1.
		episodes: []obj{episode(1, nil), episode(2, obj{"hasFile": true, "episodeFileId": 8}), episode(3, obj{"hasFile": true, "episodeFileId": 8})},
		history: []obj{
			event("grabbed", "Pack", "AA", 2, "2026-05-01T00:00:00Z"),
			event("downloadFolderImported", "Pack", "AA", 2, "2026-05-01T01:00:00Z"),
			event("episodeFileDeleted", "x", "", 1, "2026-05-02T00:00:00Z"),
		},
		single: map[string][]obj{"2": {release("e2", 50, 2)}, "3": {release("e3", 50, 3)}},
	}
	s.season = []obj{with(pack("pack", 90, 1, 2, 3), obj{"title": "Pack"})}
	h := newHarness(t, nil, s, []string{"s1"}, nil)
	h.pass(t)
	s.onDelete = func() {
		s.episodes = []obj{episode(1, nil), episode(2, nil), episode(3, nil)}
		for _, id := range []int{2, 3} {
			s.history = append(s.history, event("episodeFileDeleted", "x", "", id, h.clock.Format(time.RFC3339)))
		}
	}
	for _, id := range []int{0, 9} {
		if err := h.Swap(t.Context(), "series", 1, id); !errors.Is(err, ErrUnknownTitle) {
			t.Errorf("episode %d: %v", id, err)
		}
	}
	if err := h.Swap(t.Context(), "series", 1, 1); !errors.Is(err, ErrNothingToSwap) {
		t.Errorf("a deleted episode: %v", err)
	}
	if err := h.Swap(t.Context(), "series", 1, 2); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	if !slices.Equal(s.writes, []string{"DELETE episodefile/8?"}) || !slices.Equal(s.grabs, []string{"e2", "e3"}) {
		t.Errorf("wrote %v, grabbed %v", s.writes, s.grabs)
	}
}

func TestSwapsAStalledDownload(t *testing.T) {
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
