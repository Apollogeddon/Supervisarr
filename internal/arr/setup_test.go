package arr

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// anApp answers with what it has by path, and keeps what is sent.
func anApp(t *testing.T, has map[string]string) (address string, sent func() string) {
	t.Helper()
	var all []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
		if r.Method == http.MethodGet {
			body, ok := has[path]
			if !ok {
				body = "[]"
			}
			if strings.HasPrefix(path, "command/") {
				body = `{"status": "completed"}`
			}
			_, _ = fmt.Fprint(w, body)
			return
		}
		var body any
		_ = json.NewDecoder(r.Body).Decode(&body)
		text, _ := json.Marshal(body)
		all = append(all, r.Method+" "+path+" "+string(text))
		_, _ = fmt.Fprint(w, `{"id": 9}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() string { return strings.Join(all, "\n") }
}

const aNaming = `{"id": 1, "renameMovies": true}`

func aClient(name, host string) string {
	return fmt.Sprintf(`[{"id": 3, "name": %q, "implementation": "QBittorrent", "enable": true, "removeCompletedDownloads": true, "fields": [
		{"name": "host", "value": %q}, {"name": "port", "value": 80}, {"name": "urlBase"}, {"name": "useSsl", "value": false}, {"name": "password", "value": "********"}, {"name": "movieCategory", "value": "radarr"}]}]`, name, host)
}

func TestLeavesAnotherClientAlone(t *testing.T) {
	t.Parallel()
	want := Setup{Client: &TorrentClient{URL: "http://new", Password: "secret"}}
	at, sent := anApp(t, map[string]string{"config/naming": aNaming, "downloadclient": aClient("Seedbox", "old")})
	if err := NewRadarr(at, "k").SetUp(t.Context(), want); err == nil || sent() != "" {
		t.Errorf("the user's own: %v, and sends %s", err, sent())
	}
	// Its own goes along to the new address, with the password for that.
	at, sent = anApp(t, map[string]string{"config/naming": aNaming, "downloadclient": aClient(torrentClientName, "old")})
	if err := NewRadarr(at, "k").SetUp(t.Context(), want); err != nil || !strings.Contains(sent(), `"value":"new"`) || !strings.Contains(sent(), `"value":"secret"`) {
		t.Errorf("its own: %v, and sends %s", err, sent())
	}
}

func TestSaysLimitsAsTheyAre(t *testing.T) {
	t.Parallel()
	hour, gb := time.Hour, 1000
	want := Setup{NewReleases: &hour, MaxSizeGB: &gb}
	at, _ := anApp(t, map[string]string{"config/indexer": `{"id": 1, "rssSyncInterval": 15, "maximumSize": 0}`})
	found, err := NewRadarr(at, "k").SetupDifferences(t.Context(), want)
	if got := fmt.Sprint(found); err != nil || got != "[{New releases largest no limit 1000 GB} {New releases read every 15 min 1 h}]" {
		t.Errorf("got %s, %v", got, err)
	}
	at, _ = anApp(t, map[string]string{"config/indexer": `{"id": 1, "rssSyncInterval": 60, "maximumSize": 1024000}`})
	if found, err := NewRadarr(at, "k").SetupDifferences(t.Context(), want); err != nil || len(found) != 0 {
		t.Errorf("once set it still differs: %v, %v", found, err)
	}
}

func TestTagsOfTheUserStay(t *testing.T) {
	t.Parallel()
	app := func(rules, used string) map[string]string {
		return map[string]string{
			"config/naming": `{"id": 1, "renameEpisodes": true}`, "tag": `[{"id": 1, "label": "anime"}, {"id": 2, "label": "general"}]`, "autotagging": rules,
			"tag/detail/1": used, "tag/detail/2": `{"id": 2}`, "series": `[{"tags": [1]}]`,
			"indexer": `[{"id": 5, "name": "example one (Prowlarr)", "protocol": "torrent", "tags": [2], "fields": []}]`,
		}
	}
	want := Setup{SearchedFor: map[string]SearchedFor{"Example One (Prowlarr)": Anime}}
	at, sent := anApp(t, app(`[]`, `{"id": 1, "seriesIds": [4]}`))
	if err := NewSonarr(at, "k").SetUp(t.Context(), want); err == nil || sent() != "" {
		t.Errorf("a tag in use: %v, and sends %s", err, sent())
	}
	// One that nothing uses may be left from before, and the name of an indexer can have other capitals.
	at, sent = anApp(t, app(`[]`, `{"id": 1, "seriesIds": []}`))
	if err := NewSonarr(at, "k").SetUp(t.Context(), want); err != nil || !strings.Contains(sent(), "POST autotagging") || !strings.Contains(sent(), `"tags":[1]}`) || !strings.Contains(sent(), "PUT indexer/5") {
		t.Errorf("its own: %v, and sends %s", err, sent())
	}
}

func TestIndexersKeepWhatIsTheirs(t *testing.T) {
	t.Parallel()
	app := map[string]string{
		"appprofile": `[{"id": 1, "enableRss": true, "enableAutomaticSearch": true, "enableInteractiveSearch": true}, {"id": 2, "name": "Mine", "enableRss": true, "enableAutomaticSearch": true, "enableInteractiveSearch": true}]`,
		"tag":        `[{"id": 7, "label": "supervisarr"}]`,
		"indexer": `[{"id": 5, "name": "Example One", "definitionName": "one", "enable": true, "priority": 25, "appProfileId": 2, "tags": [],
			"fields": [{"name": "apikey", "value": "********"}, {"name": "pass", "value": "old-secret"}]}]`,
	}
	want := ProwlarrSetup{Listed: true, Indexers: []IndexerSetup{{Name: "Example One", Definition: "one", Settings: map[string]any{"apikey": "top-secret", "pass": "new-secret"}}}}
	at, sent := anApp(t, app)
	p := NewProwlarr(at, "k")
	found, err := p.SetupDifferences(t.Context(), want)
	if got := fmt.Sprint(found); err != nil || len(found) != 2 || strings.Contains(got, "secret") {
		t.Errorf("says %s, %v", got, err)
	}
	if err := p.SetUp(t.Context(), want); err != nil || !strings.Contains(sent(), `"appProfileId":2`) || !strings.Contains(sent(), "new-secret") {
		t.Errorf("sends %s, %v", sent(), err)
	}
}

func TestLeavesAnotherLinkAlone(t *testing.T) {
	t.Parallel()
	link := func(name string) map[string]string {
		return map[string]string{"applications": fmt.Sprintf(`[{"id": 1, "name": %q, "implementation": "Radarr", "syncLevel": "fullSync", "fields": [{"name": "baseUrl", "value": "http://old"}, {"name": "prowlarrUrl", "value": "http://p"}, {"name": "apiKey", "value": "********"}]}]`, name)}
	}
	want := ProwlarrSetup{Address: "http://p", Apps: []LinkedApp{{"Radarr", "http://new", "new-key"}}}
	at, sent := anApp(t, link("Radarr 4K"))
	if err := NewProwlarr(at, "k").SetUp(t.Context(), want); err == nil || sent() != "" {
		t.Errorf("another: %v, and sends %s", err, sent())
	}
	at, sent = anApp(t, link("Radarr"))
	if err := NewProwlarr(at, "k").SetUp(t.Context(), want); err != nil || !strings.Contains(sent(), "http://new") || !strings.Contains(sent(), "new-key") {
		t.Errorf("its own: %v, and sends %s", err, sent())
	}
}

func TestFindsTheSolverInAnotherCase(t *testing.T) {
	t.Parallel()
	at, sent := anApp(t, map[string]string{"indexerproxy": `[{"id": 1, "name": "Mine", "implementation": "Flaresolverr", "tags": [4], "fields": [
		{"name": "host", "value": "http://localhost:8191"}, {"name": "requestTimeout", "value": 60}]}]`})
	minute := time.Minute
	want := ProwlarrSetup{Solver: "http://localhost:8191/", SolverTimeout: &minute}
	if err := NewProwlarr(at, "k").SetUp(t.Context(), want); err != nil || sent() != "" {
		t.Errorf("%v, and sends %s", err, sent())
	}
}

// keeping is an app that has a password for another, which it only ever shows as hidden.
func keeping(t *testing.T, path, field, item, has, good string) (address string, now func() string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, at, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
		if r.Method == http.MethodGet {
			reply, ok := map[string]string{"config/naming": aNaming, path: item}[at]
			if !ok {
				reply = "[]"
			}
			if strings.HasPrefix(at, "command/") {
				reply = `{"status": "completed"}`
			}
			_, _ = fmt.Fprint(w, reply)
			return
		}
		var body object
		_ = json.NewDecoder(r.Body).Decode(&body)
		sent, _ := fieldOf(body, field)
		if sent == hidden {
			sent = has
		}
		switch {
		case strings.HasSuffix(at, "/test"):
			if category, _ := fieldOf(body, "movieCategory"); text(category) != "" {
				t.Error("trying it out could add a category")
			}
			if good == "" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `[{"isWarning": true}, {"isWarning": %t}]`, sent == good)
		case r.Method == http.MethodPut:
			has = text(sent)
		case at == "command":
			_, _ = fmt.Fprint(w, `{"id": 9}`)
		default:
			t.Errorf("sends %s %s", r.Method, at)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() string { return has }
}

func TestRenewsAPasswordThatChanged(t *testing.T) {
	t.Parallel()
	client := aClient("Seedbox", "box")
	link := `[{"id": 1, "name": "Films", "implementation": "Radarr", "syncLevel": "fullSync", "fields": [{"name": "baseUrl", "value": "http://films"}, {"name": "prowlarrUrl", "value": "http://p"}, {"name": "apiKey", "value": "********"}]}]`
	plex := `[{"id": 1, "name": "Mine", "implementation": "PlexServer", "onDownload": true, "onUpgrade": true, "onRename": true, "fields": [{"name": "host", "value": "plex"}, {"name": "port", "value": 80}, {"name": "updateLibrary", "value": true}, {"name": "authToken", "value": "********"}]}]`
	for name, test := range map[string]struct {
		path, field, item, has, good, want string
		says                               string
		works, away                        bool
	}{
		"a client":               {"downloadclient", "password", client, "old-secret", "new-secret", "new-secret", "[{Torrent client password  the new one}]", false, false},
		"Plex":                   {"notification", "authToken", plex, "old-secret", "new-secret", "new-secret", "[{Plex token  the new one}]", false, false},
		"an app in Prowlarr":     {"applications", "apiKey", link, "old-secret", "new-secret", "new-secret", "[{Radarr key  the new one}]", false, false},
		"one that is good":       {"downloadclient", "password", client, "new-secret", "new-secret", "new-secret", "[]", false, false},
		"neither is good":        {"downloadclient", "password", client, "old-secret", "another", "old-secret", "[]", false, false},
		"supervisarr gets in":    {"downloadclient", "password", client, "old-secret", "another", "new-secret", "[{Torrent client password  the new one}]", true, false},
		"the client is away":     {"downloadclient", "password", client, "old-secret", "", "old-secret", "[]", true, true},
		"one that isn't hidden":  {"downloadclient", "password", strings.ReplaceAll(client, hidden, "old-secret"), "old-secret", "", "new-secret", "[{Torrent client password  the new one}]", false, false},
		"the same, as it should": {"downloadclient", "password", strings.ReplaceAll(client, hidden, "new-secret"), "new-secret", "", "new-secret", "[]", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			at, now := keeping(t, test.path, test.field, test.item, test.has, test.good)
			var compare func() ([]Difference, error)
			var setUp func() error
			if test.path == "applications" {
				p, want := NewProwlarr(at, "k"), ProwlarrSetup{Address: "http://p", Apps: []LinkedApp{{"Radarr", "http://films", "new-secret"}}}
				compare, setUp = func() ([]Difference, error) { return p.SetupDifferences(t.Context(), want) }, func() error { return p.SetUp(t.Context(), want) }
			} else {
				c, want := NewRadarr(at, "k"), Setup{Client: &TorrentClient{URL: "http://box", Password: "new-secret", Works: func(context.Context) bool { return test.works }}}
				if test.path == "notification" {
					want = Setup{Plex: &PlexLink{"http://plex", "new-secret"}}
				}
				compare, setUp = func() ([]Difference, error) { return c.SetupDifferences(t.Context(), want) }, func() error { return c.SetUp(t.Context(), want) }
			}
			found, err := compare()
			if got := fmt.Sprint(append([]Difference{}, found...)); (err != nil) != test.away || got != test.says || now() != test.has {
				t.Errorf("says %s, %v, and it has %s", got, err, now())
			}
			if err := setUp(); (err != nil) != test.away || now() != test.want {
				t.Errorf("has %s, %v", now(), err)
			}
		})
	}
}

func TestIndexersSearchTheirOwnSite(t *testing.T) {
	t.Parallel()
	at, sent := anApp(t, map[string]string{
		"indexer": `[{"id": 7, "name": "One"}, {"id": 9, "name": "Three"}, {"id": 8, "name": "Two", "capabilities": {"categories": [
			{"id": 2000}, {"id": 5000, "subCategories": [{"id": 5040}, {"id": 5045}, {"id": 5070}]}]}}]`,
		"applications": `[{"implementation": "Radarr"}, {"implementation": "Sonarr", "fields": [
			{"name": "syncCategories", "value": [5045, 5000, 5030]}, {"name": "animeSyncCategories", "value": [5070]}]}]`,
	})
	p := NewProwlarr(at, "k")
	p.pause = 0

	// How many of the first changes are undone by Prowlarr, which is still passing on the one before.
	for undone, holds := range map[int]bool{0: true, 1: true, 99: false} {
		has := `[
			{"id": 1, "name": "One (Prowlarr)", "fields": [{"name": "baseUrl", "value": "http://p:9696/7/"}]},
			{"id": 2, "name": "Two (Prowlarr)", "fields": [{"name": "baseUrl", "value": "http://p:9696/%s/"}, {"name": "categories", "value": [%s]}, {"name": "animeCategories", "value": []}]},
			{"id": 3, "name": "Gone (Prowlarr)", "fields": [{"name": "baseUrl", "value": "http://p:9696/3/"}]},
			{"id": 4, "name": "Two", "fields": [{"name": "baseUrl", "value": "http://elsewhere/"}]}]`
		now, last, puts := fmt.Sprintf(has, "7", "5000"), "", 0
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPut:
				body, _ := io.ReadAll(r.Body)
				last = r.URL.Path + "?" + r.URL.RawQuery + " " + string(body)
				if puts++; puts > undone {
					now = fmt.Sprintf(has, "8", "5000,5045")
				}
				_, _ = fmt.Fprint(w, "{}")
			case strings.HasSuffix(r.URL.Path, "config/naming"):
				_, _ = fmt.Fprint(w, `{"renameEpisodes": true}`)
			default:
				_, _ = fmt.Fprint(w, now)
			}
		}))
		defer app.Close()
		client := &NewSonarr(app.URL, "k").Client
		found, err := p.Astray(t.Context(), client)
		if got := fmt.Sprint(found); err != nil || got != "[{Indexer Two searches One Two}]" {
			t.Errorf("got %s, %v", got, err)
		}
		if err := p.Straighten(t.Context(), client); (err == nil) != holds {
			t.Errorf("undone %d times: %v", undone, err)
		}
		for _, want := range []string{"indexer/2?forceSave=true", `"http://p:9696/8/"`, `"value":[5000,5045]`, `"value":[5070]`} {
			if !strings.Contains(last, want) {
				t.Errorf("sends %s without %s", last, want)
			}
		}
	}
	if err := p.Sync(t.Context()); err != nil || !strings.Contains(sent(), "ApplicationIndexerSync") {
		t.Errorf("%v, and sends %s", err, sent())
	}
}
