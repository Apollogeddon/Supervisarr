package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const password = "correct horse battery"

type fakeSource struct {
	status supervisor.Status
	err    error
	calls  []string
}

func (f *fakeSource) Status(context.Context) (supervisor.Status, error) { return f.status, f.err }

func (f *fakeSource) SearchNow(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("search %s %d", kind, id))
	return f.err
}

func (f *fakeSource) GetAgain(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("again %s %d", kind, id))
	return f.err
}

func send(t *testing.T, f *fakeSource, r *http.Request) (res *httptest.ResponseRecorder, body string, woken int) {
	t.Helper()
	res = httptest.NewRecorder()
	New(f, password, slog.New(slog.DiscardHandler), func() { woken++ }).ServeHTTP(res, r)
	return res, res.Body.String(), woken
}

func get(path string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.SetBasicAuth("me", password)
	return r
}

func post(path, kind, id string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(url.Values{"kind": {kind}, "id": {id}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.SetBasicAuth("me", password)
	return r
}

func TestAsksForThePassword(t *testing.T) {
	for _, given := range []string{"", "wrong", password + "x"} {
		for _, path := range []string{"/", "/style.css", "/search", "/again"} {
			f := &fakeSource{}
			r := post(path, "movie", "1")
			r.SetBasicAuth("me", given)
			res, _, woken := send(t, f, r)
			if res.Code != http.StatusUnauthorized || len(f.calls) > 0 || woken > 0 {
				t.Errorf("%q on %s: status %d, calls %v", given, path, res.Code, f.calls)
			}
		}
	}
}

func TestButtons(t *testing.T) {
	for path, call := range map[string]string{"/search": "search series 4", "/again": "again series 4"} {
		f := &fakeSource{}
		res, _, woken := send(t, f, post(path, "series", "4"))
		if res.Code != http.StatusSeeOther || len(f.calls) != 1 || f.calls[0] != call || woken != 1 {
			t.Errorf("%s: status %d, calls %v, woken %d", path, res.Code, f.calls, woken)
		}
	}
}

func TestRefusedButtons(t *testing.T) {
	foreign := post("/again", "movie", "1")
	foreign.Header.Set("Sec-Fetch-Site", "cross-site")
	for name, tt := range map[string]struct {
		r    *http.Request
		err  error
		want int
	}{
		"another site":  {foreign, nil, http.StatusForbidden},
		"no ID":         {post("/search", "movie", "x"), nil, http.StatusBadRequest},
		"unknown title": {post("/search", "movie", "1"), supervisor.ErrUnknownTitle, http.StatusNotFound},
		"app down":      {post("/search", "movie", "1"), errors.New("private detail"), http.StatusBadGateway},
		"wrong method":  {get("/search"), nil, http.StatusMethodNotAllowed},
	} {
		res, body, woken := send(t, &fakeSource{err: tt.err}, tt.r)
		if res.Code != tt.want || woken != 0 || strings.Contains(body, "private") {
			t.Errorf("%s: status %d, woken %d, body %q", name, res.Code, woken, body)
		}
	}
}

func TestPage(t *testing.T) {
	now := time.Now()
	f := &fakeSource{status: supervisor.Status{
		DryRun: true,
		Last:   supervisor.LastPass{At: now.Add(-3 * time.Minute), Full: true, Err: errors.New("plex is down")},
		Titles: []supervisor.TitleStatus{
			{Kind: "movie", ID: 1, Title: "<script>alert(1)</script>", State: supervisor.Looking, Reason: "no usable release among 3 found", Next: now.Add(5*time.Hour + time.Minute)},
			{Kind: "series", ID: 2, Title: "A show", State: supervisor.Ready, Seasons: []supervisor.Season{
				{Number: 1, Episodes: []supervisor.State{supervisor.Ready, supervisor.Deleted}}, {Number: 2, Episodes: []supervisor.State{supervisor.Later}},
			}},
			{Kind: "movie", ID: 3, Title: "Gone", State: supervisor.Deleted},
		},
		Decisions: []store.Decision{
			{At: now.Add(-50 * time.Hour), Action: "add movie", Title: "Old", Reason: "why"},
			{At: now, DryRun: true, Action: "grab", Title: "New"},
			{At: now, Action: "other", Title: "Odd"},
		},
		Problems: []error{errors.New("sonarr: gone")},
	}}
	res, body, _ := send(t, f, get("/?done=again"))
	if res.Code != http.StatusOK || !strings.Contains(res.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("status %d, headers %v", res.Code, res.Header())
	}
	for _, want := range []string{
		"dry run", "3 minutes ago, didn&#39;t finish: plex is down", "too little free space", "sonarr: gone", "Getting it again",
		"&lt;script&gt;", "Last search: no usable release among 3 found. Searches again in 5 hours.",
		"Episodes: 1 ready, 1 for later, 1 deleted", "Get deleted episodes again", ">Get again<",
		"Added Old", "2 days ago", "Would fetch New", "other: Odd",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Error("a title was not escaped")
	}
	if n := strings.Count(body, `action="/search"`); n != 1 {
		t.Errorf("%d search buttons", n)
	}
}

func TestEmptyAndFailedPages(t *testing.T) {
	if _, body, _ := send(t, &fakeSource{}, get("/")); !strings.Contains(body, "No titles yet") || !strings.Contains(body, "still running") {
		t.Errorf("empty page: %s", body)
	}
	if res, body, _ := send(t, &fakeSource{err: errors.New("private")}, get("/")); res.Code != http.StatusInternalServerError || strings.Contains(body, "private") {
		t.Errorf("failed page: %d %s", res.Code, body)
	}
}
