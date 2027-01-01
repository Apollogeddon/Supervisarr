package integration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

const (
	apiKey = "0123456789abcdef0123456789abcdef" //gitleaks:allow
	tag    = "stream"
)

// build is a release of an app, checked against its hash.
type build struct{ name, url, sha256 string }

func radarr(branch, version, sha256 string) build {
	return build{"Radarr", "https://github.com/Radarr/Radarr/releases/download/v" + version + "/Radarr." + branch + "." + version + ".linux-core-x64.tar.gz", sha256}
}

func sonarr(branch, version, sha256 string) build {
	return build{"Sonarr", "https://github.com/Sonarr/Sonarr/releases/download/v" + version + "/Sonarr." + branch + "." + version + ".linux-x64.tar.gz", sha256}
}

var prowlarr = build{
	"Prowlarr", "https://github.com/Prowlarr/Prowlarr/releases/download/v3.2.1.5871/Prowlarr.develop.3.2.1.5871.linux-core-x64.tar.gz",
	"70997b717873236879c997141d52d30f767aad8f5c0bdb230559262a7c675593",
}

// pairs are the apps to test with, by what SUPERVISARR_APPS picks.
var pairs = map[string][2]build{
	"": {
		radarr("master", "7.1.2.11103", "098be55e1fa51a23fb5aa3f8450df6c7e182b9369b02efdf214553349d429677"),
		sonarr("develop", "5.0.0.2941", "07ffb7bc6ae2f55892984785a4051bc123fa96479a01c5d96f0836bb79c3ba59"),
	},
	// the oldest that are supported
	"oldest": {
		radarr("master", "6.0.4.10291", "fa90dd9bfd060b96756739d7827b51d67d04849001aa5733c4e53c5f9a08b023"),
		sonarr("main", "4.0.20.3014", "1fc48544b5a3401b2fc3df8d0642c1e6a73a28e41a351169edd9cd8f54770db5"),
	},
}

// pair returns the apps to test with. SUPERVISARR_APPS=latest is whatever came out last, before most people have it.
func pair(t *testing.T) [2]build {
	t.Helper()
	name := os.Getenv("SUPERVISARR_APPS")
	if name == "latest" {
		return [2]build{latest(t, "Radarr", ".linux-core-x64.tar.gz"), latest(t, "Sonarr", ".linux-x64.tar.gz")}
	}
	p, ok := pairs[name]
	if !ok {
		t.Fatalf("there are no apps called %q", name)
	}
	return p
}

// version is that of the build, such as 7.1.2.11103.
func (b build) version() string {
	_, v, _ := strings.Cut(b.url, "/download/v")
	v, _, _ = strings.Cut(v, "/")
	return v
}

// needsSeriesPacks skips a test on a Sonarr that doesn't know what is in a pack of several seasons.
func needsSeriesPacks(t *testing.T) {
	t.Helper()
	if v := pair(t)[1].version(); arr.Knows("Sonarr", v) == arr.Limited {
		t.Skipf("Sonarr %s can't take packs of several seasons", v)
	}
}

type release struct {
	Draft  bool `json:"draft"`
	Assets []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

// newest returns the first build with that ending in a list that starts with the last release. Those that GitHub
// has no hash of are passed over.
func newest(app, ending string, all []release) (build, bool) {
	for _, r := range all {
		for _, a := range r.Assets {
			if sum, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && !r.Draft && strings.HasSuffix(a.Name, ending) && !strings.Contains(a.Name, "musl") {
				return build{app, a.URL, sum}, true
			}
		}
	}
	return build{}, false
}

func latest(t *testing.T, app, ending string) build {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.github.com/repos/"+app+"/"+app+"/releases?per_page=20", nil)
	if err != nil {
		t.Fatal(err)
	}
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var all []release
	if res.StatusCode != http.StatusOK {
		t.Fatalf("the releases of %s: %s", app, res.Status)
	}
	if err := json.NewDecoder(res.Body).Decode(&all); err != nil {
		t.Fatal(err)
	}
	b, ok := newest(app, ending, all)
	if !ok {
		t.Fatalf("no build of %s in its last releases", app)
	}
	t.Logf("testing with %s %s", app, b.version())
	return b
}

// fetch returns the build's archive, from the cache when it's there.
func (b build) fetch() ([]byte, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(cache, "supervisarr-test", b.sha256+".tar.gz")
	data, err := os.ReadFile(path)
	cached := err == nil
	if !cached {
		client := http.Client{Timeout: 3 * time.Minute}
		res, err := client.Get(b.url)
		if err != nil {
			return nil, err
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s: %s", b.url, res.Status)
		}
		if data, err = io.ReadAll(res.Body); err != nil {
			return nil, err
		}
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != b.sha256 {
		return nil, fmt.Errorf("%s: wrong hash %x", b.name, sum)
	}
	if cached {
		return data, nil // another run may be reading it
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return data, os.WriteFile(path, data, 0o600)
}

func unpack(data []byte, dir string) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(h.Name)
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o755)
		case tar.TypeReg:
			if err = root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
				return err
			}
			var f *os.File
			if f, err = root.OpenFile(name, os.O_CREATE|os.O_WRONLY, h.FileInfo().Mode().Perm()); err != nil {
				return err
			}
			_, err = io.Copy(f, r)
			if closed := f.Close(); err == nil {
				err = closed
			}
		}
		if err != nil {
			return err
		}
	}
}

type app struct {
	name, url, data string
	refused         []byte // what it said to the last request that it turned down
}

// startApps starts Radarr and Sonarr, side by side as each takes a while.
func startApps(t *testing.T) (radarr, sonarr *app) {
	t.Helper()
	apps, errs := make([]*app, 2), make([]error, 2)
	dirs := []string{t.TempDir(), t.TempDir()}
	var wg sync.WaitGroup
	for i, b := range pair(t) {
		wg.Go(func() { apps[i], errs[i] = start(t, b, dirs[i]) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	// What goes missing from the disk is no longer monitored, as many have it, and moving a title looks just like that.
	for i, key := range []string{"autoUnmonitorPreviouslyDownloadedMovies", "autoUnmonitorPreviouslyDownloadedEpisodes"} {
		const path = "config/mediamanagement"
		cfg := map[string]any{}
		apps[i].call(t, http.MethodGet, path, nil, &cfg)
		if _, ok := cfg[key]; !ok {
			t.Fatalf("%s has no %s", apps[i].name, key)
		}
		cfg[key] = true
		apps[i].call(t, http.MethodPut, fmt.Sprintf("%s/%v", path, cfg["id"]), cfg, nil)
	}
	return apps[0], apps[1]
}

func start(t *testing.T, b build, dir string) (*app, error) {
	archive, err := b.fetch()
	if err != nil {
		return nil, err
	}
	if err := unpack(archive, dir); err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr := l.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	_ = l.Close()

	a := &app{name: b.name, url: "http://" + addr, data: filepath.Join(dir, "data")}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, filepath.Join(dir, b.name, b.name), "-nobrowser", "-data="+a.data)
	env := strings.ToUpper(b.name)
	cmd.Env = append(os.Environ(), env+"__AUTH__APIKEY="+apiKey, env+"__SERVER__PORT="+port, env+"__SERVER__BINDADDRESS=127.0.0.1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cancel(); <-exited })
	for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		select {
		case <-exited:
			return nil, fmt.Errorf("%s stopped: %.3000s", b.name, out.String())
		default:
		}
		if code, _ := a.request(http.MethodGet, "system/status", nil, nil); code == http.StatusOK {
			return a, nil
		}
	}
	return nil, fmt.Errorf("%s did not start in time", b.name)
}

func (a *app) api() string {
	if a.name == "Prowlarr" {
		return "/api/v1/"
	}
	return "/api/v3/"
}

func (a *app) request(method, path string, in, out any) (int, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest(method, a.url+a.api()+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-Api-Key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = res.Body.Close() }()
	if out != nil && res.StatusCode < 300 {
		return res.StatusCode, json.NewDecoder(res.Body).Decode(out)
	}
	if res.StatusCode >= 300 {
		a.refused, _ = io.ReadAll(io.LimitReader(res.Body, 2000))
	}
	return res.StatusCode, nil
}

func (a *app) call(t *testing.T, method, path string, in, out any) int {
	t.Helper()
	code, err := a.request(method, path, in, out)
	if err != nil {
		t.Fatalf("%s: %s %s: %v", a.name, method, path, err)
	}
	if code >= 300 {
		t.Logf("%s: %s %s: status %d: %s", a.name, method, path, code, a.refused)
	}
	return code
}

type titleInfo struct {
	ID        int    `json:"id"`
	TMDB      int    `json:"tmdbId"`
	Path      string `json:"path"`
	Monitored bool   `json:"monitored"`
	Tags      []int  `json:"tags"`
}

func (a *app) titles(t *testing.T, path string) []titleInfo {
	t.Helper()
	var out []titleInfo
	if code := a.call(t, http.MethodGet, path, nil, &out); code != http.StatusOK {
		t.Fatalf("%s: %s: status %d", a.name, path, code)
	}
	return out
}

func (a *app) addRoot(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if code := a.call(t, http.MethodPost, "rootfolder", map[string]string{"path": path}, nil); code != http.StatusCreated {
		t.Fatalf("%s: adding %s: status %d", a.name, path, code)
	}
}

// configure gives the app a root folder, the tag, and the fake indexer and torrent client.
func (a *app) configure(t *testing.T, root, fakes string, category int) {
	t.Helper()
	a.addRoot(t, root)
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(fakes, "http://"))
	post := func(path string, body any) {
		t.Helper()
		var reply json.RawMessage
		if code := a.call(t, http.MethodPost, path, body, &reply); code != http.StatusCreated {
			t.Fatalf("%s: POST %s: status %d", a.name, path, code)
		}
	}
	post("tag", map[string]any{"label": tag})
	for path, kind := range map[string]struct {
		implementation string
		set            map[string]any
	}{
		"indexer":        {"Torznab", map[string]any{"baseUrl": fakes, "categories": []int{category}}},
		"downloadclient": {"QBittorrent", map[string]any{"host": host, "port": port}},
	} {
		var schemas []map[string]any
		a.call(t, http.MethodGet, path+"/schema", nil, &schemas)
		for _, s := range schemas {
			if s["implementation"] != kind.implementation {
				continue
			}
			for k, v := range map[string]any{"name": "fake", "enable": true, "enableRss": false, "enableAutomaticSearch": true, "enableInteractiveSearch": true} {
				s[k] = v
			}
			fields, _ := s["fields"].([]any)
			for _, f := range fields {
				if f, ok := f.(map[string]any); ok {
					if v, ok := kind.set[fmt.Sprint(f["name"])]; ok {
						f["value"] = v
					}
				}
			}
			post(path+"?forceSave=true", s)
			break
		}
	}
}

type row map[string]any

// insert writes straight to the app's database, as its API only adds titles that it finds online.
func (a *app) insert(t *testing.T, table string, rows ...row) {
	t.Helper()
	for _, r := range rows {
		var names, marks []string
		var values []any
		for k, v := range r {
			names, marks, values = append(names, `"`+k+`"`), append(marks, "?"), append(values, v)
		}
		query := fmt.Sprintf(`INSERT INTO "%s" (%s) VALUES (%s)`, table, strings.Join(names, ","), strings.Join(marks, ","))
		a.exec(t, query, values...)
	}
}

// count returns the number that a query of the app's database results in.
func (a *app) count(t *testing.T, query string) (n int) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(a.data, strings.ToLower(a.name)+".db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatalf("%s: %s: %v", a.name, query, err)
	}
	return n
}

func (a *app) exec(t *testing.T, query string, values ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(a.data, strings.ToLower(a.name)+".db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(query, values...); err != nil {
		t.Fatalf("%s: %s: %v", a.name, query, err)
	}
}

const (
	added     = "2026-01-01 00:00:00Z"
	refreshed = "2099-01-01 00:00:00Z" // so that the app doesn't look the title up
	quality   = `{"quality":3,"revision":{"version":1,"real":0,"isRepack":false}}`
)

func seedRadarr(t *testing.T, a *app, root string) {
	t.Helper()
	for i, m := range []struct {
		tmdb  int
		title string
	}{{keptMovie, "Test Movie"}, {deletedMovie, "Gone Movie"}} {
		a.insert(t, "MovieMetadata", row{
			"Id": i + 1, "TmdbId": m.tmdb, "Images": "[]", "Title": m.title, "CleanTitle": clean(m.title), "SortTitle": strings.ToLower(m.title),
			"OriginalLanguage": 1, "Status": 3, "Runtime": 100, "Recommendations": "[]", "Year": 2020, "Genres": "[]", "Ratings": "{}", "Keywords": "[]",
			"InCinemas": "2020-01-01 00:00:00Z", "DigitalRelease": "2020-02-01 00:00:00Z", "LastInfoSync": refreshed,
		})
		a.insert(t, "Movies", row{
			"Id": i + 1, "Path": filepath.Join(root, m.title), "Monitored": 1, "QualityProfileId": 1, "MovieFileId": 0,
			"MinimumAvailability": 3, "MovieMetadataId": i + 1, "Tags": "[1]", "Added": added,
		})
	}
	const movieFileDeleted = 6
	a.insert(t, "History", row{"MovieId": 2, "SourceTitle": "x", "Date": added, "Quality": quality, "Data": "{}", "EventType": movieFileDeleted, "Languages": "[1]"})
}

func seedSonarr(t *testing.T, a *app, root string) {
	t.Helper()
	a.insert(t, "Series", row{
		"Id": 1, "TvdbId": show, "TvRageId": 0, "Title": "Test Show", "TitleSlug": "test-show", "CleanTitle": "testshow", "SortTitle": "test show",
		"Status": 1, "Images": "[]", "Path": filepath.Join(root, "Test Show"), "Monitored": 1, "SeasonFolder": 1, "Runtime": 45, "SeriesType": 0,
		"UseSceneNumbering": 0, "Seasons": `[{"seasonNumber":1,"monitored":true}]`, "Actors": "[]", "Ratings": "{}", "Genres": "[]",
		"QualityProfileId": 1, "Tags": "[1]", "Added": added, "TvMazeId": 0, "OriginalLanguage": 1, "Year": 2020, "LastInfoSync": refreshed,
		"FirstAired": "2020-01-01 00:00:00Z",
	})
	for i := 1; i <= 3; i++ {
		day := fmt.Sprintf("2020-01-0%d", i)
		a.insert(t, "Episodes", row{
			"Id": i, "SeriesId": 1, "SeasonNumber": 1, "EpisodeNumber": i, "Title": fmt.Sprintf("E%d", i), "EpisodeFileId": 0, "Monitored": 1,
			"AirDateUtc": day + " 00:00:00Z", "AirDate": day, "Images": "[]", "UnverifiedSceneNumbering": 0, "Runtime": 45,
		})
	}
	const episodeFileDeleted = 5
	a.insert(t, "History", row{"EpisodeId": 3, "SeriesId": 1, "SourceTitle": "x", "Date": added, "Quality": quality, "Data": "{}", "EventType": episodeFileDeleted, "Languages": "[1]"})
}

// seedFinishedShow adds a show with three seasons of three episodes, IDs 11 to 19. It has the first
// episode, and the user deleted the third.
func seedFinishedShow(t *testing.T, a *app, root string) (file string) {
	t.Helper()
	a.insert(t, "Series", row{
		"Id": 2, "TvdbId": finishedShow, "TvRageId": 0, "Title": "Finished Show", "TitleSlug": "finished-show", "CleanTitle": "finishedshow", "SortTitle": "finished show",
		"Status": 1, "Images": "[]", "Path": filepath.Join(root, "Finished Show"), "Monitored": 1, "SeasonFolder": 1, "Runtime": 3, "SeriesType": 0,
		"UseSceneNumbering": 0, "Seasons": `[{"seasonNumber":1,"monitored":true},{"seasonNumber":2,"monitored":true},{"seasonNumber":3,"monitored":true}]`,
		"Actors": "[]", "Ratings": "{}", "Genres": "[]", "QualityProfileId": 1, "Tags": "[1]", "Added": added, "TvMazeId": 0, "OriginalLanguage": 1,
		"Year": 2020, "LastInfoSync": refreshed, "FirstAired": "2020-01-01 00:00:00Z",
	})
	for i := range 9 {
		season, number := i/3+1, i%3+1
		day := fmt.Sprintf("202%d-01-0%d", season, number)
		a.insert(t, "Episodes", row{
			"Id": 11 + i, "SeriesId": 2, "SeasonNumber": season, "EpisodeNumber": number, "Title": fmt.Sprintf("E%d", number), "EpisodeFileId": 0, "Monitored": 1,
			"AirDateUtc": day + " 00:00:00Z", "AirDate": day, "Images": "[]", "UnverifiedSceneNumbering": 0, "Runtime": 3,
		})
	}
	const episodeFileDeleted = 5
	a.insert(t, "History", row{"EpisodeId": 13, "SeriesId": 2, "SourceTitle": "x", "Date": added, "Quality": quality, "Data": "{}", "EventType": episodeFileDeleted, "Languages": "[1]"})
	file = filepath.Join(root, "Finished Show", "e1.mkv")
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte("x"), 0o600)); err != nil {
		t.Fatal(err)
	}
	a.insert(t, "EpisodeFiles", row{
		"Id": 11, "SeriesId": 2, "SeasonNumber": 1, "RelativePath": filepath.Base(file), "Size": 1, "DateAdded": added,
		"Quality": quality, "Languages": "[1]", "IndexerFlags": 0, "ReleaseType": 1,
	})
	a.exec(t, `UPDATE "Episodes" SET "EpisodeFileId" = 11 WHERE "Id" = 11`)
	return file
}

// waitFor refreshes the app's downloads until done.
func waitFor(t *testing.T, a *app, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Second) {
		a.call(t, http.MethodPost, "command", map[string]string{"name": "RefreshMonitoredDownloads"}, nil)
		if done() {
			return
		}
	}
	t.Fatalf("%s: no sign of %s", a.name, what)
}

// waitForQueue waits for the app to notice what the torrent client has.
func waitForQueue(t *testing.T, a *app) {
	t.Helper()
	a.call(t, http.MethodPost, "command", map[string]string{"name": "RefreshMonitoredDownloads"}, nil)
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
		var page struct {
			Records []row `json:"records"`
		}
		if a.call(t, http.MethodGet, "queue", nil, &page); len(page.Records) > 0 {
			t.Logf("%s shows the stalled torrent as %v, %v", a.name, page.Records[0]["status"], page.Records[0]["errorMessage"])
			return
		}
	}
	t.Fatalf("%s never noticed the torrent", a.name)
}

func clean(title string) string { return strings.ToLower(strings.ReplaceAll(title, " ", "")) }
