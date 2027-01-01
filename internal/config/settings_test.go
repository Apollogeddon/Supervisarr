package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const working = "plex: {token: p}\nradarr: {url: http://r, api_key: k}\nweb: {password: long enough to pass}\n"

// kept writes a config file with a data folder of its own, and returns how to read it again.
func kept(t *testing.T, yaml string) (again func() (Config, error), dir string) {
	t.Helper()
	dir = t.TempDir()
	path := filepath.Join(dir, "c.yaml")
	if err := os.WriteFile(path, []byte(working+"data_dir: '"+dir+"'\n"+yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return func() (Config, error) { return Load(path) }, dir
}

func TestChangesSettings(t *testing.T) {
	again, _ := kept(t, "releases: {min_seeders: 7}\nfor_you: true\n")
	c, err := again()
	if err != nil {
		t.Fatal(err)
	}
	next, err := c.Change(map[string]string{
		"dry_run": "false", "watchlist.mode": "stream", "releases.stalled_after": "3h", "languages.audio": " original, English,",
		"for_you.liked_after": "9", "plex.ratings": "", "better_copies": "true",
	})
	if err != nil {
		t.Fatal(err)
	}
	if next, err = next.Change(map[string]string{"releases.retry_after": "12h"}); err != nil {
		t.Fatal(err)
	}
	later, err := again()
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]Config{"at once": next, "after a restart": later} {
		if got.DryRun || got.Watchlist.Mode != Stream || got.Releases.StalledAfter != 3*time.Hour || got.Releases.RetryAfter != 12*time.Hour ||
			!slices.Equal(got.Languages.Audio, Values{"original", "English"}) || got.ForYou.LikedAfter != 9 || !got.ForYou.Enabled ||
			got.Releases.MinSeeders != 7 || !got.BetterCopies || got.Unsaved != nil {
			t.Errorf("%s: got %+v", name, got)
		}
	}
	if !c.DryRun {
		t.Error("the configuration from before changed")
	}
}

func TestConfigFileWins(t *testing.T) {
	again, dir := kept(t, "watchlist: {mode: download}\nplex: {token: p, url: http://p, allow_deleting: false}\n")
	// Twice the same key isn't allowed.
	path := filepath.Join(dir, "c.yaml")
	text, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(text), "plex: {token: p}\n", "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := again()
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]bool{
		"watchlist.mode": true, "watchlist.follow": false, "interval": false,
		"data_dir": true, "web.password": true, "radarr.url": true, "sonarr.url": true, "libraries.temporary": true, "nonsense": true,
	} {
		if c.Fixed(key) != want {
			t.Errorf("%s: fixed is %v", key, !want)
		}
	}
	if _, err := c.Change(map[string]string{"interval": "10m", "watchlist.mode": "stream"}); !errors.Is(err, ErrFixed) {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, savedName)); err == nil {
		t.Error("saved a part of it")
	}
	if c, err = c.Change(map[string]string{"plex.set_up": "true"}); err != nil || !c.Plex.Discover || c.Plex.AllowDeleting {
		t.Errorf("got %+v, %v", c.Plex, err)
	}
	// Set in the file afterwards.
	if _, err := c.Change(map[string]string{"interval": "10m"}); err != nil {
		t.Fatal(err)
	}
	text, _ = os.ReadFile(path)
	if err := os.WriteFile(path, append(text, "interval: 20m\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err = again(); err != nil || c.Interval != 20*time.Minute || !c.Fixed("interval") || !c.Plex.SetUp {
		t.Errorf("got %+v, %v", c, err)
	}
}

func TestRefusesMistakesOnThePage(t *testing.T) {
	again, dir := kept(t, "")
	c, err := again()
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"interval": "1s", "releases.min_seeders": "many", "dry_run": "maybe", "watchlist.mode": "both", "languages.audio": "Klingonese",
		"releases.stalled_after": "{a: b}", "plex.ratings": "mine", "data_dir": "/", "plex.set_up": "true",
	} {
		if _, err := c.Change(map[string]string{key: value}); err == nil {
			t.Errorf("%s took %q", key, value)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, savedName)); err == nil {
		t.Error("saved a mistake")
	}
}

func TestOnlyTheConfigFile(t *testing.T) {
	again, _ := kept(t, "")
	c, err := again()
	if err != nil {
		t.Fatal(err)
	}
	if c, err = c.Change(map[string]string{"interval": "10m"}); err != nil {
		t.Fatal(err)
	}
	c.Web.Setup = SetupView
	if _, err := c.Change(map[string]string{"interval": "15m"}); !errors.Is(err, ErrFixed) {
		t.Errorf("got %v", err)
	}
}

func TestViewLeavesOutWhatWasSaved(t *testing.T) {
	again, dir := kept(t, "")
	if err := os.WriteFile(filepath.Join(dir, savedName), []byte("interval: 10m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := again(); err != nil || c.Interval != 10*time.Minute {
		t.Fatalf("got %s, %v", c.Interval, err)
	}
	path := filepath.Join(dir, "c.yaml")
	text, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(text), "web: {", "web: {setup: view, ", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := again(); err != nil || c.Interval != 5*time.Minute || !c.Fixed("interval") {
		t.Errorf("got %s, %v", c.Interval, err)
	}
}

func TestStartsWithoutWhatNoLongerFits(t *testing.T) {
	for name, saved := range map[string]string{"a setting that is gone": "gone: 1\n", "a mistake": "interval: 1s\n", "not YAML": "a: [\n"} {
		again, dir := kept(t, "")
		if err := os.WriteFile(filepath.Join(dir, savedName), []byte(saved), 0o600); err != nil {
			t.Fatal(err)
		}
		if c, err := again(); err != nil || c.Unsaved == nil || c.Interval != 5*time.Minute {
			t.Errorf("%s: got %s, %v, %v", name, c.Interval, c.Unsaved, err)
		}
	}
}

func TestKeepsWhatStillFits(t *testing.T) {
	again, dir := kept(t, "")
	const saved = "interval: 1s\nwatchlist: {mode: stream}\nreleases: {min_seeders: 7}\ngone: 1\n"
	path := filepath.Join(dir, savedName)
	if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := again()
	if err != nil || c.Unsaved == nil || c.Watchlist.Mode != Stream || c.Releases.MinSeeders != 7 || c.Interval != 5*time.Minute {
		t.Fatalf("got %s, %d, %s, %v, %v", c.Watchlist.Mode, c.Releases.MinSeeders, c.Interval, c.Unsaved, err)
	}
	if c, err = c.Change(map[string]string{"stream.ahead": "4"}); err != nil || c.Unsaved != nil {
		t.Fatal(err, c.Unsaved)
	}
	if old, err := os.ReadFile(path + ".old"); err != nil || string(old) != saved {
		t.Errorf("kept %q, %v", old, err)
	}
	if c, err = again(); err != nil || c.Unsaved != nil || c.Watchlist.Mode != Stream || c.Releases.MinSeeders != 7 || c.Stream.Ahead != 4 {
		t.Errorf("read back %s, %d, %d, %v, %v", c.Watchlist.Mode, c.Releases.MinSeeders, c.Stream.Ahead, c.Unsaved, err)
	}
}
