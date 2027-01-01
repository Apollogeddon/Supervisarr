// Command supervisarr decides what Radarr and Sonarr fetch, from a Plex watchlist.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/health"
	"github.com/Apollogeddon/supervisarr/internal/logs"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
	"github.com/Apollogeddon/supervisarr/internal/web"
)

// version is set by the build.
var version = "dev"

func main() {
	path := flag.String("config", "/config/supervisarr.yaml", "path of the config file")
	once := flag.Bool("once", false, "run one pass, then exit")
	check := flag.Bool("check", false, "check the config file without connecting to anything, then exit")
	healthy := flag.Bool("healthcheck", false, "ask the supervisarr running on this host whether it's healthy, then exit")
	showVersion := flag.Bool("version", false, "print the version, then exit")
	flag.Parse()
	if *showVersion {
		_, _ = fmt.Fprintln(os.Stdout, version)
		return
	}
	if *check {
		if err := config.Check(*path); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "%s has mistakes:\n%v\n", *path, err)
			os.Exit(1)
		}
		_, _ = fmt.Fprintf(os.Stdout, "%s is valid. Secrets that aren't set here were not checked.\n", *path)
		return
	}
	if *healthy {
		if err := healthcheck(*path); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "unhealthy: %v\n", err)
			os.Exit(1)
		}
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *path, plex.DiscoverURL, *once, log); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1) //nolint:gocritic // stop only releases the signal handler, which exiting does too
	}
}

// source is what the pages show.
type source struct {
	*supervisor.Supervisor
	*logs.Log
}

func run(ctx context.Context, path, plexURL string, once bool, log *slog.Logger) (err error) {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	kept, problem := logs.Open(cfg.DataDir, cfg.Plex.Token, cfg.Radarr.APIKey, cfg.Sonarr.APIKey, cfg.Web.Password, cfg.Web.APIKey, cfg.Torrent.Password)
	defer func() {
		if err != nil {
			// The caller prints it, which the page would never show.
			slog.New(kept.Handler()).Error("stopped", "err", err)
		}
		_ = kept.Close()
	}()
	log = slog.New(slog.NewMultiHandler(log.Handler(), kept.Handler()))
	if problem != nil {
		log.Warn("the log is only kept until supervisarr stops", "err", problem)
	}
	if cfg.HomeAssistant != nil {
		log.Warn("home_assistant does nothing any more: take it out of the config file, as a later version will refuse it")
	}
	st, err := store.Open(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	sup := supervisor.New(cfg, plex.New(plexURL, cfg.Plex.Token), st, log)
	log.Info("started", "version", version, "dry_run", cfg.DryRun, "mode", cfg.Watchlist.Mode, "tag", cfg.Watchlist.Tag, "only", len(cfg.Watchlist.Only))
	if once {
		return sup.Pass(ctx)
	}

	// A pass can take a few minutes on top of the interval when it has a lot to search for.
	monitor := health.New(3*cfg.Interval + 10*time.Minute)
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", monitor)
	wake := make(chan struct{}, 1)
	soon := func() {
		select {
		case wake <- struct{}{}:
		default: // a pass is already due
		}
	}
	if cfg.Web.APIKey != "" {
		mux.Handle("/api/v1/", web.NewAPI(sup, cfg.Web.APIKey, version, log, soon))
	}
	if cfg.Web.Password != "" {
		mux.Handle("/", web.New(source{sup, kept}, cfg.Web.Password, log, soon))
	}
	srv := &http.Server{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	defer func() { _ = srv.Close() }()

	go sup.KeepForYou(ctx)
	go sup.WatchHealth(ctx)

	tick := time.NewTicker(cfg.Interval)
	defer tick.Stop()
	// Between passes, so that a new copy takes the place of the old one soon after it has arrived.
	swaps := time.NewTicker(supervisor.SwapEvery)
	defer swaps.Stop()
	for {
		if err := sup.Pass(ctx); err == nil {
			monitor.Good()
		} else if ctx.Err() == nil {
			log.Error("pass failed", "err", err)
		}
		for waiting := true; waiting; {
			select {
			case <-ctx.Done():
				log.Info("stopping")
				return nil
			case err := <-failed:
				return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
			case <-swaps.C:
				sup.Swaps(ctx)
			case <-tick.C:
				waiting = false
			case <-wake:
				sup.Swaps(ctx) // the user may have just asked for one
				waiting = false
			}
		}
	}
}
