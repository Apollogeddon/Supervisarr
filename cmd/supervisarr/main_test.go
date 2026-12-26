package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/logs"
)

// setup serves an empty Plex watchlist and an empty Radarr, and returns a config for them and the
// address of the health check. While down is set, Plex fails.
func setup(t *testing.T) (config, plexURL, listen string, passes *atomic.Int32, down *atomic.Bool) {
	t.Helper()
	passes, down = new(atomic.Int32), new(atomic.Bool)
	plex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		passes.Add(1)
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"MediaContainer": {"totalSize": 0}}`))
	}))
	t.Cleanup(plex.Close)
	radarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/qualityprofile":
			_, _ = w.Write([]byte(`[{"id": 1, "name": "Any"}]`))
		case "/api/v3/rootfolder":
			_, _ = w.Write([]byte(`[{"path": "/movies"}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(radarr.Close)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen = l.Addr().String()
	_ = l.Close()
	dir := t.TempDir()
	config = filepath.Join(dir, "c.yaml")
	yaml := fmt.Sprintf("data_dir: %q\nlisten: %q\nplex: {token: plex-secret}\nradarr: {url: %q, api_key: radarr-secret}\n", dir, listen, radarr.URL)
	if err := os.WriteFile(config, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return config, plex.URL, listen, passes, down
}

func TestRunsServesHealthAndStops(t *testing.T) {
	config, plexURL, listen, passes, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, config, plexURL, false, slog.New(slog.DiscardHandler)) }()

	healthy := func() bool {
		res, err := http.Get("http://" + listen + "/healthz")
		if err != nil {
			return false
		}
		defer func() { _ = res.Body.Close() }()
		return res.StatusCode == http.StatusOK
	}
	for end := time.Now().Add(10 * time.Second); passes.Load() == 0 || !healthy(); {
		if time.Now().After(end) {
			t.Fatal("no pass, or not healthy")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stopping: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not stop")
	}
}

// The page is only there with a password.
func TestWebPage(t *testing.T) {
	for _, password := range []string{"", "long enough password"} {
		t.Setenv("SUPERVISARR_PASSWORD", password)
		config, plexURL, listen, passes, _ := setup(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- run(ctx, config, plexURL, false, slog.New(slog.DiscardHandler)) }()
		status := 0
		for end := time.Now().Add(10 * time.Second); (status == 0 || passes.Load() == 0) && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			req, _ := http.NewRequest(http.MethodGet, "http://"+listen+"/login", nil)
			if res, err := http.DefaultClient.Do(req); err == nil {
				status = res.StatusCode
				_ = res.Body.Close()
			}
		}
		want := http.StatusOK
		if password == "" {
			want = http.StatusNotFound
		}
		if status != want {
			t.Errorf("password %q: status %d, not %d", password, status, want)
		}
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func TestOnce(t *testing.T) {
	config, plexURL, _, passes, down := setup(t)
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, nil))
	if err := run(context.Background(), config, plexURL, true, log); err != nil || passes.Load() != 1 {
		t.Errorf("%d passes, error %v", passes.Load(), err)
	}
	down.Store(true)
	err := run(context.Background(), config, plexURL, true, log)
	if err == nil {
		t.Fatal("no error with Plex down")
	}
	if strings.Contains(out.String()+err.Error(), "secret") {
		t.Errorf("a secret was logged: %s %v", out.String(), err)
	}
	// What stopped it is what someone looks for once it runs again.
	kept, problem := logs.Open(filepath.Dir(config))
	if lines := kept.Lines(); problem != nil || len(lines) < 3 || lines[0].Text != "stopped" || lines[len(lines)-1].Text != "read the watchlist" && lines[len(lines)-1].Text != "started" {
		t.Errorf("kept %+v, error %v", lines, problem)
	}
	_ = kept.Close()
}

func TestStartupProblemsAreErrors(t *testing.T) {
	config, plexURL, listen, _, _ := setup(t)
	log := slog.New(slog.DiscardHandler)
	if err := run(context.Background(), config+".missing", plexURL, true, log); err == nil {
		t.Error("no error without a config file")
	}
	l, err := net.Listen("tcp", listen)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := run(ctx, config, plexURL, false, log); err == nil || !strings.Contains(err.Error(), "listen") {
		t.Errorf("port in use: got %v", err)
	}
}

// The counts are only there with a key, and don't need the page.
func TestCounts(t *testing.T) {
	t.Setenv("SUPERVISARR_API_KEY", "a key that is long enough")
	config, plexURL, listen, _, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, config, plexURL, false, slog.New(slog.DiscardHandler)) }()
	status := 0
	for end := time.Now().Add(10 * time.Second); status == 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if res, err := http.Get("http://" + listen + "/api/v1/request/count"); err == nil {
			status = res.StatusCode
			_ = res.Body.Close()
		}
	}
	if status != http.StatusForbidden {
		t.Errorf("without the key: status %d", status)
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}
