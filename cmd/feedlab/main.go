// Command feedlab prints what the old and new For You rules suggest, side by side. It only reads,
// and keeps its database in a temporary directory. It is for trying the rules out.
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"os/signal"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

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
	log.Info("reading, which takes a few minutes")
	return supervisor.New(cfg, plex.New(plex.DiscoverURL, cfg.Plex.Token), st, log).Lab(ctx, w)
}
