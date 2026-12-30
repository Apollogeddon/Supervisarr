package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
)

// Sonarr lets go of a pack before a pass sees that it's done when the torrent has another name than the show, and
// when all of it was imported before. The next episode comes from it all the same, without another grab.
func TestRecallsPacksInRealSonarr(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	needsSeriesPacks(t)
	video, err := os.ReadFile("testdata/episode.mkv")
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		torrent string
		before  bool // whether all of it was imported before
	}{
		"a torrent with another year": {torrent: "Finished Show (2008) Season 1-3 S01-S03 (1080p BluRay x265 GRP)"},
		"one that was there before":   {torrent: wholeShowName, before: true},
	} {
		t.Run(name, func(t *testing.T) {
			media, downloads := t.TempDir(), t.TempDir()
			r := rig{fakes: startFakes(t), ahead: 1, torrents: true}
			r.radarr, r.sonarr = startApps(t)
			r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
			r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
			seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv"))
			r.sonarr.call(t, "DELETE", "episodefile/11", nil, nil)
			var names []string
			for i := range 9 {
				names = append(names, fmt.Sprintf("%s/Season %d/S0%dE0%d.mkv", tt.torrent, i/3+1, i/3+1, i%3+1))
				if !tt.before {
					continue
				}
				const grabbed, imported = 1, 3
				for event, at := range map[int]string{grabbed: "2026-01-02 00:00:00Z", imported: "2026-01-02 01:00:00Z"} {
					r.sonarr.insert(t, "History", row{
						"EpisodeId": 11 + i, "SeriesId": 2, "SourceTitle": tt.torrent, "Date": at, "Quality": quality, "Data": "{}", "EventType": event,
						"Languages": "[1]", "DownloadId": strings.ToUpper(wholeShow),
					})
				}
			}
			r.fakes.setFiles(t, downloads, video, names...)
			r.fakes.finishTorrent(tt.torrent, wholeShow, "tv-sonarr", downloads)
			s, _ := r.supervisor(t, false, config.Stream, fmt.Sprintf("s%d", finishedShow))
			sonarr := arr.NewSonarr(r.sonarr.url, apiKey)
			has := func(id int) bool {
				episodes, err := sonarr.Episodes(t.Context(), 2)
				if err != nil {
					t.Error(err)
				}
				return slices.ContainsFunc(episodes, func(e arr.Episode) bool { return e.ID == id && e.HasFile })
			}
			if err := s.StartFrom(t.Context(), "series", 2, 14); err != nil {
				t.Fatal(err)
			}
			if err := s.Pass(t.Context()); err != nil {
				t.Fatal(err)
			}
			r.wantGrabs(t, wholeShow)
			// No pass until Sonarr is done with it.
			waitFor(t, r.sonarr, "the first episode, and an empty queue", func() bool {
				q, err := sonarr.QueuedEpisodes(t.Context())
				return err == nil && len(q) == 0 && has(14)
			})
			if err := s.StartFrom(t.Context(), "series", 2, 15); err != nil {
				t.Fatal(err)
			}
			waitFor(t, r.sonarr, "the next episode", func() bool {
				if err := s.Pass(t.Context()); err != nil {
					t.Fatal(err)
				}
				return has(15)
			})
			r.wantGrabs(t)
		})
	}
}
