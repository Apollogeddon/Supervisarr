package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestSaysWhatASwapWentWithout(t *testing.T) {
	t.Parallel()
	with := func(o supervisor.Offered) supervisor.Offered {
		o.Paused = &supervisor.Paused{Without: []string{"Example One & Co (Prowlarr)"}, Names: []string{"Example One & Co"}}
		return o
	}
	none := with(aFilm())
	none.Choices, none.TurnedDown = nil, nil
	const notice, from = "<b>Example One &amp; Co is paused</b><small>It may have better copies. Try again later.</small>", `data-paused="/paused/movie?without=Example&#43;One&#43;%26&#43;Co&#43;%28Prowlarr%29"`
	_, film, _ := send(t, &fakeSource{offered: with(aFilm())}, get("/swap/movie/2"))
	wants(t, "film", film, notice, from, `value="r-1"`)
	_, empty, _ := send(t, &fakeSource{offered: none}, get("/swap/movie/2"))
	wants(t, "nothing found", empty, notice, "No other copy right now")
	_, without, _ := send(t, &fakeSource{offered: aFilm()}, get("/swap/movie/2"))
	if strings.Contains(without, "data-paused") {
		t.Error("with all of them: it says that an indexer is paused")
	}
	looking := with(aFilm())
	looking.Searching = true
	_, still, _ := send(t, &fakeSource{offered: looking}, get("/swap/movie/2"))
	if strings.Contains(still, "data-paused") {
		t.Error("still searching: it says that an indexer is paused")
	}
}

func TestSaysWhetherAnIndexerIsBack(t *testing.T) {
	t.Parallel()
	f := &fakeSource{still: supervisor.Paused{Without: []string{"A", "B"}, Names: []string{"A", "B"}, Back: true}}
	_, back, _ := send(t, f, get("/paused/series?without=A&without=B"))
	wants(t, "back", back, "<b>2 indexers are back</b><small>Refresh to see their copies.</small>", "data-again>Refresh</button>")
	if f.asked != "series A,B" {
		t.Errorf("asked about %q", f.asked)
	}
	for _, path := range []string{"/paused/series", "/paused/book?without=A"} {
		if res, _, _ := send(t, f, get(path)); res.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, res.Code)
		}
	}
}

func TestSaysWhenToTryAgain(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 2, 22, 19, 30, 0, time.UTC)
	h := &handler{now: func() time.Time { return now }}
	for want, at := range map[string]time.Time{
		"later":                   {},
		"after 10:40 pm":          now.Add(20*time.Minute + time.Second),
		"after 10:20 pm":          now.Add(30 * time.Second).UTC(),
		"after 1:20 am on Sunday": now.Add(3 * time.Hour),
	} {
		if got := h.after(at); got != want {
			t.Errorf("%s: %q, want %q", at, got, want)
		}
	}
}
