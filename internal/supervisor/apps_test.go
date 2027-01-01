package supervisor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// An app that isn't up yet is looked at again in the next pass, rather than in an hour.
func TestSetsUpAnAppThatStartsLater(t *testing.T) {
	t.Parallel()
	status, asked := http.StatusServiceUnavailable, 0
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/config/indexer" {
			asked++
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"id": 1, "rssSyncInterval": 60}`))
	}))
	defer app.Close()
	every := time.Hour
	h := newHarness(t, nil, nil, nil, func(c *config.Config) {
		c.Radarr.URL, c.Radarr.APIKey = app.URL, "k"
		c.Apps.Manage, c.Apps.NewReleases = config.ManagePreview, &every
	})
	pass := func() int {
		was := asked
		h.setUpApps(t.Context())
		return asked - was
	}
	for range 2 {
		if pass() == 0 {
			t.Error("waits for an app that couldn't be reached")
		}
	}
	status = http.StatusOK
	if pass() == 0 || pass() != 0 {
		t.Error("looks again at one that's set up, or not at one that came up")
	}
}

func TestRemovesIndexersOnlyOnceProwlarrIsSetUp(t *testing.T) {
	t.Parallel()
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("sends %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer app.Close()
	for _, m := range []config.Manage{config.ManageOff, config.ManagePreview} {
		h := newHarness(t, nil, nil, nil, func(c *config.Config) {
			c.DryRun = false
			c.Prowlarr.URL, c.Prowlarr.APIKey, c.Prowlarr.Manage = app.URL, "k", m
		})
		if err := h.RemoveIndexer(context.Background(), "Example One"); !errors.Is(err, ErrNotManaged) {
			t.Errorf("with %s: %v", m, err)
		}
	}
}

func TestIsAway(t *testing.T) {
	t.Parallel()
	for status, want := range map[int]bool{http.StatusBadGateway: true, http.StatusUnauthorized: false, http.StatusBadRequest: false} {
		if got := isAway(errors.Join(errors.New("other"), &arr.StatusError{Code: status})); got != want {
			t.Errorf("%d: %v", status, got)
		}
	}
	if isAway(nil) {
		t.Error("nothing wrong is away")
	}
}

// What is set up in the apps has nothing to do with plex.tv, which can be away for hours.
func TestSetsUpTheAppsWithoutPlexTV(t *testing.T) {
	t.Parallel()
	asked := false
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = asked || r.URL.Path == "/api/v3/config/indexer"
		_, _ = w.Write([]byte(`{"id": 1, "rssSyncInterval": 60}`))
	}))
	defer app.Close()
	every := time.Hour
	h := newHarness(t, nil, nil, nil, func(c *config.Config) {
		c.Radarr.URL, c.Radarr.APIKey = app.URL, "k"
		c.Apps.Manage, c.Apps.NewReleases = config.ManagePreview, &every
	})
	h.plex = plex.New("http://127.0.0.1:1", "t")
	if err := h.Pass(t.Context()); err == nil || !asked {
		t.Errorf("%v, and the app was asked: %v", err, asked)
	}
}
