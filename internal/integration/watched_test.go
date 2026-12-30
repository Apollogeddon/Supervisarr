package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// What is ticked in Plex counts as done in a real Sonarr, and so does what is marked here, which Plex then has too.
func TestWatchedInRealSonarr(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	media := t.TempDir()
	r := rig{fakes: startFakes(t), ahead: 2, eager: true}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv")) // with the first episode there and the third deleted
	r.fakes.addLibrary("Shows", "show", filepath.Join(media, "tv"))
	r.fakes.nine = map[int]time.Time{14: time.Now().AddDate(-1, 0, 0), 15: time.Now().AddDate(-1, 0, 0)}
	s, _ := r.supervisor(t, false, config.Stream, fmt.Sprintf("s%d", finishedShow))
	want := func(what string, watched, looking []int) {
		t.Helper()
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
		d, err := s.Details(t.Context(), "series", 2)
		if err != nil {
			t.Fatal(err)
		}
		var seen, wanted []int
		for _, season := range d.Seasons {
			for _, e := range season.Episodes {
				if e.Seen {
					seen = append(seen, e.ID)
				}
				if e.State == supervisor.Looking {
					wanted = append(wanted, e.ID)
				}
			}
		}
		if !slices.Equal(seen, watched) || !slices.Equal(wanted, looking) {
			t.Errorf("%s: %v watched and %v wanted, not %v and %v", what, seen, wanted, watched, looking)
		}
		for id := 11; id < 20; id++ {
			if _, ok := r.fakes.nine[id]; ok != slices.Contains(watched, id) {
				t.Errorf("%s: Plex has %d as watched: %v", what, id, ok)
			}
		}
	}
	mark := func(part supervisor.Stretch, watched bool) {
		t.Helper()
		if err := s.MarkWatched(t.Context(), "series", 2, part, watched); err != nil {
			t.Fatal(err)
		}
	}
	want("ticked in Plex", []int{14, 15}, []int{12}) // the first is one of the next two
	mark(supervisor.Stretch{Episode: 16, Along: true}, true)
	want("up to an episode", []int{11, 12, 13, 14, 15, 16}, []int{17, 18})
	mark(supervisor.Stretch{Season: 3}, true)
	want("all of it", []int{11, 12, 13, 14, 15, 16, 17, 18, 19}, nil)
	mark(supervisor.Stretch{Episode: 15, Along: true}, false)
	want("from an episode on", []int{11, 12, 13, 14}, []int{15, 16})
	if _, err := os.Stat(filepath.Join(media, "tv", "Finished Show", "e1.mkv")); err != nil {
		t.Error("deleted a file:", err)
	}
}
