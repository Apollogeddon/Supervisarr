package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loaded(t *testing.T, yaml string) (Config, error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "c.yaml")
	if err := os.WriteFile(path, []byte("data_dir: '"+dir+"'\nplex: {token: t, url: http://plex}\nradarr: {url: http://r, api_key: k}\n"+yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestAppsAndProwlarr(t *testing.T) {
	t.Parallel()
	c, err := loaded(t, `
apps: {manage: on, new_releases: 1h, block_programs: true, region: AU, names: {film: "{Movie Title}", episode: "S{season:00}E{episode:00}"}}
prowlarr: {url: http://p, api_key: k, manage: preview, solver: http://s, indexers: [{name: Example One, for: anime, searches: packs, solver: true}]}
`)
	if err != nil || *c.Apps.NewReleases != time.Hour || c.Prowlarr.Indexers[0].Site() != "Example One" {
		t.Fatalf("%+v, %v", c, err)
	}
	for yaml, want := range map[string]string{
		"apps: {manage: maybe}":                           "apps.manage",
		"apps: {new_releases: 5m}":                        "apps.new_releases",
		"apps: {max_size_gb: -1}":                         "apps.max_size_gb",
		"apps: {film_delay_days: 400}":                    "apps.film_delay_days",
		"apps: {region: XX}":                              "apps.region",
		"apps: {names: {episode: 'S{season:00}'}}":        "has no {episode",
		"prowlarr: {manage: on}":                          "prowlarr.url",
		"prowlarr: {url: http://p}":                       "prowlarr.api_key",
		"prowlarr: {url: p, api_key: k}":                  "not an address",
		"prowlarr: {indexers: [{name: A}, {name: a}]}":    "twice",
		"prowlarr: {indexers: [{for: anime}]}":            "without a name",
		"prowlarr: {indexers: [{name: A, for: films}]}":   "everything, anime or not_anime",
		"prowlarr: {indexers: [{name: A, searches: x}]}":  "all or packs",
		"prowlarr: {indexers: [{name: A, solver: true}]}": "prowlarr.solver",
		"prowlarr: {indexers: [{name: A, priority: 99}]}": "1 to 50",
	} {
		if _, err := loaded(t, yaml); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", yaml, err)
		}
	}
}

func TestSavesAppsAndIndexers(t *testing.T) {
	t.Parallel()
	c, err := loaded(t, "prowlarr: {url: http://p, api_key: k}\n")
	if err != nil {
		t.Fatal(err)
	}
	if c, err = c.Change(map[string]string{"apps.names.film": "{Movie Title}", "apps.new_releases": "0s", "apps.block_programs": "true", "apps.region": "NZ", "apps.max_size_gb": "50", "apps.film_delay_days": "0", "apps.burned_in_subtitles": "false", "apps.names.specials_folder": "Specials"}); err != nil {
		t.Fatal(err)
	}
	if c, err = c.Change(map[string]string{"apps.block_programs": ""}); err != nil {
		t.Fatal(err)
	}
	if c, err = c.ChangeIndexers(func(had []Indexer) []Indexer {
		return append(had, Indexer{Name: "Example One", For: ForAnime, Settings: map[string]any{"sort": 1}})
	}); err != nil {
		t.Fatal(err)
	}
	again, err := Load(filepath.Join(c.DataDir, "c.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	a, p := again.Apps, again.Prowlarr
	if a.MaxSizeGB == nil || *a.MaxSizeGB != 50 || a.FilmDelayDays == nil || *a.FilmDelayDays != 0 || a.BurnedInSubtitles == nil || *a.BurnedInSubtitles || a.Names.SpecialsFolder != "Specials" {
		t.Errorf("the limits are %+v", a)
	}
	if a.Names.Film != "{Movie Title}" || a.NewReleases == nil || *a.NewReleases != 0 || a.BlockPrograms != nil || a.Region != "NZ" || p.Manage != ManagePreview || len(p.Indexers) != 1 || p.Indexers[0].For != ForAnime {
		t.Errorf("read back %+v, %+v", a, p)
	}
	fixed, err := loaded(t, "prowlarr: {url: http://p, api_key: k, indexers: []}\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixed.ChangeIndexers(func([]Indexer) []Indexer { return nil }); !errors.Is(err, ErrFixed) {
		t.Errorf("changing the config file's gives %v", err)
	}
}

func TestTimesCanBeZero(t *testing.T) {
	t.Parallel()
	c, err := loaded(t, "apps: {new_releases: 0}\nreleases: {stalled_after: 0, search_gap: 45s}\n")
	if err != nil || c.Apps.NewReleases == nil || *c.Apps.NewReleases != 0 || c.Releases.StalledAfter != 0 || c.Releases.SearchGap != 45*time.Second {
		t.Errorf("got %v, %s, %s, %v", c.Apps.NewReleases, c.Releases.StalledAfter, c.Releases.SearchGap, err)
	}
	if _, err := loaded(t, "apps: {new_releases: 7}\n"); err == nil {
		t.Error("takes a time without a unit")
	}
}
