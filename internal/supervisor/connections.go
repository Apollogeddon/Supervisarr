package supervisor

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
)

// connectTimeout is how long an app may take to say that it's there.
const connectTimeout = 5 * time.Second

// ErrWrongKey means that an app turned its API key down.
var ErrWrongKey = errors.New("the API key was turned down")

// Connection is how an app that supervisarr uses is doing.
type Connection struct {
	Name    string
	Version string    // of an app that says
	At      time.Time // when it was last reached, for an app that isn't asked for each page
	Err     error
}

// contact is the latest attempt to reach an app. At is the last one that worked.
type contact struct {
	at  time.Time
	err error
}

// heard records how an attempt to reach an app went.
func (s *Supervisor) heard(c *contact, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.err = err
	if err == nil {
		c.at = s.now()
	}
}

// connections asks Radarr and Sonarr. Plex and Home Assistant are as the last pass found them, so
// that opening a page doesn't call either.
func (s *Supervisor) connections(ctx context.Context) []Connection {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	s.mu.Lock()
	out := make([]Connection, 0, 6) // room for every app, so that adding one moves none
	out = append(out, Connection{Name: "Plex", At: s.plexHeard.at, Err: s.plexHeard.err})
	home := Connection{Name: "Home Assistant", At: s.homeHeard.at, Err: s.homeHeard.err}
	s.mu.Unlock()

	var wg sync.WaitGroup
	ask := func(name string, version func(context.Context) (string, error)) {
		out = append(out, Connection{Name: name})
		app := &out[len(out)-1] // not out itself, which the next ask changes
		wg.Go(func() {
			version, err := version(ctx)
			var status *arr.StatusError
			if errors.As(err, &status) && status.Code == http.StatusUnauthorized {
				err = ErrWrongKey
			}
			app.Version, app.Err = version, err
		})
	}
	// In the order that pages list them.
	askClient := func(name string, client *qbit.Client) {
		ask(name, func(ctx context.Context) (string, error) {
			version, err := client.Version(ctx)
			if errors.Is(err, qbit.ErrLogin) {
				err = ErrWrongKey
			} else if errors.Is(err, qbit.ErrNotFound) {
				err = errors.New("there is no client at its address")
			}
			return version, err
		})
	}
	if s.torrents != nil {
		askClient("Torrent", s.torrents)
	}
	if s.keepsFrom != s.torrents {
		askClient("Downloads", s.keepsFrom)
	}
	if s.radarr != nil {
		ask("Radarr", s.radarr.Version)
	}
	if s.sonarr != nil {
		ask("Sonarr", s.sonarr.Version)
	}
	wg.Wait()
	if s.cfg.HomeAssistant.URL != "" {
		out = append(out, home)
	}
	return out
}
