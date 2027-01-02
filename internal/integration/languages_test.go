package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/lang"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// What the apps say of the languages in a file, and which they read in the name of a release, only the real ones show.
func TestReadsLanguagesInRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	media := t.TempDir()
	r := rig{fakes: startFakes(t), eager: true}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedRadarr(t, r.radarr, filepath.Join(media, "movies"))
	seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv"))
	const japanese = `SET "OriginalLanguage" = 8`
	r.radarr.exec(t, `UPDATE "MovieMetadata" `+japanese)
	r.sonarr.exec(t, `UPDATE "Series" `+japanese)
	r.sonarr.exec(t, `UPDATE "EpisodeFiles" SET "Languages" = '[8]'`) // as the app has it when nothing says

	// One has Japanese, English and Japanese to listen to, with English and French subtitles. The sound of the
	// other doesn't say, and it has no subtitles. The first episode is no video at all.
	for name, from := range map[string]string{
		"movies/Test Movie/Test Movie 2020 480p WEB-DL.mkv":             "languages.mkv",
		"tv/Finished Show/Finished Show S02E01 480p WEB-DL.mkv":         "languages.mkv",
		"tv/Finished Show/Finished Show S02E02 480p WEB-DL.mkv":         "episode.mkv",
		"tv/Finished Show/Finished Show S03E01 480p WEB-DL.mkv":         "languages.mkv",
		"tv/Finished Show/Finished Show S03E02 480p ITALIAN WEB-DL.mkv": "episode.mkv",
	} {
		video, err := os.ReadFile(filepath.Join("testdata", from))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mkdirFor(t, filepath.Join(media, name)), video, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.radarr.call(t, http.MethodPost, "command", map[string]any{"name": "RescanMovie", "movieId": 1}, nil)
	r.sonarr.call(t, http.MethodPost, "command", map[string]any{"name": "RescanSeries", "seriesId": 2}, nil)

	r.fakes.results = func(q url.Values) (out string) {
		if q.Get("cat") != "" && q.Get("cat") != "2040" {
			return ""
		}
		for i, name := range []string{
			"Test Movie 2020 ITALIAN 1080p WEB-DL x265-G1", "Test Movie 2020 1080p WEB-DL x265-G2",
			"Test Movie 2020 Dual-Audio 1080p WEB-DL x265-G3", "Test Movie 2020 JAPANESE ENGLISH 1080p WEB-DL x265-G4",
		} {
			out += result(name, 50, hash(i+1), 2040)
		}
		return out
	}
	cfg := r.config(true, config.Stream)
	cfg.Languages = config.Languages{Audio: config.Values{"original", "English"}, Subtitles: config.Values{"English"}}
	s := r.start(t, cfg, t.TempDir())

	both, subtitles := []string{"Japanese", "English"}, []string{"English", "French"}
	some := func(name string, subtitles bool) supervisor.Lacking {
		return supervisor.Lacking{Language: lang.Language{Name: name, Subtitles: subtitles}, Some: true}
	}
	for kind, want := range map[string][]supervisor.Speaks{
		"movie": {{Audio: both, Subtitles: subtitles}},
		"series": {
			{Season: 1},
			{Season: 2, Lacks: []supervisor.Lacking{some("English", true)}},
			{Season: 3, Lacks: []supervisor.Lacking{some("Japanese", false), some("English", false), some("English", true)}},
		},
	} {
		var got []supervisor.Speaks
		for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			d, err := s.Details(t.Context(), kind, map[string]int{"movie": 1, "series": 2}[kind])
			if err != nil {
				t.Fatal(err)
			}
			if got = d.Speaks; fmt.Sprint(got) == fmt.Sprint(want) {
				break
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s speaks %+v, want %+v", kind, got, want)
		}
	}

	// Only of the one that is no video did Sonarr find nothing, and it's an old one.
	if err := s.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	d, err := s.Details(t.Context(), "series", 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, season := range d.Seasons {
		for _, e := range season.Episodes {
			if want := map[bool]supervisor.Blank{true: supervisor.NoVideo}[season.Number == 1 && e.Number == 1]; e.Blank != want {
				t.Errorf("S%02dE%02d: %q is missing, want %q", season.Number, e.Number, e.Blank, want)
			}
		}
	}

	o := offered(t, s, "movie", 1, "", 0)
	effects := map[string]map[string]lang.Effect{}
	var order []string
	for _, c := range append(o.Choices, o.TurnedDown...) {
		title := c.Parts[0].Title
		name := title[len(title)-2:]
		order, effects[name] = append(order, name), map[string]lang.Effect{}
		for _, l := range c.Changes() {
			effects[name][l.Name] = l.Effect
		}
	}
	if want := []string{"G3", "G4", "G2", "G1"}; !reflect.DeepEqual(order, want) {
		t.Errorf("offers %v, want %v", order, want)
	}
	has := map[string]lang.Effect{"Japanese": lang.Included, "English": lang.Included}
	for i, want := range []map[string]lang.Effect{has, has, {"English": lang.MayLose}, {"Japanese": lang.Loses, "English": lang.Loses}} {
		if got := effects[order[i]]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s changes %v, want %v", order[i], got, want)
		}
	}
}

func mkdirFor(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}
