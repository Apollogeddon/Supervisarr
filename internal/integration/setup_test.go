package integration

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// aSite is a definition for Prowlarr of a site that has one file of every kind.
const aSite = `---
id: example%[1]d
name: Example %[1]d
description: "Made up"
language: en-US
type: public
encoding: UTF-8
links: [%[2]s]
caps:
  categorymappings:
    - {id: 1, cat: Movies, desc: Films}
    - {id: 2, cat: TV/HD, desc: Shows}
  modes: {search: [q], tv-search: [q, season, ep], movie-search: [q]}
settings:
  - {name: sorted, type: checkbox, label: Sorted, default: true}
search:
  paths: [{path: list}]
  rows: {selector: tr}
  fields:
    category: {selector: td.kind}
    title: {selector: td.title}
    details: {selector: a, attribute: href}
    download: {selector: a, attribute: href}
    size: {text: 1 GB}
    seeders: {text: 20}
    leechers: {text: 1}
    date: {text: now}
`

// startSites serves the sites, a solver, and a Plex that is only told of files, by those with the token.
func startSites(t *testing.T, token *atomic.Value, down *atomic.Bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/list", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<table><tr><td class="kind">1</td><td class="title">Low.Tide.2020.1080p.WEB.x264-ALPHA</td><td><a href="/a.torrent">x</a></td></tr>
<tr><td class="kind">2</td><td class="title">Far.Shore.S01E01.1080p.WEB.x264-ALPHA</td><td><a href="/b.torrent">x</a></td></tr></table>`))
	})
	mux.HandleFunc("/v1", func(w http.ResponseWriter, r *http.Request) {
		var asked struct{ URL string }
		_ = json.NewDecoder(r.Body).Decode(&asked)
		page := httptest.NewRecorder()
		mux.ServeHTTP(page, httptest.NewRequestWithContext(r.Context(), http.MethodGet, "/list", nil))
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "message": "", "version": "3.3.21", "solution": map[string]any{
			"url": asked.URL, "status": 200, "headers": map[string]string{"content-type": "text/html"}, "response": page.Body.String(), "cookies": []any{}, "userAgent": "x",
		}})
	})
	mux.HandleFunc("/identity", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"MediaContainer":{"version":"1.43.0.0","machineIdentifier":"m"}}`))
	})
	mux.HandleFunc("/library/sections", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"MediaContainer":{"Directory":[{"key":"1","type":"movie","title":"Films","Location":[{"id":1,"path":"/films"}]},{"key":"2","type":"show","title":"Shows","Location":[{"id":2,"path":"/shows"}]}]}}`))
	})
	mux.HandleFunc("/:/prefs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"MediaContainer":{"Setting":[]}}`))
	})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() && (r.URL.Path == "/list" || r.URL.Path == "/v1") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if has := cmp.Or(r.Header.Get("X-Plex-Token"), r.FormValue("X-Plex-Token")); has != token.Load() && strings.HasPrefix(r.URL.Path, "/library/") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

// Three empty apps are set up from the configuration, after which nothing differs, and what was there stays.
func TestSetsUpRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	var token atomic.Value
	var down atomic.Bool
	token.Store("token")
	sites, media := startSites(t, &token, &down), t.TempDir()
	r := rig{fakes: startFakes(t)}
	started := make(chan error, 1)
	var p *app
	dir := t.TempDir()
	custom := filepath.Join(dir, "data", "Definitions", "Custom")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(custom, fmt.Sprintf("example%d.yml", i+1)), fmt.Appendf(nil, aSite, i+1, sites.URL+"/"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	go func() {
		var err error
		p, err = start(t, prowlarr, dir)
		started <- err
	}()
	r.radarr, r.sonarr = startApps(t)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	r.fakes.setWatchlist()
	films, shows := filepath.Join(media, "films"), filepath.Join(media, "shows")
	for _, at := range []string{films, shows} {
		if err := os.MkdirAll(at, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	hour, yes, minute, none, week, limit := time.Hour, true, 90*time.Second, false, 7, 50
	cfg := r.config(false, config.Download)
	cfg.Plex.URL, cfg.Plex.Token = sites.URL, "token"
	cfg.Torrent = config.Torrent{URL: r.fakes.url, Username: "user", Password: "password"}
	setPassword := func(to string) {
		r.fakes.mu.Lock()
		defer r.fakes.mu.Unlock()
		r.fakes.password = to
	}
	setPassword(cfg.Torrent.Password)
	cfg.Radarr.RootFolder, cfg.Sonarr.RootFolder = films, shows
	cfg.Apps = config.Apps{Manage: config.ManagePreview, NewReleases: &hour, BlockPrograms: &yes, MaxSizeGB: &limit, FilmDelayDays: &week, BurnedInSubtitles: &none, Region: "AU", Names: config.Names{
		Film: "{Movie Title} ({Release Year})", FilmFolder: "{Movie Title} ({Release Year})", Episode: "S{season:00}E{episode:00}", ShowFolder: "{Series Title}", SeasonFolder: "Season {season:00}", SpecialsFolder: "Season 00",
	}}
	cfg.Prowlarr = config.Prowlarr{URL: p.url, APIKey: apiKey, Manage: config.ManagePreview, Solver: sites.URL, SolverTimeout: &minute, Indexers: []config.Indexer{
		{Name: "Example One", Definition: "example1", For: config.ForAnime},
		{Name: "Example Two", Definition: "example2", For: config.ForNotAnime, Solver: true},
		{Name: "Example Packs", Definition: "example3", For: config.ForNotAnime, Searches: config.SeasonPacks, Priority: 24, Settings: map[string]any{"sorted": false}},
	}}
	data := t.TempDir()
	pass := func() *supervisor.Supervisor {
		t.Helper()
		s := r.start(t, cfg, data)
		// The preview adds no folders, which the rest of a pass needs.
		if err := s.Pass(t.Context()); err != nil && cfg.Apps.Manage == config.ManageOn {
			t.Fatal(err)
		}
		return s
	}
	differ := func(s *supervisor.Supervisor) (out []string) {
		t.Helper()
		for _, state := range []supervisor.SetUpState{s.SetUpState(t.Context()), s.ProwlarrState(t.Context())} {
			for _, a := range state.Apps {
				if a.Err != nil {
					t.Errorf("%s: %v", a.Name, a.Err)
				}
				for _, d := range a.Differences {
					out = append(out, fmt.Sprintf("%s: %+v", a.Name, d))
				}
			}
		}
		return out
	}
	indexers := func(a *app) (out []string) {
		var all []struct {
			Name string `json:"name"`
			Tags []int  `json:"tags"`
		}
		a.call(t, http.MethodGet, "indexer", nil, &all)
		for _, i := range all {
			out = append(out, fmt.Sprintf("%s %d", i.Name, len(i.Tags)))
		}
		slices.Sort(out)
		return out
	}

	if found := differ(pass()); len(found) < 20 || len(indexers(p)) != 0 {
		t.Errorf("a preview leaves %d differences and %v", len(found), indexers(p))
	}
	cfg.Apps.Manage, cfg.Prowlarr.Manage = config.ManageOn, config.ManageOn
	// Prowlarr adds its indexers to the others in its own time, and those get their tags after that.
	var left []string
	var s *supervisor.Supervisor
	for range 20 {
		s = pass()
		if left = differ(s); len(left) == 0 && len(indexers(r.radarr)) == 3 && len(indexers(r.sonarr)) == 3 {
			break
		}
		time.Sleep(time.Second)
	}
	if len(left) > 0 {
		t.Errorf("still differs: %s", strings.Join(left, "\n"))
	}
	want := []string{"Example One (Prowlarr) 1", "Example Packs (Prowlarr) 1", "Example Two (Prowlarr) 1"}
	for _, a := range []*app{r.radarr, r.sonarr} {
		if got := indexers(a); !slices.Equal(got, want) {
			t.Errorf("%s has %v", a.name, got)
		}
	}

	// A setting that an app doesn't have is passed over, so look that they have these.
	for _, one := range []struct {
		app             *app
		path, key, want string
	}{
		{r.radarr, "config/indexer", "maximumSize", "51200"},
		{r.sonarr, "config/indexer", "maximumSize", "51200"},
		{r.radarr, "config/indexer", "availabilityDelay", "7"},
		{r.radarr, "config/indexer", "allowHardcodedSubs", "false"},
		{r.sonarr, "config/naming", "specialsFolderFormat", "Season 00"},
	} {
		var has map[string]any
		one.app.call(t, http.MethodGet, one.path, nil, &has)
		if got := fmt.Sprint(has[one.key]); got != one.want {
			t.Errorf("%s has %s %q, not %q", one.app.name, one.key, got, one.want)
		}
	}

	all, err := s.SetIndexers(t.Context())
	if err != nil || len(all) != 3 || !all[2].There || all[2].Fault != "" || !all[2].Listed {
		t.Errorf("has %+v, %v", all, err)
	}
	if err := s.TryIndexer(t.Context(), cfg.Prowlarr.Indexers[1]); err != nil {
		t.Errorf("trying one: %v", err)
	}
	known, err := s.Sites(t.Context())
	if i := slices.IndexFunc(known, func(s arr.Site) bool { return s.Definition == "example1" }); err != nil || i < 0 || known[i].Holds() != "films and shows" || known[i].Privacy != "public" {
		t.Errorf("the site isn't among %d, %v", len(known), err)
	}

	// Prowlarr can mix up the addresses that it gives the apps.
	var theirs []map[string]any
	r.radarr.call(t, http.MethodGet, "indexer", nil, &theirs)
	field := func(of map[string]any, name string) map[string]any {
		for _, one := range of["fields"].([]any) {
			if f := one.(map[string]any); f["name"] == name {
				return f
			}
		}
		return nil
	}
	// Also while a site is down, when the app takes no change from Prowlarr.
	for _, off := range []bool{false, true} {
		down.Store(off)
		r.radarr.call(t, http.MethodGet, "indexer", nil, &theirs)
		right := map[string]any{}
		for _, name := range []string{"baseUrl", "categories"} {
			right[name] = field(theirs[0], name)["value"]
		}
		field(theirs[0], "baseUrl")["value"] = field(theirs[1], "baseUrl")["value"]
		field(theirs[0], "categories")["value"] = []int{2000}
		r.radarr.call(t, http.MethodPut, fmt.Sprintf("indexer/%v?forceSave=true", theirs[0]["id"]), theirs[0], nil)
		if got := strings.Join(differ(s), "\n"); strings.Count(got, "What:searches ") != 1 {
			t.Errorf("with a wrong address it says %s", got)
		}
		if left := differ(pass()); len(left) > 0 {
			t.Errorf("site down %v: differs after putting the address right: %v", off, left)
		}
		r.radarr.call(t, http.MethodGet, "indexer", nil, &theirs)
		for name, want := range right {
			if got := field(theirs[0], name)["value"]; !reflect.DeepEqual(got, want) {
				t.Errorf("site down %v: %s is %v, was %v", off, name, got, want)
			}
		}
	}
	down.Store(false)

	// The apps hide the passwords that they have for each other, so that one has changed only shows when it's tried.
	setPassword("another")
	token.Store("another")
	cfg.Torrent.Password, cfg.Plex.Token = "another", "another"
	s = r.start(t, cfg, data)
	if got := strings.Join(differ(s), "\n"); strings.Count(got, "the new one") != 4 || strings.Count(got, "\n") != 3 || strings.Contains(got, "another") {
		t.Errorf("after the passwords changed it says %s", got)
	}
	if left := differ(pass()); len(left) > 0 {
		t.Errorf("differs after renewing the passwords: %v", left)
	}
	var links []map[string]any
	p.call(t, http.MethodGet, "applications", nil, &links)
	for _, link := range links {
		for _, field := range link["fields"].([]any) {
			if f := field.(map[string]any); f["name"] == "apiKey" {
				f["value"] = strings.Repeat("0", 32)
			}
		}
		p.call(t, http.MethodPut, fmt.Sprintf("applications/%v?forceSave=true", link["id"]), link, nil)
	}
	if got := differ(s); len(links) != 2 || len(got) != 2 {
		t.Errorf("with the wrong keys in %d it says %v", len(links), got)
	}
	if left := differ(pass()); len(left) > 0 {
		t.Errorf("differs after renewing the keys: %v", left)
	}

	// One that is taken out is turned off, and one that isn't supervisarr's stays as it is.
	cfg.Prowlarr.Indexers = cfg.Prowlarr.Indexers[:2]
	s = pass()
	if all, err = s.SetIndexers(t.Context()); err != nil || len(all) != 3 || !all[2].Off || all[2].Listed || all[0].Off {
		t.Errorf("after taking one out: %+v, %v", all, err)
	}
	if left := differ(s); len(left) > 0 {
		t.Errorf("differs after taking one out: %v", left)
	}
	if err := s.RemoveIndexer(t.Context(), "Example Packs"); err != nil || len(indexers(p)) != 2 {
		t.Errorf("removing one leaves %v, %v", indexers(p), err)
	}
}
