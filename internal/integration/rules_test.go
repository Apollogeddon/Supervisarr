package integration

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
)

// The rules are set in the real apps, which must then have nothing that differs. Whatever isn't in the rules stays.
func TestSetsTheRulesInRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	media := t.TempDir()
	r := rig{fakes: startFakes(t)}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	theirs := map[string]any{"name": "Theirs", "includeCustomFormatWhenRenaming": true, "specifications": []any{
		map[string]any{"name": "x", "implementation": arr.TitleTest, "negate": false, "required": false, "fields": []any{map[string]any{"name": "value", "value": "x265"}}},
	}}
	for _, a := range []*app{r.radarr, r.sonarr} {
		if code := a.call(t, http.MethodPost, "customformat", theirs, nil); code != http.StatusCreated {
			t.Fatal(a.name, code)
		}
	}
	yes, no, stop, least, wait, streams := true, false, 150, -1000, 6*time.Hour, 90*time.Minute
	web := config.Values{"WEBRip-1080p", "WEBDL-1080p"}
	profiles := func(remux string) config.AppQuality {
		return config.AppQuality{
			Profiles: []config.Profile{
				{Name: "Any", Equal: append(slices.Clone(web), "Bluray-1080p"), Leave: config.Values{remux}},
				{Name: "Best", Equal: web, Better: config.Values{"Bluray-1080p"}, Leave: config.Values{remux}},
				{Name: "One", Equal: config.Values{"WEBDL-1080p"}},
			},
			Sizes: map[string]config.Size{"Bluray-1080p": {Min: 1, Preferred: 30, Max: 200}, "WEBDL-1080p": {Min: 2, Preferred: 25}},
		}
	}
	cfg := r.config(false, config.Stream)
	r.fakes.setWatchlist()
	cfg.Quality = config.Quality{
		Manage: config.ManagePreview, Upgrades: &no, StopAt: &stop, Least: &least, ScoreRepacks: &yes, StayDeleted: &yes, Wait: &wait, StreamWait: &streams,
		Radarr: profiles("Remux-1080p"), Sonarr: profiles("Bluray-1080p Remux"),
		Formats: []config.Format{
			{Name: "Good Group", Score: 200, Title: config.Values{`\b(GOOD|BETTER)\b`}, NotTitle: config.Values{"BAD", `(?<!x)WORSE`}},
			{Name: "Two Titles", Score: 5, Title: config.Values{"one", "two"}},
			{Name: "Dub Only", Score: -400, Languages: config.Values{"English"}, NotLanguages: config.Values{"Original"}},
			{Name: "Asian", Score: 30, Group: config.Values{"^GRP$"}, Languages: config.Values{"japanese", "Korean"}},
		},
	}
	dir := t.TempDir()
	differ := func(when string, want bool) {
		t.Helper()
		for _, a := range r.start(t, cfg, t.TempDir()).QualityRules(t.Context()).Apps {
			if a.Err != nil || (len(a.Differences) > 0) != want {
				t.Errorf("%s: %s has %+v, %v", when, a.Name, a.Differences, a.Err)
			}
			t.Logf("%s: %s: %+v", when, a.Name, a.Differences)
		}
	}
	pass := func() {
		t.Helper()
		if err := r.start(t, cfg, dir).Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	differ("after a preview", true)
	cfg.Quality.Manage = config.ManageOn
	cfg.DryRun = true
	pass()
	differ("after a dry run", true)
	cfg.DryRun = false
	pass()
	differ("once set", false)
	for _, a := range []*app{r.radarr, r.sonarr} {
		var formats []map[string]any
		a.call(t, http.MethodGet, "customformat", nil, &formats)
		if len(formats) != 5 || formats[0]["includeCustomFormatWhenRenaming"] != true {
			t.Errorf("%s has %v", a.name, formats)
		}
		var all []map[string]any
		a.call(t, http.MethodGet, "qualityprofile", nil, &all)
		all[0]["cutoffFormatScore"] = 10
		a.call(t, http.MethodPut, "qualityprofile/1", all[0], nil)
	}
	differ("after someone changed them", true)
	cfg.Quality.Formats[0].Score = 210
	pass()
	differ("once put back", false)
}
