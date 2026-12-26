package integration

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const longShow = 90002

// seedLongShow adds a show with six seasons of two episodes. Episode 2 of season 3 has the ID 302.
func seedLongShow(t *testing.T, a *app, root string) {
	t.Helper()
	var seasons []string
	for n := 1; n <= 6; n++ {
		seasons = append(seasons, fmt.Sprintf(`{"seasonNumber":%d,"monitored":true}`, n))
	}
	a.insert(t, "Series", row{
		"Id": 3, "TvdbId": longShow, "TvRageId": 0, "Title": "Long Show", "TitleSlug": "long-show", "CleanTitle": "longshow", "SortTitle": "long show",
		"Status": 1, "Images": "[]", "Path": filepath.Join(root, "Long Show"), "Monitored": 1, "SeasonFolder": 1, "Runtime": 3, "SeriesType": 0,
		"UseSceneNumbering": 0, "Seasons": "[" + strings.Join(seasons, ",") + "]",
		"Actors": "[]", "Ratings": "{}", "Genres": "[]", "QualityProfileId": 1, "Tags": "[1]", "Added": added, "TvMazeId": 0, "OriginalLanguage": 1,
		"Year": 2010, "LastInfoSync": refreshed, "FirstAired": "2010-01-01 00:00:00Z",
	})
	for i := range 12 {
		season, number := i/2+1, i%2+1
		day := fmt.Sprintf("201%d-01-0%d", season, number)
		a.insert(t, "Episodes", row{
			"Id": season*100 + number, "SeriesId": 3, "SeasonNumber": season, "EpisodeNumber": number, "Title": fmt.Sprintf("E%d", number), "EpisodeFileId": 0, "Monitored": 1,
			"AirDateUtc": day + " 00:00:00Z", "AirDate": day, "Images": "[]", "UnverifiedSceneNumbering": 0, "Runtime": 3,
		})
	}
}

// offered waits for the searches of a swap.
func offered(t *testing.T, s *supervisor.Supervisor, kind string, id int, scope supervisor.Scope, episode int) supervisor.Offered {
	t.Helper()
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		o, err := s.OfferSwap(t.Context(), kind, id, scope, episode)
		if err != nil || o.Err != nil {
			t.Fatal(err, o.Err)
		}
		if !o.Searching {
			return o
		}
	}
	t.Fatal("still searching")
	return supervisor.Offered{}
}

// shelf is where the files of a title came from.
type shelf struct {
	*testing.T
	radarr *arr.Radarr
	sonarr *arr.Sonarr
}

// film returns the hash that the film's file came from, or "" without a file that is really there.
func (s shelf) film(id int) string {
	files, err := s.radarr.Files(s.Context(), id)
	if err != nil || len(files) != 1 {
		return ""
	}
	past, err := s.radarr.Past(s.Context(), id)
	if err != nil {
		s.Error(err)
	}
	return strings.ToLower(past.Origin(0).Hash)
}

// seasons returns the last two digits of the hashes that the episodes of each season came from.
func (s shelf) seasons() string {
	episodes, err := s.sonarr.Episodes(s.Context(), 3)
	if err != nil {
		s.Error(err)
	}
	past, err := s.sonarr.Past(s.Context(), 3)
	if err != nil {
		s.Error(err)
	}
	slices.SortFunc(episodes, func(a, b arr.Episode) int { return a.ID - b.ID })
	var out []string
	for _, e := range episodes {
		from := "--"
		if hash := past.Origin(e.ID).Hash; e.HasFile && len(hash) == 40 {
			from = strings.ToLower(hash[38:])
		}
		if e.Number == 1 {
			out = append(out, from)
		} else if last := out[len(out)-1]; last != from {
			out[len(out)-1] = last + "/" + from
		}
	}
	return strings.Join(out, " ")
}

// The new copies here are ones that Radarr and Sonarr think less of than the old, so they'd never import
// them by themselves.
func TestSwapsInRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	media, downloads := t.TempDir(), t.TempDir()
	r := rig{fakes: startFakes(t), torrents: true, eager: true}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedRadarr(t, r.radarr, filepath.Join(media, "movies"))
	r.radarr.exec(t, `UPDATE "MovieMetadata" SET "Runtime" = 3`) // or the video is a sample
	seedLongShow(t, r.sonarr, filepath.Join(media, "tv"))
	video, err := os.ReadFile("testdata/episode.mkv")
	if err != nil {
		t.Fatal(err)
	}

	big := map[string]int{}   // how many seasons a release has
	on := map[string]string{} // what the indexer has, by hash
	r.fakes.results = func(q url.Values) (out string) {
		category := 5040
		if strings.Contains(q.Get("cat"), "2040") {
			category = 2040
		}
		for id, name := range on {
			if strings.HasPrefix(name, "Test Movie") == (category == 2040) {
				out += strings.ReplaceAll(result(name, 50, id, category), "1500000000", strconv.Itoa(100_000_000*max(big[id], 1)))
			}
		}
		return out
	}
	offer := func(id int, name string, done float64, files ...string) {
		on[hash(id)] = name
		r.fakes.offer(t, hash(id), name, downloads, video, done, files...)
	}
	pack := func(id, from, to int, quality string, done float64) {
		name := fmt.Sprintf("Long Show S%02d 1080p %s x265-G%02d", from, quality, id)
		if to > from {
			name = fmt.Sprintf("Long Show S%02d-S%02d 1080p %s x265-G%02d", from, to, quality, id)
		}
		var files []string
		for n := from; n <= to; n++ {
			for e := 1; e <= 2; e++ {
				files = append(files, fmt.Sprintf("Long.Show.S%02dE%02d.1080p.%s.x265-G%02d.mkv", n, e, quality, id))
			}
		}
		big[hash(id)] = to - from + 1 // Sonarr turns down what is too small
		offer(id, name, done, files...)
	}
	film := func(id int, quality string, done float64, more ...string) {
		name := fmt.Sprintf("Test Movie 2020 1080p %s x265-G%02d", quality, id)
		offer(id, name, done, append([]string{name + ".mkv"}, more...)...)
	}
	cfgAll := []string{"m603", "m604", fmt.Sprintf("s%d", longShow)}
	s, dir := r.supervisor(t, false, config.Stream, cfgAll...)
	restart := func() {
		s = r.start(t, r.config(false, config.Stream), dir)
	}
	// forget has the indexer find nothing, and supervisarr not remember what it did.
	forget := func() { clear(on); restart() }
	at := shelf{t, arr.NewRadarr(r.radarr.url, apiKey), arr.NewSonarr(r.sonarr.url, apiKey)}
	step := func(a *app, what string, done func() bool) {
		t.Helper()
		defer func() {
			if t.Failed() {
				var queue json.RawMessage
				a.call(t, "GET", "queue/details?includeEpisode=false", nil, &queue)
				t.Logf("swaps %s, queue %s", metrics(t, dir, "SELECT group_concat(swap) FROM replacing"), queue)
				t.Logf("seasons from %s, film from %s, client has %v", at.seasons(), at.film(1), r.fakes.has())
			}
		}()
		waitFor(t, a, what, func() bool { s.Swaps(t.Context()); return done() })
	}
	// pick swaps to the choice whose first release has that number.
	pick := func(kind string, id int, scope supervisor.Scope, episode, release int) supervisor.Offered {
		t.Helper()
		o := offered(t, s, kind, id, scope, episode)
		for _, c := range append(o.Choices, o.TurnedDown...) {
			if c.Parts[0].Hash == hash(release) {
				if err := s.Swap(t.Context(), kind, id, supervisor.Picked{Scope: scope, Episode: episode, Choice: c.ID}); err != nil {
					t.Fatal(err)
				}
				return o
			}
		}
		t.Fatalf("%x isn't one of %+v, or of those turned down: %+v", release, o.Choices, o.TurnedDown)
		return o
	}
	swapOf := func(kind string, id int) *supervisor.SwapState {
		t.Helper()
		d, err := s.Details(t.Context(), kind, id)
		if err != nil {
			t.Fatal(err)
		}
		return d.Swap
	}
	over := func(kind string, id int) func() bool {
		return func() bool { st := swapOf(kind, id); return st == nil || st.Over }
	}
	client := func(want ...int) {
		t.Helper()
		var hashes []string
		for _, id := range want {
			hashes = append(hashes, hash(id))
		}
		if got := r.fakes.has(); !slices.Equal(got, hashes) {
			t.Errorf("the client has %v, want %v", got, hashes)
		}
	}
	quiet := func(a *app) {
		t.Helper()
		waitFor(t, a, "an empty queue", func() bool {
			films, err := at.radarr.QueuedMovies(t.Context())
			shows, err2 := at.sonarr.QueuedEpisodes(t.Context())
			return err == nil && err2 == nil && len(films)+len(shows) == 0
		})
	}

	// What there is to begin with: Radarr and Sonarr import these by themselves.
	film(0x20, "BluRay", 1)
	for n := 1; n <= 6; n++ {
		pack(0x20+n, n, n, "BluRay", 1)
	}
	if err := s.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, r.radarr, "the film", func() bool { return at.film(1) == hash(0x20) })
	waitFor(t, r.sonarr, "every season", func() bool { return at.seasons() == "21 22 23 24 25 26" })
	quiet(r.sonarr)

	t.Run("weighs a file as the apps weigh a release", func(t *testing.T) {
		pack(0x71, 1, 1, "WEB-DL", 1)
		pack(0x72, 1, 1, "BluRay", 1)
		defer forget()
		for c, search := range map[*arr.Client]func() ([]arr.Release, error){
			&at.radarr.Client: func() ([]arr.Release, error) { return at.radarr.SearchMovie(t.Context(), 1) },
			&at.sonarr.Client: func() ([]arr.Release, error) { return at.sonarr.SearchSeason(t.Context(), 3, 1) },
		} {
			weights, err := c.Weights(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			releases, err := search()
			if err != nil || len(releases) == 0 {
				t.Fatalf("found %v, %v", releases, err)
			}
			for _, r := range releases {
				if got := weights.Of(r.Quality); got != r.Weight {
					t.Errorf("%s is %d, want %d", r.Title, got, r.Weight)
				}
			}
		}
	})
	t.Run("a film to a copy that is rated lower", func(t *testing.T) {
		forget()
		film(0x30, "WEB-DL", 0.3)
		pick("movie", 1, "", 0, 0x30)
		step(r.radarr, "the download", func() bool { st := swapOf("movie", 1); return st != nil && st.Rows[0].Known })
		for range 3 {
			time.Sleep(time.Second)
			s.Swaps(t.Context())
		}
		if from := at.film(1); from != hash(0x20) {
			t.Fatalf("the film is from %s before the new one has arrived", from)
		}
		restart()
		r.fakes.finish(hash(0x30))
		step(r.radarr, "the new copy", over("movie", 1))
		if from := at.film(1); from != hash(0x30) {
			t.Errorf("the film is from %s", from)
		}
		client(0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x30)
		quiet(r.radarr)
	})
	t.Run("a film to a copy that fails", func(t *testing.T) {
		forget()
		film(0x31, "WEB-DL", 1, "setup.exe")
		pick("movie", 1, "", 0, 0x31)
		step(r.radarr, "the end of it", over("movie", 1))
		if from, st := at.film(1), swapOf("movie", 1); from != hash(0x30) || st == nil || st.Rows[0].State != "kept" {
			t.Errorf("the film is from %s, state %+v", from, st)
		}
		client(0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x30)
	})
	t.Run("one episode from a pack", func(t *testing.T) {
		forget()
		pack(0x32, 2, 2, "WEB-DL", 1)
		pick("series", 3, supervisor.ScopeEpisode(201), 0, 0x32)
		step(r.sonarr, "the episode", over("series", 3))
		if got := at.seasons(); got != "21 32/22 23 24 25 26" {
			t.Errorf("the seasons are from %s", got)
		}
		client(0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x30, 0x32)
		quiet(r.sonarr)
	})
	t.Run("six packs to one, with a restart", func(t *testing.T) {
		forget()
		pack(0x40, 1, 6, "WEB-DL", 0.5)
		pick("series", 3, supervisor.ScopeShow, 0, 0x40)
		step(r.sonarr, "the download", func() bool { st := swapOf("series", 3); return st != nil && st.Rows[0].Known })
		restart()
		r.fakes.finish(hash(0x40))
		step(r.sonarr, "some of it", func() bool { return strings.Contains(at.seasons(), "40") })
		restart()
		step(r.sonarr, "all of it", over("series", 3))
		if got := at.seasons(); got != "40 40 40 40 40 40" {
			t.Errorf("the seasons are from %s", got)
		}
		client(0x30, 0x40)
		quiet(r.sonarr)
	})
	t.Run("one pack to six, of which one fails", func(t *testing.T) {
		forget()
		for n := 1; n <= 6; n++ {
			pack(0x50+n, n, n, "HDTV", 1)
		}
		r.fakes.offer(t, hash(0x54), on[hash(0x54)], downloads, video, 1, "setup.exe")
		o := pick("series", 3, "", 0, 0x51)
		if len(o.Choices) != 1 || !o.Choices[0].Each() || len(o.About) != 12 {
			t.Errorf("offered %+v", o)
		}
		if torrents, goes := o.Old(o.Choices[0]); torrents != 1 || !goes {
			t.Errorf("replaces %d torrents, which go: %v", torrents, goes)
		}
		step(r.sonarr, "all of them", over("series", 3))
		if got := at.seasons(); got != "51 52 53 40 55 56" {
			t.Errorf("the seasons are from %s", got)
		}
		st := swapOf("series", 3)
		if st == nil || st.Rows[6].State != "kept" || st.Rows[8].State != "moved" {
			t.Errorf("state %+v", st)
		}
		client(0x30, 0x40, 0x51, 0x52, 0x53, 0x55, 0x56)
		quiet(r.sonarr)
	})
	t.Run("stops a swap", func(t *testing.T) {
		forget()
		pack(0x61, 1, 1, "BluRay", 1)
		pack(0x62, 2, 6, "BluRay", 0.5)
		pick("series", 3, supervisor.ScopeShow, 0, 0x62)
		step(r.sonarr, "season 1", func() bool { return strings.HasPrefix(at.seasons(), "61 ") })
		if err := s.StopSwap(t.Context(), "series", 3); err != nil {
			t.Fatal(err)
		}
		step(r.sonarr, "the end of it", func() bool { return swapOf("series", 3) == nil })
		if got := at.seasons(); got != "61 52 53 40 55 56" {
			t.Errorf("the seasons are from %s", got)
		}
		client(0x30, 0x40, 0x52, 0x53, 0x55, 0x56, 0x61)
		quiet(r.sonarr)
		// Nor does a pass bring any of it back.
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
		client(0x30, 0x40, 0x52, 0x53, 0x55, 0x56, 0x61)
	})
}
