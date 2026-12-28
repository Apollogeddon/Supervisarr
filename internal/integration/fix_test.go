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

// Packs of a later season whose files are numbered as the first, which Sonarr finishes and then won't
// import. The show is one that supervisarr doesn't manage.
func TestFixesDownloadsInRealSonarr(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	media, downloads := t.TempDir(), t.TempDir()
	r := rig{fakes: startFakes(t), torrents: true, eager: true}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv"))
	r.sonarr.exec(t, `UPDATE "Series" SET "Tags" = '[]'`)
	video, err := os.ReadFile("testdata/episode.mkv")
	if err != nil {
		t.Fatal(err)
	}

	pack := func(id, season int) string {
		name := fmt.Sprintf("Finished Show S%02d 1080p WEB-DL x265-G%02d", season, id)
		var files []string
		for e := 1; e <= 3; e++ {
			files = append(files, fmt.Sprintf("Finished.Show.S01E%02d.1080p.WEB-DL.x265-G%02d.mkv", e, id))
		}
		r.fakes.offer(t, hash(id), name, downloads, video, 1, files...)
		return name
	}
	// arrives has a pack be done, as if Sonarr had grabbed it.
	arrives := func(id, season int) {
		name := pack(id, season)
		for e := range 3 {
			r.sonarr.insert(t, "History", row{
				"EpisodeId": 8 + 3*season + e, "SeriesId": 2, "SourceTitle": name, "Date": time.Now().UTC().Add(-time.Hour).Format("2006-01-02 15:04:05Z"), "Quality": quality, "Data": "{}", "EventType": 1,
				"Languages": "[1]", "DownloadId": strings.ToUpper(hash(id)),
			})
		}
		r.fakes.mu.Lock()
		r.fakes.many[hash(id)].added, r.fakes.many[hash(id)].category = true, "tv-sonarr"
		r.fakes.known[hash(id)] = true
		r.fakes.mu.Unlock()
	}
	ctx := t.Context()
	s, _ := r.supervisor(t, false, config.Stream)
	sonarr := arr.NewSonarr(r.sonarr.url, apiKey)
	// refused waits for Sonarr to refuse a pack, and returns what the Fix page shows.
	refused := func(id int) (x supervisor.Fix) {
		t.Helper()
		waitFor(t, r.sonarr, "a refused pack", func() bool {
			var err error
			x, err = s.Fix(ctx, "series", hash(id), 0)
			return err == nil && x.Refused
		})
		return x
	}
	gone := func(id int) {
		t.Helper()
		waitFor(t, r.sonarr, "the pack having gone", func() bool {
			all, err := sonarr.Queued(ctx)
			return err == nil && !slices.ContainsFunc(all, func(q arr.Queued) bool { return strings.EqualFold(q.Hash, hash(id)) })
		})
	}
	blocked := func() int { return r.sonarr.count(t, `SELECT COUNT(*) FROM "Blocklist"`) }

	arrives(1, 2)
	x := refused(1)
	if x.ID != 2 || x.Title != "Finished Show" || !strings.Contains(strings.Join(x.Reasons, " "), "unexpected") {
		t.Fatalf("what is wrong: %+v", x)
	}
	picks := map[string][]int{}
	for i, f := range x.Files {
		if !slices.Equal(f.For, []int{14 + i}) {
			t.Errorf("%s is suggested for %v", f.Name, f.For)
		}
		picks[f.ID] = f.For
	}
	if err := s.MatchFiles(ctx, "series", hash(1), 0, picks); err != nil {
		t.Fatal(err)
	}
	waitFor(t, r.sonarr, "the matched files", func() bool {
		return r.sonarr.count(t, `SELECT COUNT(*) FROM "Episodes" WHERE "Id" IN (14, 15, 16) AND "EpisodeFileId" > 0`) == 3
	})
	gone(1)
	for i := 1; i <= 3; i++ {
		from := fmt.Sprintf("SELECT COUNT(*) FROM \"History\" WHERE \"EventType\" = 3 AND \"EpisodeId\" = %d AND \"Data\" LIKE '%%S01E%02d%%'", 13+i, i)
		if r.sonarr.count(t, from) != 1 {
			t.Errorf("episode %d isn't from its own file", i)
		}
	}
	if !slices.Equal(r.fakes.has(), []string{hash(1)}) || blocked() != 0 {
		t.Errorf("the client has %v, %d blocked", r.fakes.has(), blocked())
	}

	arrives(2, 3)
	refused(2)
	other := pack(3, 3)
	r.fakes.results = func(url.Values) string {
		return strings.ReplaceAll(result(other, 50, hash(3), 5040), "1500000000", strconv.Itoa(300_000_000))
	}
	var o supervisor.Offered
	waitFor(t, r.sonarr, "another copy", func() bool {
		if o, err = s.OfferFix(ctx, "series", hash(2)); err != nil {
			t.Fatal(err)
		}
		return !o.Searching
	})
	choices := slices.Concat(o.Choices, o.TurnedDown)
	if len(choices) == 0 {
		t.Fatalf("offered %+v", o)
	}
	if err := s.FixWith(ctx, "series", hash(2), supervisor.Picked{Choice: choices[0].ID}); err != nil {
		t.Fatal(err)
	}
	gone(2)
	if !slices.Equal(r.fakes.has(), []string{hash(1), hash(3)}) || blocked() != 0 {
		t.Errorf("the client has %v, %d blocked", r.fakes.has(), blocked())
	}

	// The other one is no better.
	refused(3)
	if err := s.RemoveDownload(ctx, "series", hash(3), true); err != nil {
		t.Fatal(err)
	}
	gone(3)
	if !slices.Equal(r.fakes.has(), []string{hash(1)}) || blocked() == 0 {
		t.Errorf("the client has %v, %d blocked", r.fakes.has(), blocked())
	}
	if grabs := r.fakes.takeGrabs(); len(grabs) != 1 {
		t.Errorf("grabbed %v", grabs)
	}

	// Another copy of a season that is there already is matched as well, and takes its place.
	arrives(4, 2)
	clear(picks)
	for i, f := range refused(4).Files {
		if !slices.Equal(f.For, []int{14 + i}) {
			t.Errorf("%s of the second copy is suggested for %v", f.Name, f.For)
		}
		picks[f.ID] = f.For
	}
	if err := s.MatchFiles(ctx, "series", hash(4), 0, picks); err != nil {
		t.Fatal(err)
	}
	gone(4)
	if n := r.sonarr.count(t, `SELECT COUNT(*) FROM "Episodes" e JOIN "EpisodeFiles" f ON f."Id" = e."EpisodeFileId" WHERE e."Id" IN (14, 15, 16) AND f."OriginalFilePath" LIKE '%G04%'`); n != 3 {
		t.Errorf("%d episodes are from the second copy", n)
	}
}
