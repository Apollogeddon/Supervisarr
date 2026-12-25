package web

import (
	"errors"
	"fmt"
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

func TestAPIWebhook(t *testing.T) {
	const path = "/api/v1/settings/notifications/webhook"
	const settings = `{"enabled":true,"types":12,"options":{"webhookUrl":"http://ha/api/webhook/x","jsonPayload":"{\\n}"}}`
	f := &fakeSource{}
	h := NewAPI(f, "a key", "1", slog.New(slog.DiscardHandler), func() {})
	ask := func(method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Api-Key", "a key")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	steps := []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"GET", path, "", 200, `{"enabled":false,"types":0,"options":{"webhookUrl":"","jsonPayload":""}}`},
		{"POST", path + "/test", settings, 204, ""},
		{"POST", path, settings, 200, settings},
		{"GET", path, "", 200, settings},
		{"POST", path, "{", 400, `{"message":"The webhook's settings couldn't be read.","status":400}`},
		{"POST", path, `{"options":{"jsonPayload":"` + strings.Repeat("x", maxBody) + `"}}`, 400, `{"message":"The webhook's settings couldn't be read.","status":400}`},
	}
	for i, s := range steps {
		if code, body := ask(s.method, s.path, s.body); code != s.code || body != s.want {
			t.Errorf("step %d: %d %s", i, code, body)
		}
	}
	if want := []string{"test http://ha/api/webhook/x"}; len(f.calls) != 1 || f.calls[0] != want[0] {
		t.Errorf("calls %v", f.calls)
	}
	for err, want := range map[error]int{
		supervisor.ErrNoEvents: 404, supervisor.ErrNotAWebhook: 400, fmt.Errorf("private"): 502,
	} {
		f.err = err
		for _, s := range steps[1:4] {
			if code, body := ask(s.method, s.path, s.body); code != want || strings.Contains(body, "private") {
				t.Errorf("%v: %s %s: %d %s", err, s.method, s.path, code, body)
			}
		}
	}
}
