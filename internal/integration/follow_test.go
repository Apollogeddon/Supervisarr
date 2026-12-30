package integration

import (
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// Sonarr changes a season's episodes along with it, so only the real one shows what following leaves on.
func TestFollowsInRealSonarr(t *testing.T) { eachClient(t, follows) }

func follows(t *testing.T, streams string) {
	t.Helper()
	media := t.TempDir()
	r := rig{fakes: startFakes(t)}
	r.fakes.streams = streams
	r.torrents = streams != ""
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv"))
	r.sonarr.exec(t, `UPDATE "Series" SET "Tags" = '[]', "Monitored" = 0`)
	r.sonarr.exec(t, `UPDATE "Episodes" SET "AirDateUtc" = '2099-01-01 00:00:00Z', "AirDate" = '2099-01-01' WHERE "Id" = 19`)
	cfg := r.config(false, config.Stream)
	cfg.Watchlist.Follow = config.FollowOn
	s := r.start(t, cfg, t.TempDir())
	finished, other := fmt.Sprintf("s%d", finishedShow), fmt.Sprintf("s%d", show)

	check := func(name string, monitored bool, items string, on []int, seasons map[int]bool) {
		t.Helper()
		var episodes []struct {
			ID        int
			Monitored bool
		}
		r.sonarr.call(t, http.MethodGet, "episode?seriesId=2", nil, &episodes)
		var got []int
		for _, e := range episodes {
			if e.Monitored {
				got = append(got, e.ID)
			}
		}
		var sh struct {
			Monitored       bool
			MonitorNewItems string
			Seasons         []struct {
				SeasonNumber int
				Monitored    bool
			}
		}
		r.sonarr.call(t, http.MethodGet, "series/2", nil, &sh)
		flags := map[int]bool{}
		for _, one := range sh.Seasons {
			flags[one.SeasonNumber] = one.Monitored
		}
		if sh.Monitored != monitored || sh.MonitorNewItems != items || !reflect.DeepEqual(got, on) || !reflect.DeepEqual(flags, seasons) {
			t.Errorf("%s: episodes %v, seasons %v, show %+v", name, got, flags, sh)
		}
	}
	pass := func(watchlist string) {
		t.Helper()
		r.fakes.setWatchlist(watchlist)
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	pass(finished)
	// Episode 13 was deleted.
	check("followed", true, "all", []int{11, 12, 14, 15, 16, 17, 18, 19}, map[int]bool{1: true, 2: true, 3: true})
	var commands []struct{ Name string }
	r.sonarr.call(t, http.MethodGet, "command", nil, &commands)
	searches := 0
	for _, c := range commands {
		if c.Name == "SeasonSearch" {
			searches++
		}
	}
	if searches != 3 {
		t.Errorf("Sonarr has %d season searches, want 3", searches)
	}
	if err := s.SetWants(t.Context(), 2, []int{2}, true); err != nil {
		t.Fatal(err)
	}
	pass(finished)
	check("what the user chose stays", true, "all", []int{14, 15, 16, 19}, map[int]bool{1: false, 2: true, 3: true})
	pass(other)
	check("left, with a season asked for", true, "none", []int{14, 15, 16}, map[int]bool{1: false, 2: false, 3: false})
}
