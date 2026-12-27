package qbit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// everything is each call that there is.
func everything(c *Client) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"files":   func(ctx context.Context) error { _, err := c.Files(ctx, "ab"); return err },
		"hashes":  func(ctx context.Context) error { _, err := c.Hashes(ctx); return err },
		"version": func(ctx context.Context) error { _, err := c.Version(ctx); return err },
		"want":    func(ctx context.Context) error { return c.Want(ctx, "ab", []int{1}, true) },
		"delete":  func(ctx context.Context) error { return c.Delete(ctx, "ab") },
	}
}

// Only a 404 means that the client doesn't have a torrent, as what it doesn't have can be forgotten.
func TestAProblemIsntATorrentThatIsGone(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "starting", http.StatusServiceUnavailable) }))
	defer broken.Close()
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("["))
	}))
	defer cut.Close()
	for name, url := range map[string]string{"not running": down.URL, "starting": broken.URL, "cut off": cut.URL, "no address": "://"} {
		for what, call := range everything(New(url, "", "")) {
			if err := call(t.Context()); err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrLogin) {
				t.Errorf("%s, %s: %v", name, what, err)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for what, call := range everything(New(broken.URL, "", "")) {
		if err := call(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("stopped, %s: %v", what, err)
		}
	}
}

func TestAnswersThatArentLists(t *testing.T) {
	for _, body := range []string{"", "Fails.", "<html>", `{"error": "x"}`, `[{"index": "x", "hash": 5}]`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
		c := New(srv.URL, "", "")
		if files, err := c.Files(t.Context(), "ab"); err == nil || len(files) > 0 {
			t.Errorf("%q: files %v, %v", body, files, err)
		}
		if hashes, err := c.Hashes(t.Context()); err == nil || len(hashes) > 0 {
			t.Errorf("%q: hashes %v, %v", body, hashes, err)
		}
		srv.Close()
	}
}

// The password must not go to wherever a server points.
func TestFollowsNoRedirect(t *testing.T) {
	asked := 0
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer elsewhere.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	for what, call := range everything(New(srv.URL, "me", "secret")) {
		if err := call(t.Context()); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if asked > 0 {
		t.Errorf("went there %d times", asked)
	}
}

func TestStopsWhenTheLoginBreaks(t *testing.T) {
	for name, c := range map[string]struct {
		breaks string // the call that the connection is lost at
		want   error
	}{"at the login": {breaks: "login"}, "after it": {breaks: "again"}, "never": {want: ErrLogin}} {
		in := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			login := strings.HasSuffix(r.URL.Path, "/auth/login")
			if login && c.breaks == "login" || in && c.breaks == "again" {
				panic(http.ErrAbortHandler)
			}
			if in = in || login; !login {
				w.WriteHeader(http.StatusForbidden) // even once it's logged in
			}
		}))
		err := New(srv.URL, "me", "secret").Delete(t.Context(), "ab")
		srv.Close()
		if err == nil || errors.Is(err, ErrLogin) != (c.want != nil) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAsksBeforeAnyChange(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer srv.Close()
	c, no := New(srv.URL, "", ""), errors.New("no")
	c.Allow = func(context.Context) error { return no }
	if err := c.Want(t.Context(), "ab", nil, true); err != nil {
		t.Errorf("nothing to choose: %v", err)
	}
	for what, err := range map[string]error{"want": c.Want(t.Context(), "ab", []int{1}, false), "delete": c.Delete(t.Context(), "ab")} {
		if !errors.Is(err, no) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if asked > 0 {
		t.Errorf("made %d requests all the same", asked)
	}
}
