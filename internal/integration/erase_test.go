package integration

import (
	"errors"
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
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// The apps delete the folders, and forget the history that says which torrents were for the title.
func TestRemovesTitlesFromRealApps(t *testing.T) { eachClient(t, removesTitles) }

func removesTitles(t *testing.T, streams string) {
	t.Helper()
	media, downloads := t.TempDir(), t.TempDir()
	movies, tv := filepath.Join(media, "movies"), filepath.Join(media, "tv")
	r := rig{fakes: startFakes(t), eager: true, torrents: true}
	r.fakes.streams = streams
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, movies, r.fakes.url, 2040)
	r.sonarr.configure(t, tv, r.fakes.url, 5040)
	seedRadarr(t, r.radarr, movies)
	r.radarr.exec(t, `UPDATE "MovieMetadata" SET "Runtime" = 3`)
	seedLongShow(t, r.sonarr, tv)
	r.radarr.exec(t, `UPDATE "Movies" SET "Tags" = '[]' WHERE "Id" = 2`)
	if streams == "" { // once as downloads, and once as streams
		r.radarr.exec(t, `UPDATE "Movies" SET "Tags" = '[]'`)
		r.sonarr.exec(t, `UPDATE "Series" SET "Tags" = '[]'`)
	}
	video, err := os.ReadFile("testdata/episode.mkv")
	if err != nil {
		t.Fatal(err)
	}
	const film, season, foreign = 0x20, 0x21, 0x22
	filmName, seasonName := "Test Movie 2020 1080p BluRay x265-GRP", "Long Show S01 1080p BluRay x265-GRP"
	r.fakes.offer(t, hash(film), filmName, downloads, video, 1, filmName+".mkv")
	r.fakes.offer(t, hash(season), seasonName, downloads, video, 1, "Long.Show.S01E01.1080p.BluRay.x265-GRP.mkv", "Long.Show.S01E02.1080p.BluRay.x265-GRP.mkv")
	r.fakes.offer(t, hash(foreign), "Something of yours", downloads, video, 1, "x.mkv")
	r.fakes.many[hash(foreign)].added = true
	r.fakes.results = func(q url.Values) string {
		if strings.Contains(q.Get("cat"), "2040") {
			return strings.ReplaceAll(result(filmName, 50, hash(film), 2040), "1500000000", strconv.Itoa(100_000_000))
		}
		return strings.ReplaceAll(result(seasonName, 50, hash(season), 5040), "1500000000", strconv.Itoa(100_000_000))
	}
	onFilm, onShow, other := fmt.Sprintf("m%d", keptMovie), "", "m999999"
	var shows []struct{ ID, TvdbID int }
	r.sonarr.call(t, http.MethodGet, "series", nil, &shows)
	for _, sh := range shows {
		if sh.ID == 3 {
			onShow = fmt.Sprintf("s%d", sh.TvdbID)
		}
	}
	r.fakes.setWatchlist(onFilm, onShow)
	s := r.start(t, r.config(false, config.Stream), t.TempDir())
	at := shelf{t, arr.NewRadarr(r.radarr.url, apiKey), arr.NewSonarr(r.sonarr.url, apiKey)}
	for kind, id := range map[string]int{"movie": 1, "series": 3} {
		if err := s.GetAgain(t.Context(), kind, id); err != nil {
			t.Fatal(err)
		}
	}
	if streams != "" {
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, r.radarr, "the film", func() bool { return at.film(1) == hash(film) })
	waitFor(t, r.sonarr, "the season", func() bool { return strings.HasPrefix(at.seasons(), "21") })
	r.fakes.wasTold(t, true, hash(film), hash(season))
	beside := []string{filepath.Join(movies, "Gone Movie", "mine.txt"), filepath.Join(tv, "Another Show", "mine.txt")}
	for _, file := range beside {
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte("x"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	paths := map[string]string{}
	for _, m := range r.radarr.titles(t, "movie") {
		if strings.HasSuffix(m.Path, "Test Movie") {
			paths["movie"] = m.Path
		}
	}
	paths["series"] = filepath.Join(tv, "Long Show")
	for kind, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}

	// Not while its folder has another title in it.
	r.radarr.exec(t, `UPDATE "Movies" SET "Path" = ? WHERE "Id" = 2`, filepath.Join(paths["movie"], "Gone Movie"))
	if err := s.Remove(t.Context(), "movie", 1); !errors.Is(err, supervisor.ErrSharedFolder) || at.film(1) == "" {
		t.Fatalf("got %v, the film is from %q", err, at.film(1))
	}
	r.radarr.exec(t, `UPDATE "Movies" SET "Path" = ? WHERE "Id" = 2`, filepath.Join(movies, "Gone Movie"))

	for kind, id := range map[string]int{"movie": 1, "series": 3} {
		if err := s.Remove(t.Context(), kind, id); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	waitFor(t, r.radarr, "the folders to go", func() bool {
		_, err := os.Stat(paths["movie"])
		_, err2 := os.Stat(paths["series"])
		return os.IsNotExist(err) && os.IsNotExist(err2)
	})
	for _, file := range beside {
		if _, err := os.Stat(file); err != nil {
			t.Error(err)
		}
	}
	// Another title is on the watchlist, or a pass would take it for a bad reply.
	r.fakes.setWatchlist(append(slices.Clone(r.fakes.watchlist), other)...)
	if err := s.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := r.fakes.has(); !slices.Equal(got, []string{hash(foreign)}) {
		t.Errorf("the client has %v", got)
	}
	if slices.Contains(r.fakes.watchlist, onFilm) || slices.Contains(r.fakes.watchlist, onShow) {
		t.Errorf("the watchlist has %v", r.fakes.watchlist)
	}
	for _, m := range r.radarr.titles(t, "movie") {
		if m.Path == paths["movie"] {
			t.Error("Radarr has the film again")
		}
	}
	for app, path := range map[*app]string{r.radarr: "exclusions", r.sonarr: "importlistexclusion"} {
		var kept []any
		if app.call(t, http.MethodGet, path, nil, &kept); len(kept) > 0 {
			t.Errorf("%s has %v", path, kept)
		}
	}
}
