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
	"sync"
	"sync/atomic"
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
	*settings
}

// settings is the configuration in use, which the Setup page can change. It outlives the supervisor that runs by it.
type settings struct {
	mu      sync.Mutex
	now     config.Config
	changed chan struct{}
}

// Settings returns the configuration.
func (s *settings) Settings() config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

// ChangeSettings saves some settings, and has supervisarr start again by them.
func (s *settings) ChangeSettings(changes map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.now.Change(changes)
	return s.take(next, err)
}

// ChangeIndexers saves which indexers there are, and has supervisarr start again with them.
func (s *settings) ChangeIndexers(change func([]config.Indexer) []config.Indexer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.now.ChangeIndexers(change)
	return s.take(next, err)
}

// take is for whoever holds mu.
func (s *settings) take(next config.Config, err error) error {
	if err != nil {
		return err
	}
	s.now = next
	select {
	case s.changed <- struct{}{}:
	default: // it's about to start again anyway
	}
	return nil
}

// front serves what the supervisor of the moment has.
type front struct{ mux atomic.Pointer[http.ServeMux] }

func (f *front) ServeHTTP(w http.ResponseWriter, r *http.Request) { f.mux.Load().ServeHTTP(w, r) }

func run(ctx context.Context, path, plexURL string, once bool, log *slog.Logger) (err error) {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	kept, problem := logs.Open(cfg.DataDir, cfg.Plex.Token, cfg.Radarr.APIKey, cfg.Sonarr.APIKey, cfg.Prowlarr.APIKey, cfg.Web.Password, cfg.Web.APIKey, cfg.Torrent.Password)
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
	if cfg.Unsaved != nil {
		log.Warn("some of what was set on the Setup page isn't used", "err", cfg.Unsaved)
	}
	if once {
		return supervisor.New(cfg, plex.New(plexURL, cfg.Plex.Token), st, log).Pass(ctx)
	}

	a := app{settings: &settings{now: cfg, changed: make(chan struct{}, 1)}, guard: web.NewGuard(cfg.Web.Password), log: log, kept: kept, store: st, plexURL: plexURL, failed: make(chan error, 1)}
	a.show(http.NewServeMux()) // until the first supervisor is there
	srv := &http.Server{Addr: cfg.Listen, Handler: &a.front, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second}
	defer func() { _ = srv.Close() }()
	listening := false
	for {
		again, err := a.serve(ctx, func() {
			if !listening {
				listening = true
				go func() { a.failed <- srv.ListenAndServe() }()
			}
		})
		if !again || err != nil {
			return err
		}
		log.Info("starting again with the new settings")
	}
}

// app is what stays when a setting changes.
type app struct {
	*settings
	front
	guard   *web.Guard
	log     *slog.Logger
	kept    *logs.Log
	store   *store.Store
	plexURL string
	failed  chan error
}

func (a *app) show(mux *http.ServeMux) { a.mux.Store(mux) }

// serve supervises by the settings of now, until they change or ctx is done. ready is called once there are pages.
func (a *app) serve(ctx context.Context, ready func()) (again bool, err error) {
	cfg, log := a.Settings(), a.log
	sup := supervisor.New(cfg, plex.New(a.plexURL, cfg.Plex.Token), a.store, log)
	log.Info("started", "version", version, "dry_run", cfg.DryRun, "mode", cfg.Watchlist.Mode, "tag", cfg.Watchlist.Tag, "only", len(cfg.Watchlist.Only))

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
		mux.Handle("/", web.New(source{sup, a.kept, a.settings}, a.guard, log, soon))
	}
	a.show(mux)
	ready()

	// All of it stops before the next one starts, so that no two act at once. Only a search that a page asked for goes on.
	run, stop := context.WithCancel(ctx)
	var background sync.WaitGroup
	defer background.Wait()
	defer stop()
	background.Go(func() { sup.KeepForYou(run) })
	background.Go(func() { sup.WatchHealth(run) })
	background.Go(func() {
		select {
		case <-run.Done():
		case <-a.changed:
			stop()
		}
	})

	tick := time.NewTicker(cfg.Interval)
	defer tick.Stop()
	// Between passes, so that a new copy takes the place of the old one soon after it has arrived.
	swaps := time.NewTicker(supervisor.SwapEvery)
	defer swaps.Stop()
	for {
		if err := sup.Pass(run); err == nil {
			monitor.Good()
		} else if run.Err() == nil {
			log.Error("pass failed", "err", err)
		}
		for waiting := true; waiting; {
			select {
			case <-run.Done():
				if ctx.Err() != nil {
					log.Info("stopping")
				}
				return ctx.Err() == nil, nil
			case err := <-a.failed:
				return false, fmt.Errorf("listen on %s: %w", cfg.Listen, err)
			case <-swaps.C:
				sup.Swaps(run)
			case <-tick.C:
				waiting = false
			case <-wake:
				sup.Swaps(run) // the user may have just asked for one
				waiting = false
			}
		}
	}
}
