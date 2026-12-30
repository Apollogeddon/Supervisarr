package integration

import (
	"fmt"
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
)

const (
	trilogy = "Test Movie Trilogy 2020-2024 1080p BluRay x265-GRP"
)

// opened returns the videos that an app has read since it started, by name.
func opened(t *testing.T, a *app) map[string]int {
	t.Helper()
	logs, _ := filepath.Glob(filepath.Join(a.data, "logs", "*.debug*.txt"))
	if len(logs) == 0 {
		t.Fatalf("%s has no debug log", a.name)
	}
	out := map[string]int{}
	for _, name := range logs {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(b)) {
			if strings.Contains(line, "Getting media info from") {
				out[filepath.Base(strings.TrimSpace(line))]++
			}
		}
	}
	return out
}

// Radarr and Sonarr must import the files that are chosen in the torrent client, and never open the others.
func TestChoosesFilesInRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	t.Setenv("RADARR__LOG__LEVEL", "debug")
	t.Setenv("SONARR__LOG__LEVEL", "debug")
	media, downloads := t.TempDir(), t.TempDir()
	r := rig{fakes: startFakes(t), ahead: 1, torrents: true}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv"))
	video, err := os.ReadFile("testdata/episode.mkv")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("episodes of a season pack", func(t *testing.T) {
		needsSeriesPacks(t)
		var names []string
		for i := range 9 {
			names = append(names, fmt.Sprintf("%s/Season %d/S0%dE0%d.mkv", wholeShowName, i/3+1, i/3+1, i%3+1))
		}
		r.fakes.setFiles(t, downloads, video, names...)
		r.fakes.finishTorrent(wholeShowName, wholeShow, "tv-sonarr", downloads)
		s, _ := r.supervisor(t, false, config.Stream, fmt.Sprintf("s%d", finishedShow))
		sonarr := arr.NewSonarr(r.sonarr.url, apiKey)
		has := func() (ids []int) {
			episodes, err := sonarr.Episodes(t.Context(), 2)
			if err != nil {
				t.Error(err)
			}
			for _, e := range episodes {
				if e.HasFile {
					ids = append(ids, e.ID)
				}
			}
			return ids
		}
		pass := func() {
			t.Helper()
			if err := s.Pass(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.StartFrom(t.Context(), "series", 2, 14); err != nil {
			t.Fatal(err)
		}
		pass()
		r.wantGrabs(t, wholeShow)
		waitFor(t, r.sonarr, "the first episode", func() bool { return slices.Equal(has(), []int{11, 14}) })
		waitFor(t, r.sonarr, "a tidy queue", func() bool {
			pass()
			q, err := sonarr.QueuedEpisodes(t.Context())
			return err == nil && len(q) == 0
		})
		if err := s.StartFrom(t.Context(), "series", 2, 15); err != nil {
			t.Fatal(err)
		}
		waitFor(t, r.sonarr, "the next episode", func() bool { pass(); return slices.Equal(has(), []int{11, 14, 15}) })
		time.Sleep(2 * time.Second)
		r.wantGrabs(t)
		got := opened(t, r.sonarr)
		t.Logf("Sonarr opened %v", got)
		for name := range got {
			if name != "S02E01.mkv" && name != "S02E02.mkv" {
				t.Errorf("Sonarr opened %s", name)
			}
		}

		// The rest of a season from before that is in the same pack, without another search.
		if err := s.GetAll(t.Context(), "series", 2, 1); err != nil {
			t.Fatal(err)
		}
		waitFor(t, r.sonarr, "a whole season", func() bool { pass(); return slices.Equal(has(), []int{11, 12, 13, 14, 15}) })
		r.wantGrabs(t)
		for name := range opened(t, r.sonarr) {
			if strings.HasPrefix(name, "S03") || name == "S02E03.mkv" {
				t.Errorf("Sonarr opened %s", name)
			}
		}
	})
	seasons := func(name string, n int) (out []string) {
		for i := range n {
			out = append(out, fmt.Sprintf("%s/Season %d/S0%dE0%d.mkv", name, i/3+1, i/3+1, i%3+1))
		}
		return out
	}
	// library is the size of each episode there.
	library := func() map[string]int64 {
		out := map[string]int64{}
		files, _ := filepath.Glob(filepath.Join(media, "tv", "Finished Show", "*", "*.mkv"))
		for _, f := range files {
			if info, err := os.Stat(f); err == nil {
				out[f] = info.Size()
			}
		}
		return out
	}
	inUse := func(t *testing.T) {
		t.Helper()
		needsSeriesPacks(t)
		before := library()
		if len(before) < 4 {
			t.Fatalf("too little was imported: %v", before)
		}
		// Another indexer has the same torrent by another name, which claims season 3 as well.
		r.fakes.pack, r.fakes.packHash = "Finished Show S01-S03 1080p BluRay x265-ALT", wholeShow
		r.fakes.setFiles(t, downloads, video, seasons(wholeShowName, 6)...)
		r.fakes.finishTorrent(wholeShowName, wholeShow, "tv-sonarr", downloads)
		dropped := len(r.fakes.dropped)
		for _, quiet := range []bool{false, true} {
			// Without the hash it only turns out once Sonarr has grabbed it.
			r.fakes.quiet = quiet
			s, _ := r.supervisor(t, false, config.Stream, fmt.Sprintf("s%d", finishedShow))
			if err := s.StartFrom(t.Context(), "series", 2, 17); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if err := s.Pass(t.Context()); err != nil {
					t.Fatal(err)
				}
				time.Sleep(2 * time.Second)
			}
			if quiet {
				r.wantGrabs(t, wholeShow)
			} else {
				r.wantGrabs(t)
			}
			waitFor(t, r.sonarr, "a tidy queue", func() bool {
				q, err := arr.NewSonarr(r.sonarr.url, apiKey).QueuedEpisodes(t.Context())
				return err == nil && len(q) == 0
			})
		}
		r.fakes.quiet = false
		if len(r.fakes.dropped) != dropped {
			t.Errorf("dropped %v", r.fakes.dropped[dropped:])
		}
		for _, f := range r.fakes.files {
			if f["priority"] != 1 {
				t.Errorf("switched off %v", f["name"])
			}
		}
		if after := library(); !maps.Equal(before, after) {
			t.Errorf("the library had %v and has %v", before, after)
		}
	}
	t.Run("a pack in use that lacks the next episode", inUse)
	t.Run("a pack of a show that was removed and added again", func(t *testing.T) {
		needsSeriesPacks(t)
		// Sonarr keeps the files, and forgets where they came from.
		if code := r.sonarr.call(t, http.MethodDelete, "series/2?deleteFiles=false", nil, nil); code != http.StatusOK {
			t.Fatalf("removing the show: status %d", code)
		}
		waitFor(t, r.sonarr, "the show gone", func() bool {
			var left []row
			r.sonarr.call(t, http.MethodGet, "series", nil, &left)
			// It drops the episodes and files a moment after the show, and until then they have the numbers that are used again.
			return len(left) == 0 && r.sonarr.count(t, `SELECT COUNT(*) FROM "Episodes" WHERE "SeriesId" = 2`) == 0 &&
				r.sonarr.count(t, `SELECT COUNT(*) FROM "EpisodeFiles" WHERE "SeriesId" = 2`) == 0
		})
		seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv"))
		waitFor(t, r.sonarr, "the files that are there", func() bool {
			r.sonarr.call(t, http.MethodPost, "command", map[string]any{"name": "RescanSeries", "seriesId": 2}, nil)
			var files []row
			r.sonarr.call(t, http.MethodGet, "episodefile?seriesId=2", nil, &files)
			return len(files) >= 5
		})
		if imports, err := arr.NewSonarr(r.sonarr.url, apiKey).ImportsFrom(t.Context(), wholeShow); err != nil || len(imports) > 0 {
			t.Fatalf("Sonarr still knows of %v, %v", imports, err)
		}
		inUse(t)
	})
	t.Run("another pack when one has the wrong episodes", func(t *testing.T) {
		needsSeriesPacks(t)
		// Sonarr lists the episodes that are there already as well, and the first is one of those.
		const name = "Finished Show S02-S03 1080p BluRay x265-GRP"
		before := library()
		r.fakes.pack, r.fakes.packHash = name, wrongPack
		r.fakes.setFiles(t, downloads, video, seasons(name, 3)...)
		r.fakes.finishTorrent(name, wrongPack, "tv-sonarr", downloads)
		s, dir := r.supervisor(t, false, config.Stream, fmt.Sprintf("s%d", finishedShow))
		if err := s.StartFrom(t.Context(), "series", 2, 17); err != nil {
			t.Fatal(err)
		}
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
		r.wantGrabs(t, wrongPack)
		if want := wrongPack + " true"; !slices.Contains(r.fakes.dropped, want) {
			t.Errorf("dropped %v, want %s", r.fakes.dropped, want)
		}
		if got := metrics(t, dir, `SELECT reason FROM decisions WHERE action = 'turn down'`); len(got) != 1 || !strings.HasSuffix(got[0], name) {
			t.Errorf("said %q", got)
		}
		if after := library(); !maps.Equal(before, after) {
			t.Errorf("the library had %v and has %v", before, after)
		}
	})
	t.Run("another film when one has a program in it", func(t *testing.T) {
		seedRadarr(t, r.radarr, filepath.Join(media, "movies"))
		const name = "Test Movie 2020 1080p WEB-DL x264-POP"
		r.fakes.setFiles(t, downloads, video, name+"/Test.Movie.2020.1080p.WEB-DL.x264-POP.mkv", name+"/setup.exe")
		r.fakes.finishTorrent(name, movieWeb, "radarr", downloads)
		dir := r.pass(t, false, config.Stream, fmt.Sprintf("m%d", keptMovie))
		r.wantGrabs(t, hash(5), movieWeb)
		if want := movieWeb + " true"; !slices.Contains(r.fakes.dropped, want) {
			t.Errorf("dropped %v, want %s", r.fakes.dropped, want)
		}
		if got := metrics(t, dir, `SELECT reason FROM decisions WHERE action = 'turn down'`); got[0] != "it has a program in it, setup.exe: "+name {
			t.Errorf("said %q", got)
		}
		if files, _ := filepath.Glob(filepath.Join(media, "movies", "Test Movie", "*")); len(files) > 0 {
			t.Errorf("Radarr imported %v", files)
		}
	})
	t.Run("a film of a collection", func(t *testing.T) {
		r.fakes.films = trilogy
		r.fakes.setFiles(t, downloads, video, trilogy+"/Test.Movie.2020.1080p.BluRay.x265-GRP.mkv", trilogy+"/Other.Movie.2022.1080p.BluRay.x265-GRP.mkv")
		r.fakes.finishTorrent(trilogy, collection, "radarr", downloads)
		s, _ := r.supervisor(t, false, config.Stream, fmt.Sprintf("m%d", keptMovie))
		waitFor(t, r.radarr, "the film", func() bool {
			if err := s.Pass(t.Context()); err != nil {
				t.Fatal(err)
			}
			files, _ := filepath.Glob(filepath.Join(media, "movies", "Test Movie", "*.mkv"))
			return len(files) == 1
		})
		r.wantGrabs(t, collection)
		got := opened(t, r.radarr)
		t.Logf("Radarr opened %v", got)
		if got["Test.Movie.2020.1080p.BluRay.x265-GRP.mkv"] == 0 || len(got) != 1 {
			t.Errorf("Radarr opened %v", got)
		}
	})
}
