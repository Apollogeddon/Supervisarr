package integration

import (
	"context"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// checkHealth has an app look at itself again, which it otherwise does when something changes.
func (a *app) checkHealth(t *testing.T) {
	t.Helper()
	a.call(t, http.MethodPost, "command", map[string]string{"name": "CheckHealth"}, nil)
	waitFor(t, a, "a health check", func() bool {
		var all []struct {
			Name, Status string
		}
		a.call(t, http.MethodGet, "command", nil, &all)
		return !slices.ContainsFunc(all, func(c struct{ Name, Status string }) bool {
			return c.Name == "CheckHealth" && c.Status != "completed"
		})
	})
}

// health is what supervisarr makes of the apps in its first look.
func (r rig) health(t *testing.T) supervisor.Health {
	t.Helper()
	s, _ := r.supervisor(t, true, config.Stream)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go s.WatchHealth(ctx)
	for range 60 {
		st, err := s.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !st.Health.At.IsZero() {
			return st.Health
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatal("no look at the health")
	return supervisor.Health{}
}

// These answers aren't documented, so this shows that they are as supervisarr reads them.
func TestReadsHealthOfRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run against real servers")
	}
	media := t.TempDir()
	r := rig{fakes: startFakes(t)}
	r.radarr, r.sonarr = startApps(t)
	films, shows, gone := filepath.Join(media, "films"), filepath.Join(media, "shows"), filepath.Join(media, "gone")
	r.radarr.configure(t, films, r.fakes.url, 2040)
	r.sonarr.configure(t, shows, r.fakes.url, 5040)
	seedRadarr(t, r.radarr, films)
	seedSonarr(t, r.sonarr, shows)
	apps := []*app{r.radarr, r.sonarr}
	for _, a := range apps {
		var all []map[string]any
		a.call(t, http.MethodGet, "indexer", nil, &all)
		more := maps.Clone(all[0])
		delete(more, "id")
		more["name"] = "fake, with a comma"
		if code := a.call(t, http.MethodPost, "indexer?forceSave=true", more, nil); code != http.StatusCreated {
			t.Fatalf("add an indexer: %d", code)
		}
		a.checkHealth(t)
	}

	got := r.health(t)
	if len(got.Unknown) != 0 || len(got.Indexers) != 2 || len(got.Indexers[0].Apps) != 2 || len(got.Indexers[0].Off) != 0 || len(got.NoIndexer) != 0 {
		t.Errorf("before anything goes wrong: %+v", got)
	}
	if len(got.Disks) != 1 || !slices.Equal(got.Disks[0].Folders, []string{films, shows}) || got.Disks[0].Free <= 0 || got.Disks[0].Total <= got.Disks[0].Free {
		t.Errorf("disks: %+v", got.Disks)
	}

	stamp := func(ago time.Duration) string { return time.Now().Add(-ago).UTC().Format("2006-01-02 15:04:05Z") }
	off := func(a *app, id int, since time.Duration) {
		a.insert(t, "IndexerStatus", row{"ProviderId": id, "InitialFailure": stamp(since), "MostRecentFailure": stamp(0), "EscalationLevel": 5, "DisabledTill": stamp(-3 * time.Hour)})
	}
	off(r.radarr, 2, time.Hour)
	off(r.sonarr, 1, 8*time.Hour)
	off(r.sonarr, 2, time.Hour)
	for _, a := range apps {
		a.addRoot(t, gone)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	for _, a := range apps {
		a.checkHealth(t)
	}
	got = r.health(t)
	offIn := map[string][]string{}
	for _, i := range got.Indexers {
		offIn[i.Name] = i.Off
	}
	if !slices.Equal(offIn["fake"], []string{"Sonarr"}) || !slices.Equal(offIn["fake, with a comma"], []string{"Radarr", "Sonarr"}) {
		t.Errorf("switched off: %v", offIn)
	}
	if !slices.Equal(got.NoIndexer, []supervisor.NoIndexer{{App: "Sonarr"}}) {
		t.Errorf("without an indexer: %+v", got.NoIndexer)
	}
	missing := 0
	for _, f := range got.Folders {
		if f.Path == gone && f.Missing && f.Settling {
			missing++
		}
	}
	if missing != 2 {
		t.Errorf("folders: %+v", got.Folders)
	}
	for _, m := range got.Messages {
		if m.Source == "IndexerRssCheck" && !m.Chosen {
			t.Errorf("a choice is taken for a problem: %+v", m)
		}
		if strings.HasPrefix(m.Source, "Indexer") && m.Source != "IndexerRssCheck" || m.Source == "RootFolderCheck" {
			t.Errorf("said twice: %+v", m)
		}
	}

	t.Run("refused downloads", func(t *testing.T) {
		const name = "Test Movie 2020 1080p WEB-DL x264-POP"
		downloads := filepath.Join(media, "downloads")
		r.fakes.setFiles(t, filepath.Join(downloads, name), []byte("x"), "readme.txt")
		r.radarr.insert(t, "History", row{"MovieId": 1, "SourceTitle": name, "Date": stamp(time.Hour), "Quality": quality, "Data": "{}", "EventType": 1, "Languages": "[1]", "DownloadId": strings.ToUpper(hash(9))})
		r.fakes.known[hash(9)] = true
		r.fakes.finishTorrent(name, hash(9), "radarr", downloads)
		var refused []arr.Refusal
		waitFor(t, r.radarr, "a refused download", func() bool {
			var err error
			if refused, err = arr.NewRadarr(r.radarr.url, apiKey).Refusals(t.Context()); err != nil {
				t.Fatal(err)
			}
			return len(refused) > 0
		})
		if d := refused[0]; !strings.EqualFold(d.Hash, hash(9)) || d.Name != name || len(d.Reasons()) == 0 {
			t.Errorf("refused: %+v", refused)
		}
	})
	if grabs := r.fakes.takeGrabs(); len(grabs) != 0 {
		t.Errorf("grabbed %v", grabs)
	}
}
