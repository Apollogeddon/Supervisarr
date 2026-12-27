// Command feedlab prints what the old and new For You rules suggest, side by side. It only reads,
// and keeps its database in a temporary directory. It is for trying the rules out.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// counter counts the requests to each host.
type counter struct {
	mu    sync.Mutex
	hosts map[string]int
	next  http.RoundTripper
}

func (c *counter) RoundTrip(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	what := "other apps"
	if strings.HasSuffix(r.URL.Hostname(), ".plex.tv") {
		what = r.URL.Hostname()
	}
	c.hosts[what]++
	c.mu.Unlock()
	return c.next.RoundTrip(r)
}

func main() {
	path := flag.String("config", "/config/supervisarr.yaml", "path of the config file")
	out := flag.String("out", "", "file to write to, instead of the screen")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *path, *out, log); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1) //nolint:gocritic // stop only releases the signal handler, which exiting does too
	}
}

func run(ctx context.Context, path, out string, log *slog.Logger) (err error) {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "feedlab")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	// Dry, every client refuses to write.
	cfg.DryRun, cfg.ForYou, cfg.DataDir = true, true, dir
	st, err := store.Open(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	var w io.Writer = os.Stdout
	if out != "" {
		f, err := os.Create(out)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		w = f
	}
	if cfg.Plex.URL == "" {
		log.Warn("plex.url isn't set, so it only learns from the watchlist")
	}
	requests := &counter{hosts: map[string]int{}, next: http.DefaultTransport}
	http.DefaultTransport = requests // every client uses it
	log.Info("reading, which takes a few minutes")
	if err := supervisor.New(cfg, plex.New(plex.DiscoverURL, cfg.Plex.Token), st, log).Lab(ctx, w); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "\n# Requests\n\nWhat a first refresh takes, with a few more for the old rules: %v\n", requests.hosts)
	return err
}
