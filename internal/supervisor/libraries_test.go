package supervisor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// serveLibraries serves a Plex server's libraries, and counts how often they're read.
func serveLibraries(t *testing.T, libraries ...obj) (string, *atomic.Int32) {
	t.Helper()
	reads := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/prefs") {
			_, _ = w.Write([]byte(`{"MediaContainer": {}}`))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/all") {
			_, _ = w.Write([]byte(`{"MediaContainer": {}}`))
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/library/sections" || r.Header.Get("X-Plex-Token") != "token" {
			t.Errorf("unexpected request for %s", r.URL)
		}
		reads.Add(1)
		_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Directory": libraries}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, reads
}

func plexLibrary(title, kind string, paths ...string) obj {
	at := []obj{}
	for _, p := range paths {
		at = append(at, obj{"path": p})
	}
	return obj{"title": title, "type": kind, "Location": at}
}

func named(url string) func(*config.Config) {
	return func(c *config.Config) {
		c.Plex = config.Plex{URL: url, Token: "token"}
		c.Libraries = config.Libraries{
			Temporary: []config.Library{{Name: "Temp Films", Type: config.Movies}, {Name: "Temp Shows", Type: config.Shows}},
			Permanent: []config.Library{
				{Name: "Films", Type: config.Movies},
				{Name: "Anime", Type: config.Shows, Match: config.Match{Genre: config.Values{"anime"}}},
				{Name: "Shows", Type: config.Shows},
			},
		}
	}
}

func apps() (radarr, sonarr *fakeArr) {
	return &fakeArr{roots: []string{"/films", "/temp/films"}}, &fakeArr{roots: []string{"/shows", "/anime", "/temp/shows/"}}
}

func TestAddsToTheTemporaryLibraries(t *testing.T) {
	t.Parallel()
	url, reads := serveLibraries(t, plexLibrary("Films", "movie", "/films"), plexLibrary("Temp Films", "movie", "/elsewhere", "/temp/films/"),
		plexLibrary("Shows", "show", "/shows"), plexLibrary("Anime", "show", "/anime"), plexLibrary("Temp Shows", "show", "/temp/shows"))
	r, s := apps()
	h := newHarness(t, r, s, []string{"m1", "s2"}, named(url))
	h.pass(t)
	h.pass(t)
	if len(r.bodies) == 0 || len(s.bodies) == 0 {
		t.Fatal("nothing was added")
	}
	if got := r.bodies[0]["rootFolderPath"]; got != "/temp/films" {
		t.Errorf("movie added to %v", got)
	}
	if got := s.bodies[0]["rootFolderPath"]; got != "/temp/shows/" {
		t.Errorf("show added to %v", got)
	}
	if reads.Load() == 0 {
		t.Error("never read the libraries")
	}
}

func TestLibraryMistakesStopThePass(t *testing.T) {
	t.Parallel()
	good := []obj{plexLibrary("Films", "movie", "/films"), plexLibrary("Shows", "show", "/shows"), plexLibrary("Anime", "show", "/anime"), plexLibrary("Temp Shows", "show", "/temp/shows")}
	for name, tc := range map[string]struct {
		library obj
		want    string
	}{
		"missing":             {plexLibrary("Something Else", "movie", "/temp/films"), `no library called "Temp Films"`},
		"wrong type":          {plexLibrary("Temp Films", "show", "/temp/films"), "holds shows, not movies"},
		"not a root folder":   {plexLibrary("Temp Films", "movie", "/other"), "none of which is a root folder"},
		"several folders":     {plexLibrary("Temp Films", "movie", "/films", "/temp/films"), "more than one root folder"},
		"shared with another": {plexLibrary("Temp Films", "movie", "/films"), "share the folder /films"},
	} {
		t.Run(name, func(t *testing.T) {
			url, _ := serveLibraries(t, append([]obj{tc.library}, good...)...)
			r, s := apps()
			err := newHarness(t, r, s, []string{"m1", "s2"}, named(url)).Pass(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got error %v, want one about %s", err, tc.want)
			}
			equal(t, "radarr", r.writes, nil)
			equal(t, "sonarr", s.writes, nil)
		})
	}
}

func TestLibrariesOfAnUnusedAppAreIgnored(t *testing.T) {
	t.Parallel()
	url, _ := serveLibraries(t, plexLibrary("Films", "movie", "/films"), plexLibrary("Temp Films", "movie", "/temp/films"))
	r, _ := apps()
	newHarness(t, r, nil, []string{"m1"}, named(url)).pass(t)
	equal(t, "writes", r.writes, []string{"POST movie"})
}

func TestSortsTitlesByGenre(t *testing.T) {
	t.Parallel()
	url, _ := serveLibraries(t, plexLibrary("Rest", "movie", "/films"), plexLibrary("Docs", "movie", "/temp/films"),
		plexLibrary("Anime", "show", "/anime"), plexLibrary("Shows", "show", "/shows"))
	sorted := func(c *config.Config) {
		named(url)(c)
		c.Libraries = config.Libraries{Temporary: []config.Library{
			{Name: "Docs", Type: config.Movies, Match: config.Match{Genre: config.Values{"documentary"}}},
			{Name: "Rest", Type: config.Movies},
			{Name: "Anime", Type: config.Shows, Match: config.Match{Genre: config.Values{"anime"}}},
			{Name: "Shows", Type: config.Shows},
		}}
	}
	for name, tc := range map[string]struct {
		genres      []string
		movie, show string
	}{
		"matching": {[]string{"Anime", "Documentary"}, "/temp/films", "/anime"},
		"other":    {[]string{"Drama"}, "/films", "/shows"},
		"unknown":  {nil, "/films", "/shows"},
	} {
		t.Run(name, func(t *testing.T) {
			r, s := apps()
			r.genres, s.genres = tc.genres, tc.genres
			newHarness(t, r, s, []string{"m1", "s2"}, sorted).pass(t)
			if len(r.bodies) != 1 || r.bodies[0]["rootFolderPath"] != tc.movie {
				t.Errorf("movie added as %v", r.bodies)
			}
			if len(s.bodies) != 1 || s.bodies[0]["rootFolderPath"] != tc.show {
				t.Errorf("show added as %v", s.bodies)
			}
		})
	}
	t.Run("a dry run looks a title up once", func(t *testing.T) {
		r, _ := apps()
		h := newHarness(t, r, nil, []string{"m1"}, func(c *config.Config) { sorted(c); c.DryRun = true })
		h.pass(t)
		h.pass(t)
		if r.lookups != 1 {
			t.Errorf("%d lookups", r.lookups)
		}
	})
	t.Run("a failed lookup adds nothing until it works", func(t *testing.T) {
		r, _ := apps()
		r.broken = map[string]bool{"GET movie/lookup/tmdb": true}
		h := newHarness(t, r, nil, []string{"m1"}, sorted)
		h.pass(t)
		equal(t, "writes", r.writes, nil)
		r.broken = nil
		h.pass(t)
		equal(t, "writes once back", r.writes, []string{"POST movie"})
	})
}

func TestCreatesMissingLibraries(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, dryRun bool, folder string) (*harness, *fakeArr, *[]string) {
		t.Helper()
		var created []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				q := r.URL.Query()
				created = append(created, strings.Join([]string{q.Get("name"), q.Get("type"), q.Get("location"), q.Get("agent"), q.Get("scanner"), q.Get("language")}, "|"))
				w.WriteHeader(http.StatusCreated)
				return
			}
			_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Directory": []obj{plexLibrary("Films", "movie", "/films", "/temp/films")}}})
		}))
		t.Cleanup(srv.Close)
		r, s := apps()
		h := newHarness(t, r, s, []string{"m1"}, func(c *config.Config) {
			c.DryRun = dryRun
			c.Plex.URL = srv.URL
			c.Libraries.Temporary = []config.Library{
				{Name: "Temp Films", Type: config.Movies, Folder: folder}, {Name: "Temp Shows", Type: config.Shows, Folder: "/temp/shows"},
			}
		})
		return h, r, &created
	}
	t.Run("live", func(t *testing.T) {
		h, r, created := setup(t, false, "/temp/films/")
		h.pass(t)
		h.pass(t)
		equal(t, "created", *created, []string{
			"Temp Films|movie|/temp/films|tv.plex.agents.movie|Plex Movie|en-US",
			"Temp Shows|show|/temp/shows/|tv.plex.agents.series|Plex TV Series|en-US",
		})
		if len(r.bodies) == 0 || r.bodies[0]["rootFolderPath"] != "/temp/films" {
			t.Errorf("movie added as %v", r.bodies)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		h, _, created := setup(t, true, "/temp/films")
		h.pass(t)
		equal(t, "created", *created, nil)
		d, err := h.store.Decisions(context.Background(), 10)
		if err != nil || len(d) != 3 || d[2].Action != "create library" {
			t.Errorf("decisions %v, error %v", d, err)
		}
	})
	t.Run("a mistake creates none", func(t *testing.T) {
		h, _, created := setup(t, false, "/not/a/root")
		if err := h.Pass(context.Background()); err == nil || !strings.Contains(err.Error(), "not a root folder") {
			t.Errorf("got %v", err)
		}
		equal(t, "created", *created, nil)
	})
}

func TestUsesTheLanguageThatWasPicked(t *testing.T) {
	t.Parallel()
	path := func(key string) string { return "/library/sections/" + key }
	setup := func(t *testing.T, change func(*config.Config)) (*fakeScans, *harness) {
		f := newFakeScans()
		// Shows is one that supervisarr doesn't know.
		f.language = map[string]string{path("1"): "en-US", path("2"): "de-DE", path("3"): "en-US", path("4"): "en-US", path("5"): "de-de"}
		return f, f.harness(t, func(c *config.Config) {
			c.Watchlist.Mode, c.Plex.Language = config.Download, "de-DE"
			c.Libraries.Permanent = []config.Library{
				{Name: "Films", Type: config.Movies}, {Name: "Anime", Type: config.Shows, Match: config.Match{Genre: config.Values{"anime"}}},
			}
			if change != nil {
				change(c)
			}
		})
	}
	t.Run("live", func(t *testing.T) {
		f, h := setup(t, func(c *config.Config) { c.Watchlist.Only = []string{"tmdb:9"} })
		h.pass(t)
		h.pass(t)
		equal(t, "changes", f.changes, []string{path("1"), path("3")})
		if f.language[path("1")] != "de-DE" || f.language[path("4")] != "en-US" {
			t.Errorf("languages %v", f.language)
		}
		if f.settings[path("1")]["enableCinemaTrailers"] != true {
			t.Error("changed something else")
		}
	})
	t.Run("not picked", func(t *testing.T) {
		f, h := setup(t, func(c *config.Config) { c.Plex.Language = config.Default().Plex.Language })
		h.pass(t)
		equal(t, "changes", f.changes, nil)
	})
	t.Run("dry run", func(t *testing.T) {
		f, h := setup(t, func(c *config.Config) { c.DryRun = true })
		h.pass(t)
		h.pass(t)
		equal(t, "changes", f.changes, nil)
		d, err := h.store.Decisions(t.Context(), 20)
		if err != nil {
			t.Fatal(err)
		}
		var said []string
		for _, x := range d {
			if x.Action == "use language" {
				said = append(said, x.Title)
			}
		}
		slices.Sort(said)
		equal(t, "decisions", said, []string{"Films", "Temp Films"})
	})
	t.Run("one that Plex doesn't take", func(t *testing.T) {
		f, h := setup(t, nil)
		f.deaf = true
		h.pass(t)
		h.pass(t)
		equal(t, "changes", f.changes, []string{path("1"), path("3")})
		h.clock = h.clock.Add(retryAfter)
		h.pass(t)
		equal(t, "later changes", f.changes, []string{path("1"), path("3"), path("1"), path("3")})
	})
}
