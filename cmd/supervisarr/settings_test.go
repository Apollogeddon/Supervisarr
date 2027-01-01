package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// A setting that is saved on the page is used at once, by the same logins, and after a restart.
func TestStartsAgainWithNewSettings(t *testing.T) {
	const password = "a long password"
	t.Setenv("SUPERVISARR_PASSWORD", password)
	config, plexURL, listen, passes, _ := setup(t)
	start := func() (stop func()) {
		ctx, cancel := context.WithCancel(context.Background())
		out, done := new(lines), make(chan error, 1)
		go func() { done <- run(ctx, config, plexURL, false, slog.New(slog.NewTextHandler(out, nil))) }()
		return func() {
			t.Helper()
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
			if n := strings.Count(out.out.String(), "msg=stopping"); n != 1 {
				t.Errorf("stopped %d times", n)
			}
		}
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never " + what)
			}
		}
	}
	page := func(path string) string {
		res, err := client.Get("http://" + listen + path)
		if err != nil {
			return ""
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	send := func(path string, values url.Values) string {
		t.Helper()
		res, err := client.PostForm("http://"+listen+path, values)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}

	stop := start()
	until("there", func() bool { return strings.Contains(page("/login"), "password") })
	send("/login", url.Values{"password": {password}})
	before := passes.Load()
	until("passed", func() bool { return passes.Load() > 0 })
	if got := page("/"); strings.Contains(got, `href="/for-you"`) {
		t.Fatal("For You is on already")
	}
	if got := send("/setup", url.Values{"for_you.enabled": {"true"}, "interval": {"10m"}}); !strings.Contains(got, "Saved.") {
		t.Fatalf("got %s", got)
	}
	until("started again", func() bool { return strings.Contains(page("/"), `href="/for-you"`) && passes.Load() > before })
	stop()

	stop = start()
	defer stop()
	until("there", func() bool { return strings.Contains(page("/login"), "password") })
	send("/login", url.Values{"password": {password}})
	if got := page("/setup"); !strings.Contains(got, `<option value="10m" selected>`) {
		t.Error("forgot it")
	}
	if text, err := os.ReadFile(config); err != nil || strings.Contains(string(text), "10m") {
		t.Errorf("the config file changed: %v", err)
	}
}
