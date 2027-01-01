package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const aProwlarr = "prowlarr: {url: http://p, api_key: prowlarr-secret}\n"

func withIndexers(t *testing.T, yaml string) *fakeSource {
	t.Helper()
	one := supervisor.SetIndexer{Indexer: config.Indexer{Name: "Example One", Definition: "one", For: config.ForNotAnime}, Addresses: []string{"https://a.example", "https://b.example"}, There: true}
	rests := supervisor.SetIndexer{Indexer: config.Indexer{Name: "Example Two", Searches: config.SeasonPacks}, There: true, Until: time.Now().Add(2 * time.Hour)}
	off := supervisor.SetIndexer{Indexer: config.Indexer{Name: "Example Three", Off: true}, There: true}
	lost := supervisor.SetIndexer{Indexer: config.Indexer{Name: "Example Four"}, Listed: true, Fault: "it needs a solver"}
	return &fakeSource{
		settings: configured(t, yaml), indexers: []supervisor.SetIndexer{one, rests, off, lost}, fails: func(config.Indexer) error { return nil },
		sites: []arr.Site{{Definition: "five", Name: "Example Five", Privacy: "public", Addresses: []string{"https://five.example"}}, {Definition: "six", Name: "Example Six", Privacy: "private"}},
	}
}

func TestShowsIndexers(t *testing.T) {
	t.Parallel()
	_, body, _ := send(t, withIndexers(t, aProwlarr), get("/setup/indexers"))
	for _, want := range []string{"All but anime", "Back in 2 hours", "Turned off", "Can&#39;t be added", "It needs a solver", "Add new", `<option value="https://a.example" selected>`, "Retry", "Turn on"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q", want)
		}
	}
	if strings.Contains(body, "prowlarr-secret") || strings.Contains(body, "Set in the config file") {
		t.Error("shows the key, or a lock on what can be changed")
	}

	_, body, _ = send(t, withIndexers(t, "prowlarr: {url: http://p, api_key: k, manage: on, indexers: []}\ndry_run: false\n"), get("/setup/indexers"))
	if strings.Contains(body, "Change<") || strings.Contains(body, "Add new") || !strings.Contains(body, "Set in the config file") {
		t.Error("the config file's can be changed")
	}
	if _, body, _ = send(t, withIndexers(t, ""), get("/setup/indexers")); !strings.Contains(body, "prowlarr.url") || strings.Contains(body, "Example One") {
		t.Error("doesn't say how to connect Prowlarr")
	}
}

func TestChangesIndexers(t *testing.T) {
	t.Parallel()
	post := func(f *fakeSource, v url.Values) (int, string) {
		res, body, _ := send(t, f, form("/setup/indexers", v))
		return res.Code, body
	}
	f := withIndexers(t, aProwlarr)
	if code, _ := post(f, url.Values{"do": {"save"}, "name": {"Example One"}, "address": {"https://b.example"}, "for": {"anime"}, "searches": {"packs"}}); code != http.StatusSeeOther {
		t.Fatalf("saving gives %d", code)
	}
	got := f.settings.Prowlarr
	if len(got.Indexers) != 1 || got.Manage != config.ManagePreview || got.Indexers[0].Address != "https://b.example" || got.Indexers[0].For != config.ForAnime || got.Indexers[0].Searches != config.SeasonPacks {
		t.Errorf("saved %+v", got)
	}
	post(f, url.Values{"do": {"off"}, "name": {"Example One"}})
	if len(f.settings.Prowlarr.Indexers) != 1 || !f.settings.Prowlarr.Indexers[0].Off {
		t.Errorf("turning it off saved %+v", f.settings.Prowlarr.Indexers)
	}
	post(f, url.Values{"do": {"remove"}, "name": {"Example One"}})
	if f.asked != "remove Example One" || len(f.settings.Prowlarr.Indexers) != 0 {
		t.Errorf("removing it did %q and left %+v", f.asked, f.settings.Prowlarr.Indexers)
	}

	f = withIndexers(t, aProwlarr)
	f.refuse = supervisor.ErrDryRun
	if _, body := post(f, url.Values{"do": {"remove"}, "name": {"Example One"}}); !strings.Contains(body, "This is a dry run") || f.settings.Prowlarr.Indexers != nil {
		t.Error("a dry run removes")
	}
	f = withIndexers(t, aProwlarr)
	f.refuse = supervisor.ErrNotManaged
	if _, body := post(f, url.Values{"do": {"remove"}, "name": {"Example One"}}); !strings.Contains(body, "set up from here yet") || f.settings.Prowlarr.Indexers != nil {
		t.Error("removes before Prowlarr is set up")
	}
	// Another page saves one while this one is being tried out.
	f = withIndexers(t, aProwlarr)
	f.fails = func(config.Indexer) error {
		return f.ChangeIndexers(func(had []config.Indexer) []config.Indexer {
			return append(had, config.Indexer{Name: "Example Two"})
		})
	}
	post(f, url.Values{"do": {"add"}, "site": {"five"}})
	if got := f.settings.Prowlarr.Indexers; len(got) != 2 {
		t.Errorf("saving two at once leaves %+v", got)
	}
	f = withIndexers(t, "prowlarr: {url: http://p, api_key: k, indexers: []}\n")
	if code, _ := post(f, url.Values{"do": {"save"}, "name": {"Example One"}}); code != http.StatusUnprocessableEntity {
		t.Errorf("changing the config file's gives %d", code)
	}
}

func TestAddsIndexer(t *testing.T) {
	t.Parallel()
	f := withIndexers(t, "prowlarr: {url: http://p, api_key: k, solver: http://solver}\n")
	f.fails = func(i config.Indexer) error {
		if !i.Solver {
			return arr.Refusal("Blocked by CloudFlare Protection. See: 'https://wiki.example'")
		}
		return nil
	}
	_, body, _ := send(t, f, form("/setup/indexers", url.Values{"do": {"test"}, "site": {"five"}}))
	if !strings.Contains(body, "It works") || f.settings.Prowlarr.Indexers != nil {
		t.Errorf("a test says %q, or saves", body)
	}
	send(t, f, form("/setup/indexers", url.Values{"do": {"add"}, "site": {"five"}, "address": {"https://five.example"}, "searches": {"packs"}}))
	if got := f.settings.Prowlarr.Indexers; len(got) != 1 || !got[0].Solver || got[0].Definition != "five" || got[0].Name != "Example Five packs" {
		t.Errorf("added %+v", got)
	}

	f = withIndexers(t, aProwlarr)
	f.fails = func(config.Indexer) error {
		return arr.Refusal("Unable to connect to indexer. See: 'https://wiki.example'")
	}
	_, body, _ = send(t, f, form("/setup/indexers", url.Values{"do": {"add"}, "site": {"five"}}))
	if !strings.Contains(body, "wasn&#39;t added. Unable to connect to indexer.<") || f.settings.Prowlarr.Indexers != nil {
		t.Error("adds one that doesn't work")
	}
	for err, want := range map[error]string{
		errors.New("status 500"): "The log has the details", &url.Error{Op: "Post", URL: "http://p", Err: errors.New("no route")}: "took too long",
	} {
		if got := whyNot(err); !strings.Contains(got, want) || strings.Contains(got, "http") {
			t.Errorf("whyNot(%v) = %q", err, got)
		}
	}
	_, body, _ = send(t, f, form("/setup/indexers", url.Values{"do": {"add"}, "site": {"six"}}))
	if !strings.Contains(body, "needs an account") || f.settings.Prowlarr.Indexers != nil {
		t.Error("adds one that needs an account")
	}
}

func TestStartsSettingUp(t *testing.T) {
	t.Parallel()
	f := &fakeSource{settings: configured(t, "dry_run: false\n")}
	if _, body, _ := send(t, f, get("/setup")); !strings.Contains(body, "can set up Radarr and Sonarr") || !strings.Contains(body, `name="apps.manage" value="preview"`) {
		t.Error("doesn't offer it")
	}
	send(t, f, form("/setup", url.Values{"apps.manage": {"preview"}}))
	f.setUp = supervisor.SetUpState{Apps: []supervisor.AppRules{{Name: "Radarr", Differences: []arr.Difference{{Part: "Folder", What: "/films", To: "added"}}}, {Name: "Sonarr", Err: errors.New("down")}}}
	_, body, _ := send(t, f, get("/setup"))
	for _, want := range []string{"This is a preview", "What would change in Radarr", "/films", "Can&#39;t be compared", `name="apps.manage" value="on"`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q", want)
		}
	}
	send(t, f, form("/setup", url.Values{"apps.manage": {"on"}}))
	if _, body, _ = send(t, f, get("/setup")); strings.Contains(body, "What would change") {
		t.Error("still shows what would change")
	}
}

func TestExampleNames(t *testing.T) {
	t.Parallel()
	for format, want := range map[string]string{
		"": "Left alone", "{Movie Title} ({Release Year})": "Title (Year)", "Season {season:00}": "Season 01", "S{season:00}E{episode:00}": "S01E01", "{Edition Tags}": "Edition Tags",
	} {
		if got := exampleName(format); got != want {
			t.Errorf("exampleName(%q) = %q, not %q", format, got, want)
		}
	}
}

func TestSaysWhenProwlarrGetsIt(t *testing.T) {
	t.Parallel()
	for yaml, want := range map[string]string{
		"dry_run: false\n" + aProwlarr: "once you set it up", "dry_run: true\n" + aProwlarr: "This is a dry run",
		"dry_run: false\nprowlarr: {url: http://p, api_key: k, manage: on}\n": "in a moment",
	} {
		if _, body, _ := send(t, withIndexers(t, yaml), get("/setup/indexers?done=saved")); !strings.Contains(body, want) {
			t.Errorf("%s: no %q", yaml, want)
		}
	}
}
