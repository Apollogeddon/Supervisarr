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
	h := newHarness(t, &fakeArr{}, &fakeArr{broken: map[string]bool{"GET system/status": true}}, nil, func(c *config.Config) {
		c.HomeAssistant.URL, c.TorrentClient.URL = refuses.URL, refuses.URL
	})
	look := func() map[string]Connection {
		out := map[string]Connection{}
		for _, c := range h.connections(t.Context()) {
			out[c.Name] = c
		}
		return out
	}
	got := look()
	if len(got) != 5 || !errors.Is(got["Torrent"].Err, ErrWrongKey) || got["Radarr"].Version != "7.1.0" || got["Radarr"].Err != nil || got["Sonarr"].Err == nil {
		t.Errorf("apps: %+v", got)
	}
	if p := got["Plex"]; !p.At.IsZero() || p.Err != nil {
		t.Errorf("Plex before a pass: %+v", p)
	}
	h.pass(t)
	if err := h.TestWebhook(t.Context(), "http://x/api/webhook/1"); err == nil {
		t.Error("no error from Home Assistant")
	}
	got = look()
	if p := got["Plex"]; !p.At.Equal(testNow) || p.Err != nil {
		t.Errorf("Plex after a pass: %+v", p)
	}
	if got["Home Assistant"].Err == nil {
		t.Error("Home Assistant looks fine")
	}

	h = newHarness(t, &fakeArr{}, nil, nil, func(c *config.Config) { c.Radarr.URL = refuses.URL })
	if got := look(); len(got) != 2 || !errors.Is(got["Radarr"].Err, ErrWrongKey) {
		t.Errorf("with a wrong key: %+v", got)
	}

	elsewhere := httptest.NewServer(http.NotFoundHandler())
	defer elsewhere.Close()
	h = newHarness(t, nil, nil, nil, func(c *config.Config) { c.TorrentClient.URL = elsewhere.URL })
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
		all := func(c *config.Config) { c.TorrentClient.URL, c.HomeAssistant.URL = client, works.URL }
		for _, radarr := range []*fakeArr{{}, broken} {
			if got := names(newHarness(t, radarr, &fakeArr{}, nil, all)); !slices.Equal(got, []string{"Plex", "Torrent", "Radarr", "Sonarr", "Home Assistant"}) {
				t.Errorf("got %q", got)
			}
		}
	}
	two := func(c *config.Config) {
		c.TorrentClient.URL, c.PermanentTorrentClient.URL = works.URL, works.URL+"/other"
	}
	if got := names(newHarness(t, &fakeArr{}, nil, nil, two)); !slices.Equal(got, []string{"Plex", "Torrent", "Downloads", "Radarr"}) {
		t.Errorf("with two clients: %q", got)
	}
	only := func(c *config.Config) { c.PermanentTorrentClient.URL = works.URL }
	if got := names(newHarness(t, &fakeArr{}, nil, nil, only)); !slices.Equal(got, []string{"Plex", "Downloads", "Radarr"}) {
		t.Errorf("with only the one for downloads: %q", got)
	}
	if got := names(newHarness(t, nil, &fakeArr{}, nil, nil)); !slices.Equal(got, []string{"Plex", "Sonarr"}) {
		t.Errorf("without the rest: %q", got)
	}
}
