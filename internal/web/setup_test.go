package web

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

func configured(t *testing.T, yaml string) config.Config {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "c.yaml")
	text := "data_dir: '" + dir + "'\nplex: {token: plex-secret, url: http://plex}\nradarr: {url: http://r, api_key: radarr-secret, quality_profile: HD}\nsonarr: {url: http://s, api_key: k, quality_profile: HD}\n" + yaml
	if !strings.Contains(yaml, "web:") {
		text += "web: {password: page-secret-long}\n"
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSetupShowsSettings(t *testing.T) {
	t.Parallel()
	f := &fakeSource{settings: configured(t, `
watchlist: {mode: stream, only: [One, Two]}
releases: {stalled_after: 90m, min_seeders: 7}
languages: {audio: [original, English]}
libraries:
  temporary: [{name: Streamed, type: movies}, {name: More, type: shows}]
  permanent: [{name: Films, type: movies}, {name: Drawn, type: shows, match: {genre: anime}}, {name: Series, type: shows}]
`)}
	_, body, _ := send(t, f, get("/setup"))
	for _, want := range []string{
		">Streamed<svg", ">90 minutes<svg", ">7<svg", ">Original, English<svg", `<option value="false">2 titles</option>`,
		`name="stream.ahead"`, `<option value="5m" selected>5 minutes</option>`, "<dd>HD<svg",
		"<b>Streamed</b><span>Streamed films</span>", "<b>Series</b><span>Shows</span>", "<b>Drawn</b><span>Anime</span>", "Save it", `href="/setup" aria-current="page"`, "Set in the config file",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q", want)
		}
	}
	for _, never := range []string{"secret", `name="watchlist.mode"`, `name="download.ahead"`} {
		if strings.Contains(body, never) {
			t.Errorf("has %q", never)
		}
	}
}

func TestSetupThatOnlyShows(t *testing.T) {
	t.Parallel()
	f := &fakeSource{settings: configured(t, "web: {password: page-secret-long, setup: view}\n")}
	_, body, _ := send(t, f, get("/setup"))
	if strings.Contains(body, "<select") || strings.Contains(body, "<input") || strings.Contains(body, "Save it") || strings.Count(body, "Set in the config file") != 1 {
		t.Error("something can be changed, or the lock is there more than once")
	}
	res, _, _ := send(t, f, form("/setup", url.Values{"interval": {"10m"}}))
	if f.settings.Interval != 5*time.Minute || res.Header().Get("Location") != "/setup" {
		t.Errorf("changed it: %s", f.settings.Interval)
	}
}

func TestSavesSettings(t *testing.T) {
	t.Parallel()
	f := &fakeSource{settings: configured(t, "watchlist: {mode: stream}\n")}
	res, _, _ := send(t, f, form("/setup", url.Values{
		"interval": {"10m"}, "dry_run": {"false"}, betterKeys: {"100"}, "languages.subtitles": {"English"}, "watchlist.follow": {"off"},
		"watchlist.mode": {"download"}, "data_dir": {"/"}, // which it may not
	}))
	c := f.settings
	if res.Code != http.StatusSeeOther || res.Header().Get("Location") != "/setup?done=saved" {
		t.Fatalf("status %d", res.Code)
	}
	if c.Interval != 10*time.Minute || c.DryRun || !c.BetterCopies || c.BetterCopiesGain != 100 || len(c.Languages.Subtitles) != 1 || c.Watchlist.Mode != config.Stream || c.DataDir == "/" {
		t.Errorf("got %+v", c)
	}
	_, body, _ := send(t, f, get("/setup?done=saved"))
	if !strings.Contains(body, "Saved.") || !strings.Contains(body, "From 100 points") {
		t.Error("doesn't say so")
	}
	if send(t, f, form("/setup", url.Values{betterKeys: {"off"}})); f.settings.BetterCopies {
		t.Error("better copies are still on")
	}
}

func TestSettingsThatCantBeSaved(t *testing.T) {
	t.Parallel()
	f := &fakeSource{settings: configured(t, "")}
	res, body, _ := send(t, f, form("/setup", url.Values{"languages.audio": {"<Nonsense>"}, "interval": {"10m"}}))
	if res.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "Nothing was saved.") || !strings.Contains(body, `value="&lt;Nonsense&gt;"`) ||
		!strings.Contains(body, `<option value="10m" selected>`) || f.settings.Interval != 5*time.Minute {
		t.Errorf("status %d, interval %s: %s", res.Code, f.settings.Interval, body)
	}
	f.err = errors.New("disk full")
	if res, body, _ = send(t, f, form("/setup", url.Values{"interval": {"10m"}})); res.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "Disk full.") {
		t.Errorf("status %d", res.Code)
	}
}
