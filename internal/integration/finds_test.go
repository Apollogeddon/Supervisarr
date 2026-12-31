package integration

import (
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// Sonarr's own search doesn't ask an indexer that is only for searches by hand.
func TestFindsAPackThatOnlyASearchByHandShows(t *testing.T) { eachClient(t, findsAPack) }

func findsAPack(t *testing.T, streams string) {
	t.Helper()
	media := t.TempDir()
	r := rig{fakes: startFakes(t)}
	r.fakes.streams, r.torrents = streams, streams != ""
	good, fewer := hash(41), hash(42)
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	r.fakes.results = func(q url.Values) string {
		if !strings.Contains(q.Get("q"), "Finished") {
			return ""
		}
		return strings.ReplaceAll(result("Finished Show S02 1080p WEB-DL x265-ALPHA", 60, good, 5040)+
			result("Finished Show S02 1080p WEB-DL x265-BETA", 20, fewer, 5040)+
			result("Finished Show S02E01 1080p WEB-DL x265-ALPHA", 90, hash(43), 5040), "1500000000", "300000000")
	}
	seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv"))
	r.sonarr.exec(t, `UPDATE "Series" SET "Tags" = '[]', "Monitored" = 0`)
	r.sonarr.exec(t, `UPDATE "Indexers" SET "EnableRss" = 0, "EnableAutomaticSearch" = 0`)
	cfg := r.config(false, config.Stream)
	cfg.Watchlist.Follow, cfg.Releases.SearchGap = config.FollowOn, 0
	s := r.start(t, cfg, t.TempDir())
	r.fakes.setWatchlist(fmt.Sprintf("s%d", finishedShow))
	if err := s.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := r.fakes.takeGrabs(); !slices.Equal(got, []string{good}) {
		t.Errorf("grabbed %v, want only %s", got, good)
	}
	if err := s.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := r.fakes.takeGrabs(); len(got) > 0 {
		t.Errorf("grabbed %v as well in the next pass", got)
	}
}
