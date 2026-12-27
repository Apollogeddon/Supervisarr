package config

import (
	"os"
	"path/filepath"
	"slices"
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

func TestOnlySomeTitles(t *testing.T) {
	const ok = "plex: {token: p}\nradarr: {url: http://r, api_key: k}\n"
	for yaml, want := range map[string][]string{
		"": nil, "watchlist: {only: }\n": nil, "watchlist: {only: []}\n": nil, "watchlist: {only: Rain}\n": {"Rain"},
		"watchlist:\n  only:\n  - 1917\n  - 'Harbour: Lights'\n  - tmdb:12\n": {"1917", "Harbour: Lights", "tmdb:12"},
	} {
		if c, err := load(t, ok+yaml); err != nil || !slices.Equal(c.Watchlist.Only, want) {
			t.Errorf("%q: got %q, %v", yaml, c.Watchlist.Only, err)
		}
	}
}

func TestRejectsMistakes(t *testing.T) {
	const ok = "plex: {token: p}\nradarr: {url: http://r, api_key: k}\n"
	for yaml, want := range map[string]string{
		"plex: {token: p}\n":                      "radarr.url or sonarr.url",
		"radarr: {url: http://r}\n":               "radarr.api_key",
		ok + "watchlist: {mode: both}\n":          "watchlist.mode",
		ok + "interval: 1s\n":                     "interval",
		ok + "watchlist: {only: [Rain, ' ']}\n":   "watchlist.only has an empty title",
		ok + "watchlist: {only: ['TVDB: x']}\n":   "watchlist.only",
		ok + "watchlist: {only: ['tmdb:0']}\n":    "watchlist.only",
		ok + "dryrun: false\n":                    "dryrun",
		ok + "home_assistant: {url: http://ha}\n": "web.api_key",
		ok + "web: {api_key: 123456789012345678901234}\nhome_assistant: {url: ha:8123}\n":             "home_assistant.url",
		ok + "torrent_client: {url: qbittorrent}\n":                                                   "torrent_client.url",
		ok + "torrent_client: {username: me}\n":                                                       "torrent_client needs a url",
		ok + "web: {password: short}\n":                                                               "web.password",
		ok + "for_you: true\n":                                                                        "SUPERVISARR_PASSWORD",
		"plex: {token: p, url: http://p, ratings: metacritic}\nradarr: {url: http://r, api_key: k}\n": "plex.ratings",
		"plex: {token: p, ratings: tmdb}\nradarr: {url: http://r, api_key: k}\n":                      "plex.url",
		"plex: {token: p}\nradarr: {url: http://r, api_key: k}\nfor_you_rows: {enabled: true}\n":      "needs for_you,",
		ok + "torrent_client: {url: http://q}\nfor_you_rows: {enabled: true}\n":                       "needs plex.url",
		ok + "for_you: true\nfor_you_rows: {enabled: true}\n":                                         "needs torrent_client.url",
		ok + "for_you_rows: {enabled: true, films: 51}\n":                                             "for_you_rows.films",
		ok + "for_you_rows: {enabled: true, shows: -1}\n":                                             "for_you_rows.shows",
		ok + "for_you_rows: {enabled: true, films_out_now: 51}\n":                                     "for_you_rows.films_out_now",
		ok + "for_you_rows: {enabled: true, shows_out_now: -1}\n":                                     "for_you_rows.shows_out_now",
		ok + "for_you_rows: {enabled: true, per_day: 21}\n":                                           "for_you_rows.per_day",
		ok + "for_you_rows: {enabled: true, tag: My picks}\n":                                         "for_you_rows.tag",
		ok + "for_you_rows: {enabled: true, tag: mine}\nwatchlist: {tag: Mine}\n":                     "same as watchlist.tag",
		ok + "web: {api_key: short}\n":                                                                "web.api_key",
	} {
		if _, err := load(t, yaml); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got error %v, want one about %s", yaml, err, want)
		}
	}
}

func TestCheckNeedsNoSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.yaml")
	const ok = "radarr: {url: http://r}\nsonarr: {url: http://s}\nhome_assistant: {url: http://ha:8123}\n"
	for yaml, want := range map[string]string{
		ok:                                "",
		ok + "for_you: true\n":            "",
		ok + "watchlst: {mode: stream}\n": "watchlst",
		ok + "interval: 1s\n":             "interval",
		"plex: {token: p}\nradarr: {url: http://r, api_key: k}\nfor_you_rows: {enabled: true}\n": "needs for_you,",
		ok + "torrent_client: {url: http://q}\nfor_you_rows: {enabled: true}\n":                  "needs plex.url",
		ok + "for_you: true\nfor_you_rows: {enabled: true}\n":                                    "needs torrent_client.url",
		ok + "for_you_rows: {enabled: true, films: 51}\n":                                        "for_you_rows.films",
		ok + "for_you_rows: {enabled: true, shows: -1}\n":                                        "for_you_rows.shows",
		ok + "for_you_rows: {enabled: true, films_out_now: 51}\n":                                "for_you_rows.films_out_now",
		ok + "for_you_rows: {enabled: true, shows_out_now: -1}\n":                                "for_you_rows.shows_out_now",
		ok + "for_you_rows: {enabled: true, per_day: 21}\n":                                      "for_you_rows.per_day",
		ok + "for_you_rows: {enabled: true, tag: My picks}\n":                                    "for_you_rows.tag",
		ok + "for_you_rows: {enabled: true, tag: mine}\nwatchlist: {tag: Mine}\n":                "same as watchlist.tag",
		ok + "web: {api_key: short}\n":                                                           "web.api_key",
		"interval: 5m\n":                                                                         "radarr.url or sonarr.url",
	} {
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Check(path); want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: got error %v, want one about %q", yaml, err, want)
		}
	}
	if Check(path+".missing") == nil {
		t.Error("no error without a file")
	}
}

func TestLibraryRules(t *testing.T) {
	base := "plex: {token: p, url: http://p}\nradarr: {url: http://r, api_key: k}\nlibraries:\n"
	c, err := load(t, base+"  temporary:\n"+
		"    - {name: Kids, type: movies, match: {rating: [G, PG], language: english}}\n    - {name: Rest, type: movies}\n")
	if err != nil {
		t.Fatal(err)
	}
	kids := c.Libraries.Temporary[0].Match
	for want, d := range map[bool]Details{true: {Rating: "pg", Language: "English"}, false: {Rating: "PG", Language: "French"}} {
		if kids.Matches(d) != want {
			t.Errorf("%+v: want %v", d, want)
		}
	}
	for yaml, want := range map[string]string{
		"  temporary: [{type: movies}]":                                                         "no name",
		"  temporary: [{name: A, type: films}]":                                                 "not movies or shows",
		"  temporary: [{name: A, type: movies}]\n  permanent: [{name: A, type: movies}]":        "named twice",
		"  temporary: [{name: A, type: movies}, {name: B, type: movies}]":                       "never be used",
		"  temporary: [{name: A, type: movies, match: {genre: war}}]":                           "needs a movies library without a match",
		"  temporary: [{name: A, type: movies, match: {genres: war}}, {name: B, type: movies}]": "genres",
	} {
		if _, err := load(t, base+yaml+"\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got error %v, want one about %s", yaml, err, want)
		}
	}
	for yaml, want := range map[string]string{
		"plex: {token: p}\nradarr: {url: http://r, api_key: k}\n":                                 "plex.url",
		"plex: {token: p, url: http://p}\nradarr: {url: http://r, api_key: k, root_folder: /m}\n": "not both",
	} {
		if _, err := load(t, yaml+"libraries: {temporary: [{name: A, type: movies}]}\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got error %v, want one about %s", err, want)
		}
	}
}

func TestLongRows(t *testing.T) {
	c := Default().ForYouRows
	if c.Films != 10 || c.Shows != 10 || c.FilmsOutNow != 0 || c.ShowsOutNow != 0 {
		t.Errorf("starts with %+v", c)
	}
	got, err := load(t, "radarr: {url: http://r, api_key: k}\ntorrent_client: {url: http://q}\nplex: {url: http://p, token: p}\nfor_you: true\nweb: {password: long enough for it}\n"+
		"for_you_rows: {enabled: true, films: 25, shows: 25, films_out_now: 25, shows_out_now: 25, per_day: 20}\n")
	if err != nil || got.ForYouRows.ShowsOutNow != 25 || got.ForYouRows.FilmsOutNow != 25 || got.ForYouRows.PerDay != 20 {
		t.Errorf("got %+v and %v", got.ForYouRows, err)
	}
}
