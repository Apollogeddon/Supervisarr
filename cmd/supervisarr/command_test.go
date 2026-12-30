package main

import (
	"bytes"
	"context"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// asCommand has the test binary be supervisarr, for what ends the process.
const asCommand = "SUPERVISARR_TEST_AS_COMMAND"

func TestMain(m *testing.M) {
	if os.Getenv(asCommand) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// command runs supervisarr with those arguments in a process of its own.
func command(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, os.Args[0], args...)
	c.Env = append(os.Environ(), asCommand+"=1")
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr = &out, &errs
	_ = c.Run()
	return out.String(), errs.String(), c.ProcessState.ExitCode()
}

// inside runs main in this process, and returns what it printed.
func inside(t *testing.T, args ...string) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, before, flags := os.Stdout, os.Args, flag.CommandLine
	defer func() { os.Stdout, os.Args, flag.CommandLine = stdout, before, flags }()
	os.Stdout, os.Args = w, append([]string{"supervisarr"}, args...)
	flag.CommandLine = flag.NewFlagSet("supervisarr", flag.PanicOnError)
	main()
	_ = w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestSaysItsVersion(t *testing.T) {
	if got := inside(t, "-version"); got != version+"\n" {
		t.Errorf("said %q", got)
	}
}

func TestChecksAConfigFile(t *testing.T) {
	good, _, _, passes, _ := setup(t)
	if got := inside(t, "-check", "-config", good); !strings.Contains(got, good+" is valid") {
		t.Errorf("said %q", got)
	}
	if passes.Load() > 0 {
		t.Error("connected to Plex")
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("watchlist: {mode: neither}\nnonsense: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code := command(t, "-check", "-config", bad)
	if code != 1 || out != "" || !strings.Contains(errs, bad+" has mistakes") {
		t.Errorf("exit code %d, said %q and %q", code, out, errs)
	}
}

func TestHealthcheckAsksTheOneThatRuns(t *testing.T) {
	config, _, listen, _, _ := setup(t)
	if err := healthcheck(config); err == nil {
		t.Error("healthy with nothing running")
	}
	code := http.StatusOK
	l, err := net.Listen("tcp", listen)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(code)
	}))
	_ = srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	defer srv.Close()
	if err := healthcheck(config); err != nil {
		t.Error(err)
	}
	// one that listens on every address
	text, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(listen)
	if err := os.WriteFile(config, bytes.Replace(text, []byte(listen), []byte(":"+port), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := healthcheck(config); err != nil {
		t.Error(err)
	}
	code = http.StatusServiceUnavailable
	if err := healthcheck(config); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("unhealthy one: %v", err)
	}
}

func TestStopsWithAnErrorWithoutAConfig(t *testing.T) {
	out, _, code := command(t, "-once", "-config", filepath.Join(t.TempDir(), "missing.yaml"))
	if code != 1 || !strings.Contains(out, "stopped") || !strings.Contains(out, "missing.yaml") {
		t.Errorf("exit code %d, said %q", code, out)
	}
}

// Without a database supervisarr doesn't know what the user has deleted, so it mustn't start. It can do without its log.
func TestStartsOnlyWithItsDatabase(t *testing.T) {
	config, plexURL, _, passes, _ := setup(t)
	dir := filepath.Dir(config)
	if err := os.Mkdir(filepath.Join(dir, "supervisarr.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, nil))
	if err := run(t.Context(), config, plexURL, true, log); err != nil || passes.Load() != 1 {
		t.Errorf("without a log: %d passes, %v", passes.Load(), err)
	}
	if !strings.Contains(out.String(), "the log is only kept until supervisarr stops") {
		t.Errorf("logged %s", out.String())
	}
	if err := os.Remove(filepath.Join(dir, "supervisarr.db")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "supervisarr.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), config, plexURL, true, log); err == nil || passes.Load() != 1 {
		t.Errorf("without a database: %d passes, %v", passes.Load(), err)
	}
}

// lines is a log that can be read while it's written.
type lines struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (l *lines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.Write(b)
}

func (l *lines) has(text string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Contains(l.out.String(), text)
}

// A pass that fails doesn't stop supervisarr.
func TestGoesOnAfterAPassThatFails(t *testing.T) {
	config, plexURL, listen, _, down := setup(t)
	down.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out, done := new(lines), make(chan error, 1)
	go func() { done <- run(ctx, config, plexURL, false, slog.New(slog.NewTextHandler(out, nil))) }()
	for end := time.Now().Add(20 * time.Second); !out.has("pass failed"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it never failed")
		}
	}
	// the first pass can fail before the server listens
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		res, err := http.Get("http://" + listen + "/healthz")
		if err == nil {
			_ = res.Body.Close()
			break
		}
		if time.Now().After(end) {
			t.Fatalf("it stopped: %v", err)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if out.has("secret") {
		t.Error("a secret was logged")
	}
}
