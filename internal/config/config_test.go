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
		ok + "torrent: {url: qbittorrent}\n":                                                          "torrent.url",
		ok + "torrent: {username: me}\n":                                                              "torrent needs a url",
		ok + "torrent: {url: http://q, save_folder: saved}\n":                                         "torrent.save_folder",
		ok + "torrent: {url: http://q, stream_folder: streams}\n":                                     "torrent.stream_folder",
		ok + "torrent: {url: http://q, stream_folder: /a/b/, save_folder: /a}\n":                      "one in the other",
		ok + "torrent: {url: http://q, stream_folder: /a, save_folder: /a/b}\n":                       "one in the other",
		ok + "torrent: {url: http://q, stream_folder: /a/, save_folder: /a}\n":                        "can't be the same",
		ok + "torrent: {stream_folder: /streams}\n":                                                   "torrent needs a url",
		ok + "torrent: {save_folder: /saved}\n":                                                       "torrent needs a url",
		ok + "web: {password: short}\n":                                                               "web.password",
		ok + "for_you: true\n":                                                                        "SUPERVISARR_PASSWORD",
		ok + "for_you: {enabled: true}\n":                                                             "SUPERVISARR_PASSWORD",
		ok + "for_you: {liked_after: 0}\n":                                                            "for_you.liked_after",
		ok + "for_you: {dropped_after_days: -1}\n":                                                    "for_you.dropped_after_days",
		ok + "for_you: {liked: 3}\n":                                                                  "liked",
		ok + "for_you: maybe\n":                                                                       "for_you",
		ok + "releases: {retry_after: 30m}\n":                                                         "releases.retry_after",
		ok + "releases: {retry_new: 5m}\n":                                                            "releases.retry_new",
		ok + "releases: {retry_after: 2h, retry_new: 3h}\n":                                           "releases.retry_new",
		ok + "languages: {audio: [original, Klingon]}\n":                                              `languages.audio: "Klingon"`,
		ok + "languages: {subtitles: ' '}\n":                                                          "languages.subtitles",
		ok + "languages: {sound: English}\n":                                                          "sound",
		ok + "better_copies: true\n":                                                                  "SUPERVISARR_PASSWORD",
		"plex: {token: p, url: http://p, ratings: metacritic}\nradarr: {url: http://r, api_key: k}\n": "plex.ratings",
		"plex: {token: p, ratings: tmdb}\nradarr: {url: http://r, api_key: k}\n":                      "plex.url",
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
		ok + "better_copies: true\n":      "",
		ok + "watchlst: {mode: stream}\n": "watchlst",
		ok + "interval: 1s\n":             "interval",
		ok + "web: {api_key: short}\n":    "web.api_key",
		"interval: 5m\n":                  "radarr.url or sonarr.url",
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

func TestSetsUpPlex(t *testing.T) {
	const ok = "radarr: {url: http://r, api_key: k}\nplex: {url: http://p, token: p"
	for yaml, want := range map[string]Plex{
		"}\n":                 {},
		", discover: true}\n": {Discover: true},
		", set_up: true}\n":   {SetUp: true, TurnOffAnalysis: true, TurnOffAutoTrash: true, AllowDeleting: true, Discover: true},
		// What the file says of one wins, and the rest of the file is still read.
		", set_up: true, turn_off_analysis: false, discover: false, language: en-AU}\n": {SetUp: true, TurnOffAutoTrash: true, AllowDeleting: true, Language: "en-AU"},
	} {
		want.URL, want.Token = "http://p", "p"
		if got, err := load(t, ok+yaml); err != nil || got.Plex != want || got.Radarr.APIKey != "k" || !got.DryRun {
			t.Errorf("%s: got %+v and %v", yaml, got.Plex, err)
		}
	}
	for _, key := range []string{"set_up", "allow_deleting"} {
		if _, err := load(t, "radarr: {url: http://r, api_key: k}\nplex: {token: p, "+key+": true}\n"); err == nil || !strings.Contains(err.Error(), "plex."+key+" needs plex.url") {
			t.Errorf("%s without a server: %v", key, err)
		}
	}
}

func TestFoldersForStreamsAndSavingCanBeSideBySide(t *testing.T) {
	c := Default()
	c.Torrent.SaveFolder, c.Torrent.StreamFolder = "/media/streams-saved", "/media/streams"
	if err := c.validate(); err != nil && strings.Contains(err.Error(), "stream_folder") {
		t.Error(err)
	}
}

func TestForYouIsOnOrSetInFull(t *testing.T) {
	const ok = "plex: {token: p}\nradarr: {url: http://r, api_key: k}\nweb: {password: 1234567890123456}\n"
	for yaml, want := range map[string]ForYou{
		"":                 {false, 6, 60},
		"for_you: false\n": {false, 6, 60},
		"for_you: true\n":  {true, 6, 60},
		"for_you: {enabled: true, liked_after: 4}\n":        {true, 4, 60},
		"for_you: {dropped_after_days: 0, enabled: true}\n": {true, 6, 0},
	} {
		c, err := load(t, ok+yaml)
		if err != nil || c.ForYou != want {
			t.Errorf("%q: got %+v, %v, want %+v", yaml, c.ForYou, err, want)
		}
	}
}
