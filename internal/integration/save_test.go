package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
)

// A film and the first season of a show are streamed, and then kept with the same files. It restarts at every step.
func TestKeepsWhatIsStreamedInRealApps(t *testing.T) { eachClient(t, keepsStreams) }

func keepsStreams(t *testing.T, streams string) {
	t.Helper()
	media := t.TempDir()
	downloads, saved := filepath.Join(media, "downloads"), filepath.Join(media, "saved")
	r := rig{fakes: startFakes(t), eager: true, torrents: true}
	r.fakes.streams = streams
	r.radarr, r.sonarr = startApps(t)
	keptFilms, keptShows := filepath.Join(media, "kept-movies"), filepath.Join(media, "kept-tv")
	streamFilms, streamShows := filepath.Join(media, "movies"), filepath.Join(media, "tv")
	r.radarr.configure(t, streamFilms, r.fakes.url, 2040)
	r.sonarr.configure(t, streamShows, r.fakes.url, 5040)
	r.radarr.addRoot(t, keptFilms)
	r.sonarr.addRoot(t, keptShows)
	seedRadarr(t, r.radarr, streamFilms)
	r.radarr.exec(t, `UPDATE "MovieMetadata" SET "Runtime" = 3`)
	seedLongShow(t, r.sonarr, streamShows)
	for a, bluray480 := range map[*app]int{r.radarr: 20, r.sonarr: 13} { // which is what they take the video for
		var profile map[string]any
		a.call(t, http.MethodGet, "qualityprofile/1", nil, &profile)
		profile["cutoff"], profile["upgradeAllowed"] = bluray480, true
		a.call(t, http.MethodPut, "qualityprofile/1", profile, nil)
	}
	video, err := os.ReadFile("testdata/episode.mkv")
	if err != nil {
		t.Fatal(err)
	}
	film, season := "Test Movie 2020 1080p BluRay x265-GRP", "Long Show S01 1080p BluRay x265-GRP"
	r.fakes.offer(t, hash(0x20), film, downloads, video, 1, film+".mkv")
	r.fakes.offer(t, hash(0x21), season, downloads, video, 1, "Long.Show.S01E01.1080p.BluRay.x265-GRP.mkv", "Long.Show.S01E02.1080p.BluRay.x265-GRP.mkv")
	r.fakes.results = func(q url.Values) string {
		out := result(season, 50, hash(0x21), 5040)
		if strings.Contains(q.Get("cat"), "2040") {
			out = result(film, 50, hash(0x20), 2040)
		}
		return strings.ReplaceAll(out, "1500000000", strconv.Itoa(100_000_000))
	}
	r.fakes.lists = true
	r.fakes.addLibrary("Streamed Shows", "show", streamShows)
	r.fakes.addLibrary("Streamed Movies", "movie", streamFilms)
	r.fakes.addLibrary("Kept Shows", "show", keptShows)
	r.fakes.addLibrary("Kept Movies", "movie", keptFilms)
	r.libraries.Permanent = []config.Library{{Name: "Kept Shows", Type: config.Shows}, {Name: "Kept Movies", Type: config.Movies}}
	cfg := r.config(false, config.Stream)
	cfg.Radarr.RootFolder, cfg.Sonarr.RootFolder, cfg.Torrent.SaveFolder = streamFilms, streamShows, saved
	r.fakes.setWatchlist(fmt.Sprintf("m%d", keptMovie), fmt.Sprintf("s%d", longShow))
	dir := t.TempDir()
	at := shelf{t, arr.NewRadarr(r.radarr.url, apiKey), arr.NewSonarr(r.sonarr.url, apiKey)}
	s := r.start(t, cfg, dir)
	pass := func() {
		t.Helper()
		s = r.start(t, cfg, dir)
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	waitFor(t, r.radarr, "the film", func() bool { return at.film(1) == hash(0x20) })
	waitFor(t, r.sonarr, "the season", func() bool { return strings.HasPrefix(at.seasons(), "21") })
	r.fakes.takeGrabs()
	videos := func(root string) (out []os.FileInfo) {
		_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error {
			if info, err := os.Stat(p); err == nil && strings.HasSuffix(p, ".mkv") {
				out = append(out, info)
			}
			return nil
		})
		return out
	}

	r.fakes.wasTold(t, true, hash(0x20), hash(0x21))
	titles := map[string]int{"movie": 1, "series": 3}
	for kind, id := range titles {
		if err := s.Keep(t.Context(), kind, id); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, r.sonarr, "the kept copies", func() bool {
		pass()
		if len(videos(keptFilms)) == 0 && len(videos(streamFilms)) != 1 || len(videos(keptShows)) < 2 && len(videos(streamShows)) != 2 {
			t.Fatal("a stream is gone before its copy is there")
		}
		for kind, id := range titles {
			d, err := s.Kept(t.Context(), kind, id)
			if err != nil || d.Keeping || d.Saving != nil {
				return false
			}
		}
		return len(videos(streamFilms))+len(videos(streamShows)) == 0
	})
	all := videos(saved)
	for root, want := range map[string]int{keptFilms: 1, keptShows: 2} {
		got := videos(root)
		if len(got) != want {
			t.Errorf("%s has %d files", root, len(got))
		}
		for _, f := range got {
			if !slices.ContainsFunc(all, func(o os.FileInfo) bool { return os.SameFile(f, o) }) {
				t.Errorf("%s in %s isn't the saved one", f.Name(), root)
			}
		}
	}
	if from := at.film(1); from != hash(0x20) {
		t.Errorf("the film is from %s", from)
	}
	if from := at.seasons(); from != "21 -- -- -- -- --" {
		t.Errorf("the seasons are from %s", from)
	}
	for kind, a := range map[string]*app{"movie": r.radarr, "series": r.sonarr} {
		var is struct {
			Path      string
			Tags      []int
			Monitored bool
		}
		a.call(t, http.MethodGet, fmt.Sprintf("%s/%d", kind, titles[kind]), nil, &is)
		if !strings.Contains(is.Path, "kept-") || len(is.Tags) != 0 || !is.Monitored {
			t.Errorf("the %s is %+v", kind, is)
		}
	}
	if n := r.monitoredEpisodes(t, 3); n != 12 {
		t.Errorf("%d episodes are monitored", n)
	}
	pass()
	if got := r.fakes.takeGrabs(); len(got) != 0 {
		t.Errorf("downloaded %v again", got)
	}
	if got := r.fakes.has(); !slices.Equal(got, []string{hash(0x20), hash(0x21)}) || len(r.fakes.dropped) != 0 {
		t.Errorf("the client has %v, and dropped %v", got, r.fakes.dropped)
	}
}
