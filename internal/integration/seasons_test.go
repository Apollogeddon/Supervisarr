package integration

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// A season that changes takes its episodes along in Sonarr, so only the real one shows which of them end up on.
func TestChoosesSeasonsInRealSonarr(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	media := t.TempDir()
	r := rig{fakes: startFakes(t)}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv"))
	r.sonarr.exec(t, `UPDATE "Series" SET "Tags" = '[]'`)
	r.sonarr.exec(t, `UPDATE "Episodes" SET "AirDateUtc" = '2099-01-01 00:00:00Z', "AirDate" = '2099-01-01' WHERE "Id" = 19`)
	s, _ := r.supervisor(t, false, config.Stream)

	for _, c := range []struct {
		name    string
		seasons []int
		fresh   bool
		on      []int
		flags   map[int]bool
		items   string
	}{
		{"nothing new", []int{1, 2, 3}, false, []int{11, 12, 13, 14, 15, 16, 17, 18}, map[int]bool{1: true, 2: true, 3: false}, "none"},
		{"only new", nil, true, []int{19}, map[int]bool{1: false, 2: false, 3: true}, "all"},
		{"a season again", []int{2}, true, []int{14, 15, 16, 19}, map[int]bool{1: false, 2: true, 3: true}, "all"},
		{"nothing", nil, false, nil, map[int]bool{1: false, 2: false, 3: false}, "none"},
	} {
		if err := s.SetWants(t.Context(), 2, c.seasons, c.fresh); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var episodes []struct {
			ID        int
			Monitored bool
		}
		r.sonarr.call(t, http.MethodGet, "episode?seriesId=2", nil, &episodes)
		var on []int
		for _, e := range episodes {
			if e.Monitored {
				on = append(on, e.ID)
			}
		}
		var show struct {
			Monitored       bool
			MonitorNewItems string
			Seasons         []struct {
				SeasonNumber int
				Monitored    bool
			}
		}
		r.sonarr.call(t, http.MethodGet, "series/2", nil, &show)
		flags := map[int]bool{}
		for _, one := range show.Seasons {
			flags[one.SeasonNumber] = one.Monitored
		}
		if !reflect.DeepEqual(on, c.on) || !reflect.DeepEqual(flags, c.flags) || show.MonitorNewItems != c.items || show.Monitored != (len(c.on) > 0) {
			t.Errorf("%s: episodes %v, seasons %v, show %+v", c.name, on, flags, show)
		}
		d, err := s.Kept(t.Context(), "series", 2)
		if err != nil || d.Wants.New != c.fresh {
			t.Errorf("%s: says %+v, %v", c.name, d.Wants, err)
		}
		for _, one := range d.Wants.Seasons {
			picked := false
			for _, n := range c.seasons {
				picked = picked || n == one.Number
			}
			if one.On != picked {
				t.Errorf("%s: says %+v", c.name, one)
			}
		}
	}
}
