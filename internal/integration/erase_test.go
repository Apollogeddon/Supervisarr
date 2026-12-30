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

// fetched are a film and a season that supervisarr fetched, and that are on the watchlist.
type fetched struct {
	rig
	*supervisor.Supervisor
	at                   shelf
	movies, tv           string
	film, season, theirs string // hashes
	onFilm, onShow       string // on the watchlist
}

func fetchBoth(t *testing.T, streams string) fetched {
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
	onFilm, onShow := fmt.Sprintf("m%d", keptMovie), ""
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
	return fetched{r, s, at, movies, tv, hash(film), hash(season), hash(foreign), onFilm, onShow}
}

func removesTitles(t *testing.T, streams string) {
	t.Helper()
	r := fetchBoth(t, streams)
	s, at, movies, tv := r.Supervisor, r.at, r.movies, r.tv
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
	r.fakes.setWatchlist(append(slices.Clone(r.fakes.watchlist), "m999999")...)
	if err := s.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := r.fakes.has(); !slices.Equal(got, []string{r.theirs}) {
		t.Errorf("the client has %v", got)
	}
	if slices.Contains(r.fakes.watchlist, r.onFilm) || slices.Contains(r.fakes.watchlist, r.onShow) {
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

// The apps go on having the title, and must not fetch it again.
func TestRemovesFilesFromRealApps(t *testing.T) { eachClient(t, removesFiles) }

func removesFiles(t *testing.T, streams string) {
	t.Helper()
	r := fetchBoth(t, streams)
	episodes, err := r.at.sonarr.Episodes(t.Context(), 3)
	if err != nil {
		t.Fatal(err)
	}
	byNumber := map[int]int{}
	for _, e := range episodes {
		if e.Season == 1 {
			byNumber[e.Number] = e.ID
		}
	}
	remove := func(kind string, id int, which supervisor.Which) {
		t.Helper()
		if gone, err := r.RemoveFiles(t.Context(), kind, id, which); err != nil || gone {
			t.Fatalf("%s %+v: gone %t, %v", kind, which, gone, err)
		}
		if err := r.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	files := func() (here, monitored []int) {
		t.Helper()
		all, err := r.at.sonarr.Episodes(t.Context(), 3)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range all {
			if e.Season == 1 && e.HasFile {
				here = append(here, e.Number)
			}
			if e.Season == 1 && e.Monitored {
				monitored = append(monitored, e.Number)
			}
		}
		return here, monitored
	}

	// The other episode still uses the download.
	remove("series", 3, supervisor.Which{Episodes: []int{byNumber[1]}})
	if here, monitored := files(); !slices.Equal(here, []int{2}) || slices.Contains(monitored, 1) {
		t.Errorf("has episodes %v, monitors %v", here, monitored)
	}
	if !slices.Contains(r.fakes.has(), r.season) {
		t.Error("the download went while an episode still used it")
	}
	remove("series", 3, supervisor.Which{Seasons: []int{1}})
	remove("movie", 1, supervisor.Which{All: true})
	if here, monitored := files(); len(here) > 0 || len(monitored) > 0 || r.at.film(1) != "" {
		t.Errorf("has episodes %v, monitors %v, and the film is from %q", here, monitored, r.at.film(1))
	}
	left := []string{r.theirs}
	if streams != "" { // more of a stream's pack may be wanted while the show is on the watchlist
		left = []string{r.season, r.theirs}
	}
	if got := r.fakes.has(); !slices.Equal(got, left) {
		t.Errorf("the client has %v", got)
	}
	if !slices.Contains(r.fakes.watchlist, r.onFilm) || !slices.Contains(r.fakes.watchlist, r.onShow) {
		t.Errorf("the watchlist has %v", r.fakes.watchlist)
	}
	if !hasTitle(r.radarr.titles(t, "movie"), 1) {
		t.Error("Radarr lost the film")
	}

	// Without files, taking it off the watchlist is all it takes.
	r.fakes.setWatchlist(append(slices.Clone(r.fakes.watchlist), "m999999")...)
	for kind, id := range map[string]int{"movie": 1, "series": 3} {
		if gone, err := r.Unlist(t.Context(), kind, id); err != nil || !gone {
			t.Fatalf("%s: gone %t, %v", kind, gone, err)
		}
	}
	if err := r.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(r.fakes.watchlist, r.onFilm) || slices.Contains(r.fakes.watchlist, r.onShow) || hasTitle(r.radarr.titles(t, "movie"), 1) || hasTitle(r.sonarr.titles(t, "series"), 3) {
		t.Errorf("they're still there: %v", r.fakes.watchlist)
	}
	if got := r.fakes.has(); !slices.Equal(got, []string{r.theirs}) {
		t.Errorf("the client still has %v", got)
	}
}

// A stream that leaves the watchlist stays in its app until its files are removed.
func TestLetsGoOfStreamsInRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	r := fetchBoth(t, t.TempDir())
	// Another title is on the watchlist, or a pass would take it for a bad reply.
	r.fakes.setWatchlist("m999999")
	for range 2 {
		if err := r.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if r.at.film(1) == "" || !strings.HasPrefix(r.at.seasons(), "21") || !slices.Contains(r.fakes.has(), r.season) {
		t.Fatalf("the film is from %q, the show from %s, the client has %v", r.at.film(1), r.at.seasons(), r.fakes.has())
	}
	for kind, id := range map[string]int{"movie": 1, "series": 3} {
		d, err := r.Details(t.Context(), kind, id)
		if err != nil || !d.LetGo {
			t.Errorf("%s: let go %t, %v", kind, d.LetGo, err)
		}
		if gone, err := r.RemoveFiles(t.Context(), kind, id, supervisor.Which{All: true}); err != nil || !gone {
			t.Errorf("%s: gone %t, %v", kind, gone, err)
		}
	}
	if err := r.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := r.fakes.has(); !slices.Equal(got, []string{r.theirs}) || hasTitle(r.radarr.titles(t, "movie"), 1) || hasTitle(r.sonarr.titles(t, "series"), 3) {
		t.Errorf("they're still there, and the client has %v", got)
	}
}

func hasTitle(titles []titleInfo, id int) bool {
	return slices.ContainsFunc(titles, func(t titleInfo) bool { return t.ID == id })
}
