// Package integration runs supervisarr against real Radarr and Sonarr servers, as the fakes in the
// other tests only prove that it agrees with itself. It needs Linux on x86-64 and downloads both
// apps, so it only runs when SUPERVISARR_INTEGRATION is set: `task test:integration`.
package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const (
	keptMovie    = 603
	deletedMovie = 604
	show         = 81189
	finishedShow = 90001

	wholeShowName = "Finished Show S01-S03 1080p BluRay x265-GRP"
)

type rig struct {
	radarr, sonarr *app
	fakes          *fakes
	libraries      config.Libraries
	ahead          int      // episodes of a show in stream mode, or 0 for all of them
	torrents       bool     // whether supervisarr chooses the files in the torrent client
	eager          bool     // no gap between searches
	only           []string // the titles to act on, or none for all of them
}

// pass runs one pass with a new database, and returns the folder it's in.
func (r rig) pass(t *testing.T, dryRun bool, mode config.Mode, watchlist ...string) string {
	t.Helper()
	s, dir := r.supervisor(t, dryRun, mode, watchlist...)
	if err := s.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	return dir
}

// supervisor returns one with a new database, and the folder that's in.
func (r rig) supervisor(t *testing.T, dryRun bool, mode config.Mode, watchlist ...string) (*supervisor.Supervisor, string) {
	t.Helper()
	dir := t.TempDir()
	r.fakes.setWatchlist(watchlist...)
	return r.start(t, r.config(dryRun, mode), dir), dir
}

func (r rig) config(dryRun bool, mode config.Mode) config.Config {
	cfg := config.Default()
	cfg.DryRun = dryRun
	cfg.Watchlist = config.Watchlist{Mode: mode, Tag: tag, Only: r.only, Follow: config.FollowOff}
	cfg.Download.MinFreeSpaceGB, cfg.Stream.Ahead = 0, r.ahead
	cfg.Libraries, cfg.Plex.URL = r.libraries, r.fakes.url
	cfg.Radarr = config.Arr{URL: r.radarr.url, APIKey: apiKey}
	cfg.Sonarr = config.Arr{URL: r.sonarr.url, APIKey: apiKey}
	if r.torrents {
		cfg.Torrent = config.Torrent{URL: r.fakes.url, StreamFolder: r.fakes.streams}
	}
	if r.eager {
		cfg.Releases.SearchGap = 0
	}
	return cfg
}

// start returns a supervisor on a database, which can be there already.
func (r rig) start(t *testing.T, cfg config.Config, dir string) *supervisor.Supervisor {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	return supervisor.New(cfg, plex.New(r.fakes.url, "token"), st, log)
}

// metrics reads what a pass recorded, which shows that the fields it relies on are really there.
func metrics(t *testing.T, dir, query string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "supervisarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var all sql.NullString
	if err := db.QueryRowContext(t.Context(), query).Scan(&all); err != nil {
		t.Fatal(err)
	}
	return strings.Split(all.String, "\n")
}

func (r rig) wantGrabs(t *testing.T, want ...string) {
	t.Helper()
	got := r.fakes.takeGrabs()
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("grabbed %v, want %v", got, want)
	}
}

func (r rig) wantMonitored(t *testing.T, want bool) {
	t.Helper()
	for _, x := range append(r.radarr.titles(t, "movie"), r.sonarr.titles(t, "series")...) {
		if x.Monitored != want {
			t.Errorf("%s is monitored: %v", x.Path, x.Monitored)
		}
	}
}

func (r rig) monitoredEpisodes(t *testing.T, series int) (n int) {
	t.Helper()
	var episodes []struct{ Monitored bool }
	r.sonarr.call(t, http.MethodGet, fmt.Sprintf("episode?seriesId=%d", series), nil, &episodes)
	for _, e := range episodes {
		if e.Monitored {
			n++
		}
	}
	return n
}

// The subtests build on each other, as starting the apps takes most of the time.
func TestRealApps(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	media := t.TempDir()
	r := rig{fakes: startFakes(t)}
	r.radarr, r.sonarr = startApps(t)
	r.radarr.configure(t, filepath.Join(media, "movies"), r.fakes.url, 2040)
	r.sonarr.configure(t, filepath.Join(media, "tv"), r.fakes.url, 5040)
	seedRadarr(t, r.radarr, filepath.Join(media, "movies"))
	seedSonarr(t, r.sonarr, filepath.Join(media, "tv"))
	file := filepath.Join(media, "movies", "Test Movie", "film.mkv")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	all := []string{"m603", "m604", "s81189"}

	t.Run("reads posters", func(t *testing.T) {
		clients := map[*app]*arr.Client{r.radarr: &arr.NewRadarr(r.radarr.url, apiKey).Client, r.sonarr: &arr.NewSonarr(r.sonarr.url, apiKey).Client}
		for a, c := range clients {
			if _, err := c.Poster(t.Context(), 1); err == nil {
				t.Errorf("%s: no error without a poster", a.name)
			}
			path := filepath.Join(a.data, "MediaCover", "1", "poster-250.jpg")
			if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte("poster"), 0o600)); err != nil {
				t.Fatal(err)
			}
			if b, err := c.Poster(t.Context(), 1); string(b) != "poster" || err != nil {
				t.Errorf("%s: %q %v", a.name, b, err)
			}
		}
	})
	t.Run("reads what the API answers with", func(t *testing.T) {
		s, _ := r.supervisor(t, true, config.Stream, all...)
		st, err := s.Status(t.Context())
		if err != nil || len(st.Problems) > 0 || len(st.Titles) != 3 {
			t.Fatalf("%d titles, problems %v, error %v", len(st.Titles), st.Problems, err)
		}
		for _, title := range st.Titles {
			if title.About.Title == "" || title.Kind == "movie" && title.About.TMDB == 0 || title.Kind == "series" && title.About.TVDB == 0 {
				t.Errorf("%s has %+v", title.Title, title.About)
			}
		}
		for _, c := range st.Connections {
			if c.Name != "Plex" && (c.Version == "" || c.Err != nil) {
				t.Errorf("%s: version %q, error %v", c.Name, c.Version, c.Err)
			}
		}
	})
	t.Run("a dry run changes nothing", func(t *testing.T) {
		r.pass(t, true, config.Stream, "m603")
		r.wantGrabs(t)
		if n := len(r.radarr.titles(t, "movie")) + len(r.sonarr.titles(t, "series")); n != 3 {
			t.Errorf("%d titles left, want 3", n)
		}
		r.wantMonitored(t, true)
	})
	t.Run("nor does it for titles that are not live", func(t *testing.T) {
		some := r
		some.only = []string{"no such title"}
		some.pass(t, false, config.Stream, "m603")
		r.wantGrabs(t)
		if n := len(r.radarr.titles(t, "movie")) + len(r.sonarr.titles(t, "series")); n != 3 {
			t.Errorf("%d titles left, want 3", n)
		}
		r.wantMonitored(t, true)
	})
	t.Run("turns hard links on and keeps the other settings", func(t *testing.T) {
		const path = "config/mediamanagement"
		clients := map[*app]*arr.Client{r.radarr: &arr.NewRadarr(r.radarr.url, apiKey).Client, r.sonarr: &arr.NewSonarr(r.sonarr.url, apiKey).Client}
		for a, c := range clients {
			want, got := map[string]any{}, map[string]any{}
			a.call(t, http.MethodGet, path, nil, &want)
			want["copyUsingHardlinks"] = false
			want["minimumFreeSpaceWhenImporting"] = 123 // not the default
			a.call(t, http.MethodPut, fmt.Sprintf("%s/%v", path, want["id"]), want, nil)
			if on, err := c.HardLinks(t.Context()); on || err != nil {
				t.Fatalf("%s: on %v, error %v", a.name, on, err)
			}
			if err := c.UseHardLinks(t.Context()); err != nil {
				t.Fatalf("%s: %v", a.name, err)
			}
			want["copyUsingHardlinks"] = true
			a.call(t, http.MethodGet, path, nil, &got)
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s: got %v, want %v", a.name, got, want)
			}
		}
	})
	t.Run("grabs what is seeded and leaves what was deleted", func(t *testing.T) {
		dir := r.pass(t, false, config.Stream, all...)
		// Not the Bluray releases with 2 or 3 seeders, episode 3 or the other movie.
		r.wantGrabs(t, episode1, episode2, movieWeb)
		// They were before, and the apps would fetch releases for them.
		r.wantMonitored(t, false)
		if n := r.monitoredEpisodes(t, 1); n != 3 {
			t.Errorf("%d episodes are still monitored, want them left as they were", n)
		}
		for _, g := range metrics(t, dir, `SELECT group_concat(concat_ws('|', kind, quality, seeders, enough_seeds, indexer), char(10)) FROM grabs`) {
			if f := strings.Split(g, "|"); len(f) != 5 || !strings.HasPrefix(f[1], "WEBDL-1080p") || f[3] != "1" || f[4] == "" {
				t.Errorf("recorded the grab as %q", g)
			}
		}
		wantRows := func(query string, want ...string) {
			if got := metrics(t, dir, query); !slices.Equal(got, want) {
				t.Errorf("recorded %q, want %q", got, want)
			}
		}
		wantRows(`SELECT group_concat(concat_ws('|', kind, season, found, approved, outcome), char(10)) FROM search_log`,
			"movie|0|2|2|grabbed", "series|1|4|4|grabbed")
		// All of them were out when they were added, so that's when they started waiting.
		wantRows(`SELECT group_concat(concat_ws('|', key, datetime(since, 'unixepoch')), char(10)) FROM (SELECT * FROM waits ORDER BY key)`,
			"movie/1|2026-01-01 00:00:00", "movie/2|2026-01-01 00:00:00", "series/1|2026-01-01 00:00:00")
	})
	t.Run("download mode agrees", func(t *testing.T) {
		r.pass(t, false, config.Download, all...)
		r.wantGrabs(t, episode1, episode2, movieWeb)
	})
	t.Run("swaps a download", func(t *testing.T) {
		r := r
		r.torrents = true // or nobody can tell whether something plays from the old one
		s, _ := r.supervisor(t, false, config.Stream, all...)
		r.fakes.setTorrent("Test Movie 2020 1080p WEB-DL x264-POP", movieWeb, "radarr")
		waitForQueue(t, r.radarr)
		o := offered(t, s, "movie", 1, "", 0)
		if len(o.Choices) != 1 || o.Choices[0].Parts[0].Hash != hash(5) {
			t.Fatalf("offered %+v, turned down %+v", o.Choices, o.TurnedDown)
		}
		if err := s.Swap(t.Context(), "movie", 1, supervisor.Picked{Choice: o.Choices[0].ID}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, r.radarr, "the end of the old download", func() bool {
			s.Swaps(t.Context())
			return slices.Equal(r.fakes.dropped, []string{movieWeb + " true"})
		})
		r.wantGrabs(t, hash(5)) // the other release of the movie
	})
	t.Run("removes a title and keeps its files", func(t *testing.T) {
		r.pass(t, false, config.Stream, "m604")
		if m := r.radarr.titles(t, "movie"); len(m) != 1 || m[0].TMDB != deletedMovie {
			t.Errorf("movies left: %v", m)
		}
		if s := r.sonarr.titles(t, "series"); len(s) != 0 {
			t.Errorf("shows left: %v", s)
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("the file is gone: %v", err)
		}
	})
	t.Run("takes only the next episodes from a series pack, and more later", func(t *testing.T) {
		needsSeriesPacks(t)
		r.ahead = 3
		kept := seedFinishedShow(t, r.sonarr, filepath.Join(media, "tv"))
		watchlist := []string{"m604", fmt.Sprintf("s%d", finishedShow)}
		s, _ := r.supervisor(t, false, config.Stream, watchlist...)
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
		r.wantGrabs(t, wholeShow)

		video, err := os.ReadFile("testdata/episode.mkv")
		if err != nil {
			t.Fatal(err)
		}
		downloads := t.TempDir()
		for i := range 9 {
			path := filepath.Join(downloads, wholeShowName, fmt.Sprintf("Season %d", i/3+1), fmt.Sprintf("Finished Show S0%dE0%d 1080p BluRay x265-GRP.mkv", i/3+1, i%3+1))
			if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, video, 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		r.fakes.finishTorrent(wholeShowName, wholeShow, "tv-sonarr", downloads)
		sonarr := arr.NewSonarr(r.sonarr.url, apiKey)
		r.wantMonitored(t, false) // and all of this works the same
		// Episode 13 was deleted.
		files := func() (ids []int) {
			episodes, err := sonarr.Episodes(t.Context(), 2)
			if err != nil {
				t.Error(err)
			}
			for _, e := range episodes {
				if e.HasFile {
					ids = append(ids, e.ID)
				}
			}
			return ids
		}
		first, more := []int{11, 12, 14}, []int{11, 12, 14, 15, 16, 17}
		waitFor(t, r.sonarr, "the import", func() bool {
			q, err := sonarr.QueuedEpisodes(t.Context())
			return err == nil && len(q) > 0 && q[12].Finished() && slices.Equal(files(), first)
		})
		if b, err := os.ReadFile(kept); string(b) != "x" {
			t.Errorf("the episode that was there has changed: %d bytes, %v", len(b), err)
		}

		dropped := len(r.fakes.dropped)
		waitFor(t, r.sonarr, "a tidy queue", func() bool {
			if err := s.Pass(t.Context()); err != nil {
				t.Fatal(err)
			}
			q, err := sonarr.QueuedEpisodes(t.Context())
			return err == nil && len(q) == 0
		})
		r.wantGrabs(t)
		for range 2 { // it must not come back while the torrent client still has it
			waitFor(t, r.sonarr, "an empty queue", func() bool {
				q, err := sonarr.QueuedEpisodes(t.Context())
				return err == nil && len(q) == 0
			})
			time.Sleep(3 * time.Second)
		}
		if len(r.fakes.dropped) != dropped {
			t.Error("the torrent was removed")
		}

		if err := s.StartFrom(t.Context(), "series", 2, 15); err != nil {
			t.Fatal(err)
		}
		waitFor(t, r.sonarr, "the next episodes", func() bool {
			if err := s.Pass(t.Context()); err != nil {
				t.Fatal(err)
			}
			return slices.Equal(files(), more)
		})
		r.wantGrabs(t) // they were there already
		st, err := s.Details(t.Context(), "series", 2)
		if err != nil || st.State != supervisor.Ready || st.Count(supervisor.Ready) != 6 || st.Count(supervisor.Deleted) != 1 || st.Count(supervisor.Later) != 2 {
			t.Errorf("the show is %s with %d ready and %d deleted, error %v", st.State, st.Count(supervisor.Ready), st.Count(supervisor.Deleted), err)
		}
	})
	kept := map[*app]string{r.sonarr: filepath.Join(media, "kept-tv"), r.radarr: filepath.Join(media, "kept-movies")}
	permanent := []config.Library{{Name: "Kept Shows", Type: config.Shows}, {Name: "Kept Movies", Type: config.Movies}}
	// Two tests keep titles, and the first is skipped on some versions of Sonarr.
	keptAdded := false
	addKept := func(t *testing.T) {
		t.Helper()
		if keptAdded {
			return
		}
		keptAdded = true
		for a, path := range kept {
			// Neither app looks for what is gone in a root folder that is empty, as its disk may be missing.
			if err := os.MkdirAll(filepath.Join(path, "Another"), 0o755); err != nil {
				t.Fatal(err)
			}
			a.addRoot(t, path)
		}
		r.fakes.addLibrary("Kept Shows", "show", kept[r.sonarr])
		r.fakes.addLibrary("Kept Movies", "movie", kept[r.radarr])
	}
	hasKept := false
	t.Run("keeps a show and a movie for good", func(t *testing.T) {
		needsSeriesPacks(t)
		addKept(t)
		r.libraries.Permanent = permanent
		defer func() { r.libraries.Permanent = nil }()
		// The movie has left the watchlist, and is kept all the same.
		s, _ := r.supervisor(t, false, config.Stream, fmt.Sprintf("s%d", finishedShow))
		if err := errors.Join(s.Keep(t.Context(), "series", 2), s.Keep(t.Context(), "movie", 2)); err != nil {
			t.Fatal(err)
		}
		hasKept = true
		second := hash(0x18)
		r.fakes.results = func(url.Values) string {
			packs := result("Finished Show S01 1080p WEB-DL x265-GRP", 9, hash(8), 5040) + result("Finished Show S02 1080p WEB-DL x265-GRP", 9, second, 5040)
			return strings.ReplaceAll(packs, "1500000000", "300000000")
		}
		defer func() { r.fakes.results = nil }()
		var got []string
		waitFor(t, r.sonarr, "its own search", func() bool {
			if err := s.Pass(t.Context()); err != nil {
				t.Fatal(err)
			}
			got = append(got, r.fakes.takeGrabs()...)
			return len(got) > 0
		})
		// Sonarr takes no pack with the episode that was deleted.
		if want := []string{second}; !slices.Equal(got, want) {
			t.Errorf("grabbed %v, want %v", got, want)
		}
		type title struct {
			Path      string
			Monitored bool
			Tags      []int
		}
		for what, a := range map[string]*app{"series/2": r.sonarr, "movie/2": r.radarr} {
			var is title
			a.call(t, http.MethodGet, what, nil, &is)
			if filepath.Dir(is.Path) != kept[a] || !is.Monitored || len(is.Tags) > 0 {
				t.Errorf("%s is %+v", what, is)
			}
		}
		// The streams stay where they were, and aren't copied.
		time.Sleep(3 * time.Second)
		if n := r.monitoredEpisodes(t, 2); n != 8 {
			t.Errorf("%d episodes are monitored, and not all but the deleted one", n)
		}
		r.wantGrabs(t)
		streams, _ := filepath.Glob(filepath.Join(media, "tv", "Finished Show", "*", "*.mkv"))
		copies, _ := filepath.Glob(filepath.Join(kept[r.sonarr], "*", "*", "*"))
		if len(streams) != 5 || len(copies) > 0 {
			t.Errorf("streams %v, copies %v", streams, copies)
		}
	})
	t.Run("adds titles", func(t *testing.T) {
		// The apps look a title up online before they add it.
		for path, a := range map[string]*app{"movie/lookup/tmdb?tmdbId=550": r.radarr, "series/lookup?term=" + url.QueryEscape("tvdb:121361"): r.sonarr} {
			if code := a.call(t, http.MethodGet, path, nil, nil); code != http.StatusOK {
				t.Skipf("the metadata service can't be reached (status %d)", code)
			}
		}
		// The gap between searches, which the tests before this one keep to, would take five minutes here.
		r.eager = true
		s, _ := r.supervisor(t, true, config.Stream)
		for term, want := range map[string]func(supervisor.Found) bool{
			"Fight Club":      func(f supervisor.Found) bool { return f.TMDB == 550 && f.TMDBImage("poster") != "" },
			"Game of Thrones": func(f supervisor.Found) bool { return f.TVDB == 121361 && f.TMDB != 0 },
		} {
			if found, err := s.Find(t.Context(), term); err != nil || !slices.ContainsFunc(found, want) {
				t.Errorf("searching for %s: %d titles, error %v", term, len(found), err)
			}
		}
		// Sorted by the genres that the real metadata has for them.
		drama := config.Match{Genre: config.Values{"drama"}}
		r.libraries.Temporary = []config.Library{
			{Name: "Drama Movies", Type: config.Movies, Match: drama},
			{Name: "Movies", Type: config.Movies},
			{Name: "Drama Shows", Type: config.Shows, Match: drama},
			{Name: "Shows", Type: config.Shows},
		}
		for _, l := range []struct {
			name, kind, folder string
			app                *app
		}{{"Movies", "movie", "movies", nil}, {"Drama Movies", "movie", "drama-movies", r.radarr}, {"Shows", "show", "tv", nil}, {"Drama Shows", "show", "drama-tv", r.sonarr}} {
			path := filepath.Join(media, l.folder)
			r.fakes.addLibrary(l.name, l.kind, path)
			if l.app != nil {
				l.app.addRoot(t, path)
			}
		}
		// In download mode, as stream mode would go on to search for every episode.
		r.pass(t, false, config.Download, "m604", "m550", "s121361")
		movies, shows := r.radarr.titles(t, "movie"), r.sonarr.titles(t, "series")
		added, stayed := 0, 0
		for _, x := range append(movies, shows...) {
			if strings.Contains(x.Path, "/kept-") {
				stayed++
				if !x.Monitored || len(x.Tags) > 0 {
					t.Errorf("a kept title is now %+v", x)
				}
				continue
			}
			if x.TMDB == 604 {
				continue // it was there before, and wasn't kept
			}
			added++
			if x.Monitored || len(x.Tags) != 1 {
				t.Errorf("added as %+v, want it tagged and unmonitored", x)
			}
			if !strings.Contains(x.Path, "/drama-") {
				t.Errorf("added to %s, want the drama library", x.Path)
			}
		}
		// The movie and the show that were kept are still there.
		if added != 2 || hasKept != (stayed == 2) {
			t.Fatalf("got movies %v and shows %v", movies, shows)
		}
		addKept(t)
		// One picked from a search and kept is added without ever being on the watchlist.
		r.libraries.Permanent = permanent
		s, _ = r.supervisor(t, false, config.Download, "m604", "m550", "s121361")
		if err := s.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(s.KeepNew(t.Context(), "movie", 551), s.Pass(t.Context())); err != nil {
			t.Fatal(err)
		}
		movies = r.radarr.titles(t, "movie")
		if i := slices.IndexFunc(movies, func(x titleInfo) bool { return x.TMDB == 551 }); i < 0 || !strings.Contains(movies[i].Path, "/kept-movies/") || len(movies[i].Tags) > 0 || !movies[i].Monitored {
			t.Errorf("kept from a search: %+v", movies)
		}
	})
}
