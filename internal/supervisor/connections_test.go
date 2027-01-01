package supervisor

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

func TestConnections(t *testing.T) {
	t.Parallel()
	refuses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer refuses.Close()
	prowlarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/system/status" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"version":"3.2.1.5"}`))
	}))
	defer prowlarr.Close()
	h := newHarness(t, &fakeArr{}, &fakeArr{broken: map[string]bool{"GET system/status": true}}, nil, func(c *config.Config) {
		c.Torrent.URL, c.Prowlarr = refuses.URL, config.Prowlarr{URL: prowlarr.URL, APIKey: "k"}
	})
	look := func() map[string]Connection {
		out := map[string]Connection{}
		for _, c := range h.connections(t.Context()) {
			out[c.Name] = c
		}
		return out
	}
	got := look()
	if len(got) != 5 || got["Prowlarr"].Version != "3.2.1.5" || !errors.Is(got["Torrent"].Err, ErrWrongKey) || got["Radarr"].Version != "7.1.0" || got["Radarr"].Err != nil || got["Sonarr"].Err == nil {
		t.Errorf("apps: %+v", got)
	}
	if p := got["Plex"]; !p.At.IsZero() || p.Err != nil {
		t.Errorf("Plex before a pass: %+v", p)
	}
	h.pass(t)
	got = look()
	if p := got["Plex"]; !p.At.Equal(testNow) || p.Err != nil {
		t.Errorf("Plex after a pass: %+v", p)
	}

	h = newHarness(t, &fakeArr{}, nil, nil, func(c *config.Config) {
		c.Radarr.URL, c.Prowlarr = refuses.URL, config.Prowlarr{URL: refuses.URL, APIKey: "k"}
	})
	if got := look(); len(got) != 3 || !errors.Is(got["Radarr"].Err, ErrWrongKey) || !errors.Is(got["Prowlarr"].Err, ErrWrongKey) {
		t.Errorf("with a wrong key: %+v", got)
	}

	elsewhere := httptest.NewServer(http.NotFoundHandler())
	defer elsewhere.Close()
	h = newHarness(t, nil, nil, nil, func(c *config.Config) { c.Torrent.URL = elsewhere.URL })
	if got := look()["Torrent"]; got.Err == nil || got.Err.Error() != "there is no client at its address" {
		t.Errorf("at a wrong address: %+v", got)
	}
}

func TestOrderOfConnections(t *testing.T) {
	t.Parallel()
	works := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("v5.3")) }))
	defer works.Close()
	names := func(h *harness) (out []string) {
		for _, c := range h.connections(t.Context()) {
			out = append(out, c.Name)
		}
		return out
	}
	broken := &fakeArr{broken: map[string]bool{"GET system/status": true}}
	for _, client := range []string{works.URL, "http://127.0.0.1:1"} {
		all := func(c *config.Config) { c.Torrent.URL, c.Prowlarr = client, config.Prowlarr{URL: client, APIKey: "k"} }
		for _, radarr := range []*fakeArr{{}, broken} {
			if got := names(newHarness(t, radarr, &fakeArr{}, nil, all)); !slices.Equal(got, []string{"Plex", "Torrent", "Radarr", "Sonarr", "Prowlarr"}) {
				t.Errorf("got %q", got)
			}
		}
	}
	if got := names(newHarness(t, nil, &fakeArr{}, nil, nil)); !slices.Equal(got, []string{"Plex", "Sonarr"}) {
		t.Errorf("without the rest: %q", got)
	}
}
