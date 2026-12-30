package integration

import (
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

// What a title waits for can be picked by hand when the apps turn down all that there is.
func TestPicksWhatIsMissingInRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	media, downloads := t.TempDir(), t.TempDir()
	r := rig{fakes: startFakes(t), torrents: true, eager: true}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedRadarr(t, r.radarr, filepath.Join(media, "movies"))
	r.radarr.exec(t, `UPDATE "MovieMetadata" SET "Runtime" = 3`)
	seedLongShow(t, r.sonarr, filepath.Join(media, "tv"))
	for _, a := range []*app{r.radarr, r.sonarr} {
		var profile map[string]any
		a.call(t, "GET", "qualityprofile/1", nil, &profile)
		items, _ := profile["items"].([]any)
		for _, item := range items {
			one, _ := item.(map[string]any)
			q, _ := one["quality"].(map[string]any)
			one["allowed"] = strings.Contains(fmt.Sprint(one["name"], q["name"]), "1080p")
			if one["allowed"] == true && q != nil {
				profile["cutoff"] = q["id"]
			}
		}
		a.call(t, "PUT", "qualityprofile/1", profile, nil)
	}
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
	offer := func(id int, name string, files ...string) {
		on[hash(id)] = name
		r.fakes.offer(t, hash(id), name, downloads, video, 1, files...)
	}
	// None of these are 1080p, which is all that the profiles take.
	offer(0x71, "Test Movie 2020 x264-G71", "Test Movie 2020 x264-G71.mkv")
	offer(0x72, "Long Show S01 x264-G72", "Long.Show.S01E01.x264-G72.mkv", "Long.Show.S01E02.x264-G72.mkv")
	offer(0x73, "Long Show S02E01 x264-G73", "Long.Show.S02E01.x264-G73.mkv")
	offer(0x74, "Long Show S02E02 x264-G74", "Long.Show.S02E02.x264-G74.mkv")
	s, _ := r.supervisor(t, false, config.Stream, "m603", "m604", fmt.Sprintf("s%d", longShow))
	if err := s.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := r.fakes.has(); len(got) > 0 {
		t.Fatalf("the rules took %v", got)
	}
	at := shelf{t, arr.NewRadarr(r.radarr.url, apiKey), arr.NewSonarr(r.sonarr.url, apiKey)}
	toPick := func(kind string, id int, scope supervisor.Scope) supervisor.Offered {
		t.Helper()
		for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			o, err := s.OfferPick(t.Context(), kind, id, scope, 0)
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
	pick := func(kind string, id int, scope supervisor.Scope, which func(supervisor.Choice) bool) {
		t.Helper()
		o := toPick(kind, id, scope)
		i := slices.IndexFunc(o.TurnedDown, which)
		if i < 0 || len(o.Choices) > 0 {
			t.Fatalf("offers %+v and turns down %+v", o.Choices, o.TurnedDown)
		}
		if err := s.Pick(t.Context(), kind, id, supervisor.Picked{Scope: o.Scope, Choice: o.TurnedDown[i].ID}); err != nil {
			t.Fatal(err)
		}
	}
	from := func(id int) func(supervisor.Choice) bool {
		return func(c supervisor.Choice) bool { return c.Single() && c.Parts[0].Hash == hash(id) }
	}

	pick("movie", 1, "", from(0x71))
	pick("series", 3, supervisor.ScopeSeason(1), from(0x72))
	waitFor(t, r.radarr, "the film", func() bool { s.Swaps(t.Context()); return at.film(1) == hash(0x71) })
	waitFor(t, r.sonarr, "the season", func() bool { s.Swaps(t.Context()); return strings.HasPrefix(at.seasons(), "72 --") })
	waitFor(t, r.sonarr, "the end of it", func() bool {
		s.Swaps(t.Context())
		d, err := s.Details(t.Context(), "series", 3)
		return err == nil && d.Swap == nil
	})
	pick("series", 3, supervisor.ScopeSeason(2), func(c supervisor.Choice) bool { return c.Episodes() && len(c.Parts) == 2 })
	waitFor(t, r.sonarr, "both episodes", func() bool { s.Swaps(t.Context()); return strings.HasPrefix(at.seasons(), "72 73/74 --") })
}
