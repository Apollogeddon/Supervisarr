package integration

import (
	"fmt"
	"maps"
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

// A film and the first season of a show are kept, and streamed again. It restarts at every step of that.
func TestStreamsWhatIsKeptInRealApps(t *testing.T) { eachClient(t, streamsKept) }

func streamsKept(t *testing.T, streams string) {
	t.Helper()
	media, downloads := t.TempDir(), t.TempDir()
	r := rig{fakes: startFakes(t), eager: true, torrents: true}
	r.fakes.streams = streams
	r.radarr, r.sonarr = startApps(t)
	keptFilms, keptShows := filepath.Join(media, "kept-movies"), filepath.Join(media, "kept-tv")
	streamFilms, streamShows := filepath.Join(media, "movies"), filepath.Join(media, "tv")
	r.radarr.configure(t, keptFilms, r.fakes.url, 2040)
	r.sonarr.configure(t, keptShows, r.fakes.url, 5040)
	r.radarr.addRoot(t, streamFilms) // both are empty, as when nothing is streamed yet
	r.sonarr.addRoot(t, streamShows)
	seedRadarr(t, r.radarr, keptFilms)
	r.radarr.exec(t, `UPDATE "MovieMetadata" SET "Runtime" = 3`)
	r.radarr.exec(t, `UPDATE "Movies" SET "Tags" = '[]'`)
	seedLongShow(t, r.sonarr, keptShows)
	r.sonarr.exec(t, `UPDATE "Series" SET "Tags" = '[]'`)
	// Their names no longer say where they are from.
	for a, name := range map[*app]map[string]any{
		r.radarr: {"renameMovies": true, "standardMovieFormat": "{Movie Title} ({Release Year})"},
		r.sonarr: {"renameEpisodes": true, "standardEpisodeFormat": "{Series Title} - S{season:00}E{episode:00}"},
	} {
		naming := map[string]any{}
		a.call(t, http.MethodGet, "config/naming", nil, &naming)
		maps.Copy(naming, name)
		a.call(t, http.MethodPut, fmt.Sprintf("config/naming/%v", naming["id"]), naming, nil)
	}
	video, err := os.ReadFile("testdata/episode.mkv")
	if err != nil {
		t.Fatal(err)
	}
	on := map[string]string{}
	seeders := 50
	r.fakes.results = func(q url.Values) (out string) {
		category := 5040
		if strings.Contains(q.Get("cat"), "2040") {
			category = 2040
		}
		for id, name := range on {
			if strings.HasPrefix(name, "Test Movie") == (category == 2040) {
				out += strings.ReplaceAll(result(name, seeders, id, category), "1500000000", strconv.Itoa(100_000_000))
			}
		}
		return out
	}
	offer := func(film, season int, quality string) {
		name := fmt.Sprintf("Test Movie 2020 1080p %s x265-G%02d", quality, film)
		on[hash(film)] = name
		r.fakes.offer(t, hash(film), name, downloads, video, 1, name+".mkv")
		name = fmt.Sprintf("Long Show S01 1080p %s x265-G%02d", quality, season)
		// Sonarr takes it for a special by the end, and says that it can't tell which episodes it has.
		on[hash(season)] = name + map[bool]string{true: " | Lange Serie (Seasons 1 + Specials)"}[season == 0x31]
		r.fakes.offer(t, hash(season), name, downloads, video, 1, fmt.Sprintf("Long.Show.S01E01.1080p.%s.x265-G%02d.mkv", quality, season), fmt.Sprintf("Long.Show.S01E02.1080p.%s.x265-G%02d.mkv", quality, season))
	}
	r.fakes.addLibrary("Kept Shows", "show", keptShows)
	r.fakes.addLibrary("Kept Movies", "movie", keptFilms)
	r.libraries.Permanent = []config.Library{{Name: "Kept Shows", Type: config.Shows}, {Name: "Kept Movies", Type: config.Movies}}
	cfg := r.config(false, config.Stream)
	cfg.Radarr.RootFolder, cfg.Sonarr.RootFolder = streamFilms, streamShows
	var film struct{ TmdbID int }
	r.radarr.call(t, http.MethodGet, "movie/1", nil, &film)
	r.fakes.findable = []string{fmt.Sprintf("m%d", film.TmdbID), fmt.Sprintf("s%d", longShow)}
	dir := t.TempDir()
	s := r.start(t, cfg, dir)
	at := shelf{t, arr.NewRadarr(r.radarr.url, apiKey), arr.NewSonarr(r.sonarr.url, apiKey)}
	titles := map[string]int{"movie": 1, "series": 3}

	offer(0x20, 0x21, "WEB-DL")
	for kind, id := range titles {
		if err := s.GetAgain(t.Context(), kind, id); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, r.radarr, "the film", func() bool { return at.film(1) == hash(0x20) })
	waitFor(t, r.sonarr, "the season", func() bool { return strings.HasPrefix(at.seasons(), "21") })
	r.fakes.wasTold(t, false, hash(0x20), hash(0x21))
	r.fakes.takeGrabs()
	onDisk := func(root string) int {
		found := 0
		_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error {
			if strings.HasSuffix(p, ".mkv") {
				found++
			}
			return nil
		})
		return found
	}
	// turnOff does so for both, and returns why that didn't work.
	turnOff := func() (why []string) {
		t.Helper()
		for kind, id := range titles {
			if err := s.KeepOff(t.Context(), kind, id); err != nil {
				t.Fatal(err)
			}
		}
		for kind, id := range titles {
			waitFor(t, r.sonarr, "the end of it for the "+kind, func() bool {
				s = r.start(t, cfg, dir)
				s.Swaps(t.Context())
				if onDisk(keptFilms)+onDisk(streamFilms) < 1 || onDisk(keptShows)+onDisk(streamShows) < 2 {
					t.Fatal("there was no copy left")
				}
				d, err := s.Kept(t.Context(), kind, id)
				if err != nil {
					d, err = s.Details(t.Context(), kind, id)
				}
				if err == nil && d.Off != nil && d.Off.Why != "" {
					why = append(why, d.Off.Why)
				}
				return err == nil && (d.Off == nil || d.Off.Why != "")
			})
		}
		return why
	}
	where := func(kind string) (path string, tags int, monitored bool) {
		var is struct {
			Path      string
			Tags      []int
			Monitored bool
		}
		a := map[string]*app{"movie": r.radarr, "series": r.sonarr}[kind]
		a.call(t, http.MethodGet, fmt.Sprintf("%s/%d", kind, titles[kind]), nil, &is)
		return filepath.Dir(is.Path), len(is.Tags), is.Monitored
	}

	// Without a stream that is seeded well enough, nothing changes.
	clear(on)
	offer(0x30, 0x31, "BluRay")
	seeders = 1
	if why := turnOff(); len(why) != 2 || !strings.HasPrefix(why[0], "Too few people share the best stream: 1,") || !strings.HasPrefix(why[1], "Too few people share the best stream: 1,") {
		t.Errorf("without a stream it says %q", why)
	}
	if path, tags, monitored := where("movie"); path != keptFilms || tags != 0 || !monitored || at.film(1) != hash(0x20) || onDisk(keptShows) != 2 {
		t.Errorf("without a stream the film is in %s with %d tags, from %s", path, tags, at.film(1))
	}

	seeders = 50
	if why := turnOff(); len(why) != 0 {
		t.Errorf("it says %q", why)
	}
	for kind, root := range map[string]string{"movie": streamFilms, "series": streamShows} {
		if path, tags, monitored := where(kind); path != root || tags != 1 || monitored {
			t.Errorf("the %s is in %s with %d tags, monitored %v", kind, path, tags, monitored)
		}
	}
	if from := at.film(1); from != hash(0x30) {
		t.Errorf("the film is from %s", from)
	}
	if from := at.seasons(); from != "31 -- -- -- -- --" {
		t.Errorf("the seasons are from %s", from)
	}
	if onDisk(keptFilms)+onDisk(keptShows) != 0 || onDisk(streamFilms) != 1 || onDisk(streamShows) != 2 {
		t.Errorf("%d and %d are still kept, with %d and %d streams", onDisk(keptFilms), onDisk(keptShows), onDisk(streamFilms), onDisk(streamShows))
	}
	// The apps still know what those are, and the folders on disk are gone.
	films, err := at.radarr.Files(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	episodes, err := at.sonarr.Files(t.Context(), 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(films, episodes...) {
		// The sample is 480p, and an app that takes it by itself finds that out.
		if !strings.HasPrefix(f.Quality.Quality.Name, "Bluray-") || !strings.HasPrefix(f.Group, "G") || strings.Contains(f.Path, "BluRay") {
			t.Errorf("%s is down as %s by %q", f.Path, f.Quality.Quality.Name, f.Group)
		}
	}
	// Radarr may have the name of the release, which a label then keeps, or not. This is for when it doesn't.
	films[0].Name = ""
	label := films[0].Label("/x/Test Movie (2020) (1080p BluRay x265 Ghost) [ALPHA].mkv")
	label.Group, label.Edition = "ALPHA", "Extended"
	if err := at.radarr.Relabel(t.Context(), map[int]arr.Label{films[0].ID: label}); err != nil {
		t.Error(err)
	}
	if films, err = at.radarr.Files(t.Context(), 1); err != nil || label.Lost(films[0]) || films[0].Name != "Test.Movie.(2020).(1080p.BluRay.x265.Ghost).[ALPHA]" {
		t.Errorf("the film is now %+v: %v", films, err)
	}
	for _, folder := range []string{filepath.Join(keptFilms, "Test Movie"), filepath.Join(keptShows, "Long Show")} {
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", folder, err)
		}
	}
	for _, c := range []*arr.Client{&at.radarr.Client, &at.sonarr.Client} {
		if on, err := c.SweepsFolders(t.Context()); on || err != nil {
			t.Errorf("it goes on deleting folders: %t, %v", on, err)
		}
	}
	if got := r.fakes.has(); !slices.Equal(got, []string{hash(0x30), hash(0x31)}) {
		t.Errorf("the client has %v", got)
	}
	r.fakes.wasTold(t, true, hash(0x30), hash(0x31))
	if len(r.fakes.watchlist) != 2 {
		t.Errorf("the watchlist has %v", r.fakes.watchlist)
	}
	// What wasn't there before isn't fetched now, and both stay.
	r.fakes.takeGrabs()
	for range 2 {
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.fakes.takeGrabs(); len(got) != 0 || at.film(1) != hash(0x30) || at.seasons() != "31 -- -- -- -- --" {
		t.Errorf("grabbed %v afterwards, with the film from %s and the seasons from %s", got, at.film(1), at.seasons())
	}
	// Once the apps have forgotten what the files are, they're told again, from their own history.
	r.radarr.exec(t, `UPDATE "MovieFiles" SET "SceneName" = NULL, "ReleaseGroup" = NULL, "OriginalFilePath" = NULL`)
	r.sonarr.exec(t, `UPDATE "EpisodeFiles" SET "SceneName" = NULL, "ReleaseGroup" = NULL, "OriginalFilePath" = NULL`)
	cfg.BetterCopies = true
	if err := r.start(t, cfg, dir).Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if films, err = at.radarr.Files(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if episodes, err = at.sonarr.Files(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	for _, f := range append(films, episodes...) {
		if !strings.Contains(f.Name, ".1080p.BluRay.x265-G") || !strings.HasPrefix(f.Group, "G") || !strings.HasPrefix(f.Quality.Quality.Name, "Bluray-") {
			t.Errorf("%s is known as %q by %q, %s", f.Path, f.Name, f.Group, f.Quality.Quality.Name)
		}
	}
}
