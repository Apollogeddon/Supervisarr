package web

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestQualityPage(t *testing.T) {
	stop, least, no, wait := 150, -1000, false, 6*time.Hour
	rules := supervisor.QualityRules{
		Quality: config.Quality{
			Manage: config.ManagePreview, StopAt: &stop, Least: &least, Upgrades: &no, Wait: &wait,
			Radarr:  config.AppQuality{Profiles: []config.Profile{{Name: "Best", Equal: config.Values{"WEBRip-1080p", "WEBDL-1080p"}, Better: config.Values{"Bluray-1080p"}, Leave: config.Values{"Remux-1080p"}}}, Sizes: map[string]config.Size{"Bluray-1080p": {Max: 200}}},
			Formats: []config.Format{{Name: "Neutral"}, {Name: "Bad", Score: -10000}, {Name: "Fair", Score: 50}, {Name: "Poor", Score: -100}},
		},
		Apps: []supervisor.AppRules{{Name: "Radarr", Differences: []arr.Difference{{Part: "Fair", What: "format", To: "added"}}}, {Name: "Sonarr", Err: errors.New("a private address")}},
	}
	f := &fakeSource{rules: &rules}
	_, body, _ := send(t, f, get("/quality"))
	wants(t, "a preview", body, "This is a preview.", "<code>quality.manage: on</code>", "1 difference", "What would change in Radarr", "Can&#39;t be compared",
		"<dd>&#43;50</dd>", "<dd>\u2212100</dd>", "<dt>1st choice</dt>", "Kept if you have it", "&#43;150", "Never taken", "1080p Blu-ray remux", "up to 13 GB an hour", "6 hours", "Only when you swap")
	if strings.Contains(body, "Neutral") || strings.Contains(body, "10,000") || strings.Contains(body, "private") || strings.Count(body, "<li>1080p web copy<") != 1 {
		t.Error("shows what is of no use")
	}
	rules.Manage, rules.Apps = config.ManageOn, []supervisor.AppRules{{Name: "Radarr"}}
	if _, body, _ := send(t, f, get("/quality")); !strings.Contains(body, "Up to date") || !strings.Contains(body, "Put back each hour") || strings.Contains(body, "This is a") {
		t.Error("still a preview")
	}
	rules.DryRun = true
	if _, body, _ := send(t, f, get("/quality")); !strings.Contains(body, "This is a dry run.") {
		t.Error("doesn't say that it's a dry run")
	}
	if _, body, _ := send(t, f, get("/setup")); !strings.Contains(body, `href="/quality"`) {
		t.Error("no link from Setup")
	}
	if res, _, _ := send(t, &fakeSource{}, get("/quality")); res.Code != http.StatusNotFound {
		t.Errorf("when it's off: status %d", res.Code)
	}
}

func TestTiersSayHowLargeAFileMayBe(t *testing.T) {
	web := []string{"WEBRip-1080p", "WEBDL-1080p"}
	if got := tiers(web, nil); !slices.Equal(got, []tier{{"1080p web copy", ""}}) {
		t.Errorf("no limits: %+v", got)
	}
	// They go by one name, so the higher limit is the one to tell.
	if got := tiers(web, map[string]config.Size{"webdl-1080p": {Max: 100}, "WEBRip-1080p": {Max: 200}}); !slices.Equal(got, []tier{{"1080p web copy", "up to 13 GB an hour"}}) {
		t.Errorf("two limits: %+v", got)
	}
	if got := tiers(web, map[string]config.Size{"WEBDL-1080p": {Max: 100}}); !slices.Equal(got, []tier{{"1080p web copy", ""}}) {
		t.Errorf("one without: %+v", got)
	}
}
