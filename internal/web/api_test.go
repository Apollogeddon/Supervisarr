package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestAPI(t *testing.T) {
	now := time.Now()
	f := &fakeSource{status: supervisor.Status{Titles: []supervisor.TitleStatus{
		{Kind: "movie", State: supervisor.Ready},
		{Kind: "movie", State: supervisor.Looking, Reason: "nothing usable", Since: now.Add(-49 * time.Hour)},
		{Kind: "movie", State: supervisor.Looking, Reason: "nothing usable", Since: now.Add(-time.Hour)},
		{Kind: "movie", State: supervisor.Unaired},
		{Kind: "series", State: supervisor.Coming},
		{Kind: "series", State: supervisor.Deleted},
	}}}
	h := newAPI(&api{source: f, log: slog.New(slog.DiscardHandler), now: func() time.Time { return now }}, "a key")
	ask := func(method, path, key string) (int, string) {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("X-Api-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	const requests, issues = "/api/v1/request/count", "/api/v1/issue/count"
	for _, key := range []string{"", "a ke", "another"} {
		if code, body := ask(http.MethodGet, requests, key); code != http.StatusForbidden || strings.Contains(body, "total") {
			t.Errorf("key %q: %d %s", key, code, body)
		}
	}
	for path, want := range map[string]string{
		requests: `{"total":6,"movie":4,"tv":2,"pending":2,"approved":2,"declined":0,"processing":1,"available":1,"completed":1}`,
		issues:   `{"total":1,"video":0,"audio":0,"subtitles":0,"others":1,"open":1,"closed":0}`,
	} {
		if code, body := ask(http.MethodGet, path, "a key"); code != http.StatusOK || body != want {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if code, _ := ask(http.MethodPost, requests, "a key"); code != http.StatusMethodNotAllowed {
		t.Errorf("a write: status %d", code)
	}

	// Within a minute the answer is reused; after it, a failure is not hidden behind old numbers.
	f.status.Problems = []error{errors.New("private")}
	now = now.Add(59 * time.Second)
	if code, _ := ask(http.MethodGet, requests, "a key"); code != http.StatusOK {
		t.Errorf("reused: status %d", code)
	}
	now = now.Add(time.Second)
	if code, body := ask(http.MethodGet, requests, "a key"); code != http.StatusBadGateway || strings.Contains(body, "private") {
		t.Errorf("with an app down: %d %s", code, body)
	}
	f.status.Problems, f.err = nil, errors.New("private")
	if code, _ := ask(http.MethodGet, issues, "a key"); code != http.StatusBadGateway {
		t.Errorf("without the database: status %d", code)
	}
}
