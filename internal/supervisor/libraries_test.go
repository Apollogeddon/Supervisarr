package supervisor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
		if r.URL.Path != "/library/sections" || r.Header.Get("X-Plex-Token") != "token" {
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
			Temporary: config.Library{Movies: "Temp Films", Shows: "Temp Shows"},
			Permanent: config.Library{Movies: "Films", Shows: "Shows", Anime: "Anime"},
		}
	}
}

func apps() (radarr, sonarr *fakeArr) {
	return &fakeArr{roots: []string{"/films", "/temp/films"}}, &fakeArr{roots: []string{"/shows", "/anime", "/temp/shows/"}}
}

func TestAddsToTheTemporaryLibraries(t *testing.T) {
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
	if n := reads.Load(); n != 1 {
		t.Errorf("read the libraries %d times, so Plex being down later would stop a pass", n)
	}
}

func TestLibraryMistakesStopThePass(t *testing.T) {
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
	url, _ := serveLibraries(t, plexLibrary("Films", "movie", "/films"), plexLibrary("Temp Films", "movie", "/temp/films"))
	r, _ := apps()
	newHarness(t, r, nil, []string{"m1"}, named(url)).pass(t)
	equal(t, "writes", r.writes, []string{"POST movie"})
}
