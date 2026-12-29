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
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// The titles here have no tag, so the apps look after them and go on wanting better. The copies that are picked
// are worse than what was there, which the apps would undo if they weren't told to leave them alone.
func TestSwapsWhatIsKeptInRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	media, downloads := t.TempDir(), t.TempDir()
	r := rig{fakes: startFakes(t), eager: true}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedRadarr(t, r.radarr, filepath.Join(media, "movies"))
	r.radarr.exec(t, `UPDATE "MovieMetadata" SET "Runtime" = 3`)
	r.radarr.exec(t, `UPDATE "Movies" SET "Tags" = '[]'`)
	seedLongShow(t, r.sonarr, filepath.Join(media, "tv"))
	r.sonarr.exec(t, `UPDATE "Series" SET "Tags" = '[]'`)
	video, err := os.ReadFile("testdata/episode.mkv")
	if err != nil {
		t.Fatal(err)
	}
	on := map[string]string{}
	r.fakes.results = func(q url.Values) (out string) {
		category := 5040
		if strings.Contains(q.Get("cat"), "2040") {
			category = 2040
		}
		for id, name := range on {
			if strings.HasPrefix(name, "Test Movie") == (category == 2040) {
				out += strings.ReplaceAll(result(name, 50, id, category), "1500000000", strconv.Itoa(100_000_000))
			}
		}
		return out
	}
	film := func(id int, quality string) {
		name := fmt.Sprintf("Test Movie 2020 1080p %s x265-G%02d", quality, id)
		on[hash(id)] = name
		r.fakes.offer(t, hash(id), name, downloads, video, 1, name+".mkv")
	}
	season := func(id int, quality string) {
		name := fmt.Sprintf("Long Show S01 1080p %s x265-G%02d", quality, id)
		on[hash(id)] = name
		r.fakes.offer(t, hash(id), name, downloads, video, 1, fmt.Sprintf("Long.Show.S01E01.1080p.%s.x265-G%02d.mkv", quality, id), fmt.Sprintf("Long.Show.S01E02.1080p.%s.x265-G%02d.mkv", quality, id))
	}
	cfg := r.config(false, config.Stream)
	cfg.Torrent = config.Torrent{URL: r.fakes.url}
	r.fakes.setWatchlist()
	s := r.start(t, cfg, t.TempDir())
	at := shelf{t, arr.NewRadarr(r.radarr.url, apiKey), arr.NewSonarr(r.sonarr.url, apiKey)}
	swapTo := func(a *app, kind string, id int, scope supervisor.Scope, release int) {
		t.Helper()
		o := offered(t, s, kind, id, scope, 0)
		all := slices.Concat(o.Choices, o.TurnedDown)
		i := slices.IndexFunc(all, func(c supervisor.Choice) bool { return c.Parts[0].Hash == hash(release) })
		if i < 0 {
			t.Fatalf("%x isn't one of %+v", release, all)
		}
		if _, goes := o.Old(all[i]); !goes {
			t.Errorf("it doesn't say that the old %s goes", kind)
		}
		if err := s.Swap(t.Context(), kind, id, supervisor.Picked{Scope: scope, Choice: all[i].ID}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, a, "the end of the swap", func() bool {
			s.Swaps(t.Context())
			d, err := s.Kept(t.Context(), kind, id)
			return err == nil && (d.Swap == nil || d.Swap.Over)
		})
	}

	film(0x20, "BluRay")
	season(0x21, "BluRay")
	for kind, id := range map[string]int{"movie": 1, "series": 3} {
		if err := s.GetAgain(t.Context(), kind, id); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, r.radarr, "the film", func() bool { return at.film(1) == hash(0x20) })
	waitFor(t, r.sonarr, "the season", func() bool { return strings.HasPrefix(at.seasons(), "21") })

	film(0x30, "WEB-DL")
	season(0x31, "WEB-DL")
	swapTo(r.radarr, "movie", 1, "", 0x30)
	swapTo(r.sonarr, "series", 3, supervisor.ScopeSeason(1), 0x31)
	settled := func(when string) {
		t.Helper()
		if from := at.film(1); from != hash(0x30) {
			t.Errorf("%s: the film is from %s", when, from)
		}
		if from := at.seasons(); !strings.HasPrefix(from, "31") {
			t.Errorf("%s: the seasons are from %s", when, from)
		}
		if got := r.fakes.has(); !slices.Equal(got, []string{hash(0x30), hash(0x31)}) {
			t.Errorf("%s: the client has %v", when, got)
		}
	}
	settled("once swapped")
	// The better ones are still there to find.
	r.radarr.call(t, http.MethodPost, "command", map[string]any{"name": "MissingMoviesSearch"}, nil)
	r.radarr.call(t, http.MethodPost, "command", map[string]any{"name": "RssSync"}, nil)
	r.sonarr.call(t, http.MethodPost, "command", map[string]any{"name": "SeriesSearch", "seriesId": 3}, nil)
	r.sonarr.call(t, http.MethodPost, "command", map[string]any{"name": "RssSync"}, nil)
	time.Sleep(8 * time.Second)
	settled("after the apps looked again")
	if n := r.monitoredEpisodes(t, 3); n != 10 {
		t.Errorf("%d episodes are monitored, want those of the other seasons", n)
	}

	// Both are listed as having a better copy, which is what the user swapped them from, and nothing gets it.
	for _, a := range []*app{r.radarr, r.sonarr} {
		var profile map[string]any
		a.call(t, http.MethodGet, "qualityprofile/1", nil, &profile)
		profile["cutoff"] = 7 // Bluray-1080p
		// As the quality rules leave it: what is wanted comes last, which isn't where the apps' own order has it.
		var others, wanted []any
		for _, item := range profile["items"].([]any) {
			quality, _ := item.(map[string]any)["quality"].(map[string]any)
			if name := fmt.Sprint(item.(map[string]any)["name"], quality["name"]); strings.Contains(name, "WEB 1080p") || strings.Contains(name, "Bluray-1080p") && !strings.Contains(name, "Remux") {
				wanted = append(wanted, item)
			} else {
				others = append(others, item)
			}
		}
		if len(wanted) != 2 {
			t.Fatalf("%d of the qualities are wanted", len(wanted))
		}
		profile["items"] = append(others, wanted...)
		a.call(t, http.MethodPut, "qualityprofile/1", profile, nil)
	}
	cfg.BetterCopies = true
	dir := t.TempDir()
	var found supervisor.BetterCopies
	for range 2 { // each start searches at once, and then not for minutes
		s = r.start(t, cfg, dir)
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if found, err = s.BetterCopies(t.Context()); err != nil {
		t.Fatal(err)
	}
	if found.Looked != 2 || found.Of != 2 || len(found.Copies) != 2 {
		t.Fatalf("the better copies are %+v", found)
	}
	for _, c := range found.Copies {
		if c.Stream || c.Quality != "Bluray-1080p" || c.HadQuality != "WEBDL-1080p" || c.Guess || c.OldSize == 0 {
			t.Errorf("a better copy is %+v", c)
		}
	}
	settled("after looking for better copies")
	// The same goes for streams, and an indexer that is off is noted.
	r.radarr.exec(t, `UPDATE "Movies" SET "Tags" = (SELECT '[' || "Id" || ']' FROM "Tags" WHERE "Label" = '`+tag+`')`)
	s = r.start(t, cfg, t.TempDir())
	if err := s.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if found, err = s.BetterCopies(t.Context()); err != nil {
		t.Fatal(err)
	}
	if found.Of != 2 || found.Partly != 0 {
		t.Errorf("with a stream, the better copies are %+v", found)
	}
}
