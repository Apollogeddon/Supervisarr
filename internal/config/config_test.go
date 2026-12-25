package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func load(t *testing.T, yaml string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestExampleLoads(t *testing.T) {
	t.Setenv("SUPERVISARR_PLEX_TOKEN", "p")
	t.Setenv("SUPERVISARR_RADARR_API_KEY", "r")
	t.Setenv("SUPERVISARR_SONARR_API_KEY", "s")
	c, err := Load("../../supervisarr.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !c.DryRun || c.Interval != 5*time.Minute || c.Radarr.APIKey != "r" {
		t.Errorf("got %+v", c)
	}
}

func TestEnvironmentTurnsDryRunOff(t *testing.T) {
	t.Setenv("SUPERVISARR_DRY_RUN", "false")
	c, err := load(t, "plex: {token: p}\nradarr: {url: http://r, api_key: k}\n")
	if err != nil || c.DryRun {
		t.Errorf("dry run is %v, error %v", c.DryRun, err)
	}
}

func TestRejectsMistakes(t *testing.T) {
	const ok = "plex: {token: p}\nradarr: {url: http://r, api_key: k}\n"
	for yaml, want := range map[string]string{
		"plex: {token: p}\n":                         "radarr.url or sonarr.url",
		"radarr: {url: http://r}\n":                  "radarr.api_key",
		ok + "watchlist: {mode: both}\n":             "watchlist.mode",
		ok + "interval: 1s\n":                        "interval",
		ok + "libraries: {temporary: {movies: A}}\n": "plex.url",
		"plex: {token: p, url: http://p}\nradarr: {url: http://r, api_key: k, root_folder: /m}\nlibraries: {temporary: {movies: A}}\n":        "not both",
		"plex: {token: p, url: http://p}\nradarr: {url: http://r, api_key: k}\nlibraries: {temporary: {movies: A}, permanent: {movies: A}}\n": "same library twice",
		ok + "dryrun: false\n": "dryrun",
	} {
		if _, err := load(t, yaml); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got error %v, want one about %s", yaml, err, want)
		}
	}
}
