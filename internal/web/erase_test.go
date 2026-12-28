package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestAsksBeforeItRemovesATitle(t *testing.T) {
	kept := supervisor.TitleStatus{Kind: "movie", ID: 3, Title: "Signal Hill", State: supervisor.Ready, OnDisk: 42_000_000_000}
	for name, c := range map[string]struct {
		details supervisor.Details
		want    string // or "" when it can't be removed
	}{
		"a download": {supervisor.Details{TitleStatus: kept, Kept: true, Streams: true}, "Its files, 42 GB"},
		"a stream":   {supervisor.Details{TitleStatus: kept, Streams: true}, "Its streams, which take little space"},
		"not live":   {supervisor.Details{TitleStatus: func() supervisor.TitleStatus { k := kept; k.NotLive = true; return k }()}, ""},
		"going":      {supervisor.Details{TitleStatus: kept, Removing: true}, ""},
	} {
		_, body, _ := send(t, &fakeSource{details: c.details}, get("/title/movie/3"))
		if strings.Contains(body, `action="/remove"`) != (c.want != "") || !strings.Contains(body, c.want) {
			t.Errorf("%s: got %s", name, body)
		}
		if c.want != "" && (!strings.Contains(body, "Remove Signal Hill?") || !strings.Contains(body, "can&#39;t be undone") && !strings.Contains(body, "can't be undone")) {
			t.Errorf("%s: doesn't say what it does", name)
		}
		if going := strings.Contains(body, "Being removed."); going != (name == "going") || going && strings.Contains(body, `<form method="post" action="/keep"`) {
			t.Errorf("%s: being removed: %t", name, going)
		}
	}
}

func TestRemovesATitle(t *testing.T) {
	ask := func() *http.Request {
		return form("/remove", url.Values{"kind": {"movie"}, "id": {"3"}, "from": {"title"}})
	}
	for name, c := range map[string]struct {
		err   error
		code  int
		to    string
		says  string
		woken int
	}{
		"done":          {nil, http.StatusSeeOther, "/titles?done=erase", "", 1},
		"later":         {supervisor.ErrRemovingLater, http.StatusSeeOther, "/title/movie/3", "", 1},
		"no Plex":       {supervisor.ErrNoPlex, http.StatusBadGateway, "", "Your files are untouched", 0},
		"shared folder": {supervisor.ErrSharedFolder, http.StatusConflict, "", "other things in it", 0},
		"dry run":       {supervisor.ErrDryRun, http.StatusConflict, "", "This is a dry run", 0},
		"gone":          {supervisor.ErrUnknownTitle, http.StatusNotFound, "", "isn&#39;t here any more", 0},
	} {
		f := &fakeSource{refuse: c.err}
		res, body, woken := send(t, f, ask())
		if res.Code != c.code || res.Header().Get("Location") != c.to || !strings.Contains(body, c.says) || woken != c.woken || len(f.calls) != 1 || f.calls[0] != "remove title movie 3" {
			t.Errorf("%s: got %d to %q, woken %d, calls %v: %s", name, res.Code, res.Header().Get("Location"), woken, f.calls, body)
		}
	}
	f := &fakeSource{decisions: []store.Decision{{Action: "remove old", Title: "Low Tide"}, {Action: "delete", Title: "Low Tide", DryRun: true}, {Action: "delete", Title: "Signal Hill"}}}
	if _, body, _ := send(t, f, get("/titles?done=erase")); !strings.Contains(body, "Removed Signal Hill.") {
		t.Errorf("doesn't say so: %s", body)
	}
	if _, body, _ := send(t, &fakeSource{}, get("/titles?done=erase")); !strings.Contains(body, "Removed.") {
		t.Errorf("doesn't say so: %s", body)
	}
}

func TestTakesARequestBack(t *testing.T) {
	try := func(s *seerr, path, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodDelete, "/api/v1"+path, nil)
		r.Header.Set("X-Api-Key", key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	for _, c := range []struct {
		path, key string
		err       error
		code      int
		call      string
	}{
		{"/request/20", "k", nil, http.StatusNoContent, "unrequest movie 10"},
		{"/request/401", "k", nil, http.StatusNoContent, "unrequest series 200"},
		{"/media/20", "k", nil, http.StatusNoContent, "unrequest movie 10"},
		{"/request/20", "wrong", nil, http.StatusForbidden, ""},
		{"/request/0", "k", nil, http.StatusNotFound, ""},
		{"/request/-4", "k", nil, http.StatusNotFound, ""},
		{"/media/x", "k", nil, http.StatusNotFound, ""},
		{"/request/20", "k", supervisor.ErrDryRun, http.StatusConflict, "unrequest movie 10"},
		{"/request/20", "k", supervisor.ErrNotLive, http.StatusConflict, "unrequest movie 10"},
		{"/request/20", "k", supervisor.ErrUnknownTitle, http.StatusNotFound, "unrequest movie 10"},
		{"/request/20", "k", http.ErrHandlerTimeout, http.StatusBadGateway, "unrequest movie 10"},
	} {
		s := newSeerr(t)
		s.refuse = c.err
		w := try(s, c.path, c.key)
		if w.Code != c.code || strings.Join(s.calls, ",") != c.call || c.code == http.StatusNoContent && w.Body.Len() > 0 {
			t.Errorf("%s with %v: got %d %s, calls %v", c.path, c.err, w.Code, w.Body, s.calls)
		}
	}
}
