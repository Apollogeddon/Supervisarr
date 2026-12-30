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

func TestAsksWhatToRemove(t *testing.T) {
	film := supervisor.TitleStatus{Kind: "movie", ID: 3, Title: "Signal Hill", State: supervisor.Ready, OnDisk: 42_000_000_000}
	none := film
	none.State, none.OnDisk = supervisor.Deleted, 0
	listed, notLive := none, film
	listed.Listing, notLive.NotLive = supervisor.OnList, true
	for name, c := range map[string]struct {
		details supervisor.Details
		want    []string // or none when nothing can be removed
	}{
		"a download":   {supervisor.Details{TitleStatus: film, Kept: true, Streams: true}, []string{`action="/files"`, "Remove files of Signal Hill?", "<small>42 GB</small>"}},
		"a stream":     {supervisor.Details{TitleStatus: film, Streams: true}, []string{`action="/files"`, "Streamed, so it takes little space"}},
		"it leaves":    {supervisor.Details{TitleStatus: film, Kept: true, Leaves: true}, []string{`data-leaves="Radarr"`}},
		"no files":     {supervisor.Details{TitleStatus: none, Kept: true}, []string{`action="/remove"`, "Remove Signal Hill?", "It leaves Radarr. This can't be undone."}},
		"only on list": {supervisor.Details{TitleStatus: listed, Kept: true}, nil},
		"not live":     {supervisor.Details{TitleStatus: notLive}, nil},
		"going":        {supervisor.Details{TitleStatus: film, Removing: true}, nil},
	} {
		_, body, _ := send(t, &fakeSource{details: c.details}, get("/title/movie/3"))
		wants(t, name, body, c.want...)
		if len(c.want) == 0 && (strings.Contains(body, `action="/remove"`) || strings.Contains(body, `action="/files"`)) {
			t.Errorf("%s: can be removed", name)
		}
		if strings.Contains(body, `name="all" value="yes" checked`) {
			t.Errorf("%s: ticked already", name)
		}
		if going := strings.Contains(body, "Being removed."); going != (name == "going") || going && strings.Contains(body, `action="/watchlist/`) {
			t.Errorf("%s: being removed: %t", name, going)
		}
	}
}

func TestAsksWhichSeasonsToRemove(t *testing.T) {
	d := supervisor.Details{Kept: true, Specials: supervisor.Specials{Files: 2, Size: 1e9}, TitleStatus: supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Ready, OnDisk: 31e9,
		Seasons: []supervisor.Season{
			// The first two share a file.
			{Number: 1, Episodes: []supervisor.Episode{
				{ID: 11, Number: 1, State: supervisor.Ready, File: 5, Size: 10e9, From: "abcdef"}, {ID: 12, Number: 2, State: supervisor.Ready, File: 5, Size: 10e9, From: "abcdef"},
				{ID: 13, Number: 3, State: supervisor.Skipped},
			}},
			{Number: 2, Episodes: []supervisor.Episode{{ID: 21, Number: 1, State: supervisor.Ready, File: 6, Size: 20e9, Seen: true}}},
			{Number: 3, Episodes: []supervisor.Episode{{ID: 31, Number: 1, State: supervisor.Unaired}}},
		}}}
	_, body, _ := send(t, &fakeSource{details: d}, get("/title/series/4"))
	wants(t, "the page", body, "three episodes and two specials, 31 GB", `name="season" value="1"><span>Season 01<small>two episodes, 10 GB`, `name="season" value="2"><span>Season 02<small>one episode, 20 GB`,
		`data-id="11" data-season="1" data-file="5" data-bytes="10000000000" data-share="1"`, `data-id="13" data-season="1">`, `data-id="21" data-season="2" data-file="6" data-bytes="20000000000" data-seen`, "data-specials hidden")
	if strings.Contains(body, `name="season" value="3"`) || strings.Contains(body, `data-id="31"`) || strings.Contains(body, "abcdef") {
		t.Error("offers what isn't there, or gives away the download")
	}
}

func TestRemovesFiles(t *testing.T) {
	for name, c := range map[string]struct {
		in   url.Values
		gone bool
		err  error
		code int
		to   string // or what the page says
		call string
	}{
		"all":       {url.Values{"all": {"yes"}}, false, nil, 303, "/title/series/4?done=files", "{All:true Seasons:[] Episodes:[]}"},
		"it leaves": {url.Values{"all": {"yes"}}, true, nil, 303, "/titles?done=erase", "{All:true Seasons:[] Episodes:[]}"},
		"seasons":   {url.Values{"season": {"1", "3"}}, false, nil, 303, "/title/series/4?done=files", "{All:false Seasons:[1 3] Episodes:[]}"},
		"episodes":  {url.Values{"episodes": {"11,12"}, "all": {""}}, false, nil, 303, "/title/series/4?done=files", "{All:false Seasons:[] Episodes:[11 12]}"},
		"nonsense":  {url.Values{"season": {"x"}}, false, nil, 409, "no such season", ""},
		"specials":  {url.Values{"season": {"0"}}, false, nil, 409, "no such season", ""},
		"nothing":   {url.Values{}, false, supervisor.ErrNothingHere, 409, "Nothing was removed", "{All:false Seasons:[] Episodes:[]}"},
		"half":      {url.Values{"season": {"1"}}, false, supervisor.ErrHalfFile, 409, "more episodes in it", "{All:false Seasons:[1] Episodes:[]}"},
		"keeping":   {url.Values{"season": {"1"}}, false, supervisor.ErrKeeping, 409, "on its way to being kept", "{All:false Seasons:[1] Episodes:[]}"},
		"swapping":  {url.Values{"season": {"1"}}, false, supervisor.ErrSwapping, 409, "Stop the swap first", "{All:false Seasons:[1] Episodes:[]}"},
		"some left": {url.Values{"season": {"1"}}, false, supervisor.ErrSomeLeft, 502, "The rest are gone", "{All:false Seasons:[1] Episodes:[]}"},
		"dry run":   {url.Values{"season": {"1"}}, false, supervisor.ErrDryRun, 409, "Nothing was removed.", "{All:false Seasons:[1] Episodes:[]}"},
	} {
		c.in.Set("kind", "series")
		c.in.Set("id", "4")
		c.in.Set("from", "title")
		f := &fakeSource{refuse: c.err, gone: c.gone}
		res, body, _ := send(t, f, form("/files", c.in))
		call := strings.TrimPrefix(strings.Join(f.calls, "; "), "remove files series 4 ")
		if res.Code != c.code || call != c.call || c.code == 303 && res.Header().Get("Location") != c.to || c.code != 303 && !strings.Contains(body, c.to) {
			t.Errorf("%s: got %d to %q, call %s: %s", name, res.Code, res.Header().Get("Location"), call, body)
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
