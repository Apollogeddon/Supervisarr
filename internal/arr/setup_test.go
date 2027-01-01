package arr

import (
	"encoding/json"
	"fmt"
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
