package web

import (
	"bytes"
	"errors"
	"image/gif"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestOverview(t *testing.T) {
	now := time.Now()
	const ready, coming, looking = supervisor.Ready, supervisor.Coming, supervisor.Looking
	f := &fakeSource{status: supervisor.Status{Usual: 90 * time.Minute, Titles: []supervisor.TitleStatus{
		{
			Kind: "series", ID: 1, Title: "The Half Show", State: coming, Download: arr.Download{Size: 200, Left: 50},
			Seasons:  []supervisor.Season{{Number: 1, Episodes: episodes(supervisor.Deleted, ready, coming, supervisor.Unaired)}},
			Grab:     &store.Grab{At: now.Add(-5 * time.Minute), Quality: "Bluray-1080p", Seeders: 40},
			Upcoming: &supervisor.Upcoming{At: now.Add(9 * 24 * time.Hour), Season: 2, Episode: 1},
		},
		{Kind: "movie", ID: 2, Title: "Film", State: ready, Runtime: 112, Quality: "WEBDL-1080p"},
		{Kind: "movie", ID: 3, Title: "Stuck", State: looking, Reason: "nothing usable", TurnedDown: "Too big", Since: now.Add(-73 * time.Hour)},
		{Kind: "movie", ID: 4, Title: "New", State: looking, Reason: "nothing usable", Since: now.Add(-time.Hour)},
		{Kind: "movie", ID: 5, Title: "Unknown size", State: coming},
		{Kind: "movie", ID: 6, Title: "Far off", State: supervisor.Unaired, Upcoming: &supervisor.Upcoming{At: now.Add(comingUp + time.Hour)}},
	}}}
	_, body, _ := send(t, f, get("/"))
	for _, want := range []string{
		`>2</p><p class="status-note">1 show, 1 film`, "Sent 5 minutes ago", "Longest wait is 3 days", "1 h 30 min",
		"Not found in 3 days", "Last search: nothing usable. Most common problem: Too big.",
		">HS<", `src="/poster/series/1"`, "1 of 2 episodes ready", "Film, 1 h 52 min", "WEBDL-1080p",
		"1 episode, 75%", "Bluray-1080p · 40 seeders", "Season 2, episode 1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, "Far off") || strings.Count(body, `action="/search"`) != 1 || strings.Count(body, "%</span>") != 1 {
		t.Error("shows something it should leave out")
	}
}

func TestQuietOverview(t *testing.T) {
	f := &fakeSource{status: supervisor.Status{Titles: []supervisor.TitleStatus{{Title: "Soon", State: supervisor.Unaired}}}}
	_, body, _ := send(t, f, get("/"))
	for _, want := range []string{"Nothing yet", "Nothing right now", "All found or still new", "Nothing timed yet"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, "<h2>") {
		t.Error("an empty card")
	}
	if _, body, _ := send(t, &fakeSource{}, get("/")); !strings.Contains(body, "No titles yet") {
		t.Error("no words for an empty watchlist")
	}
}

func TestOverviewShowsTheNewestThatFit(t *testing.T) {
	f := &fakeSource{}
	for range shownReady + 3 {
		f.status.Titles = append(f.status.Titles, supervisor.TitleStatus{Kind: "movie", Title: "Film", State: supervisor.Ready})
	}
	_, body, _ := send(t, f, get("/"))
	if n := strings.Count(body, "<img"); n != shownReady || !strings.Contains(body, "Newest 12 of 15 titles") {
		t.Errorf("%d posters", n)
	}
}

func TestButtonsGoBackToTheirPage(t *testing.T) {
	for from, want := range map[string]string{"": "/?done=search", "titles": "/titles?done=search", "title": "/title/movie/1?done=search", "//elsewhere": "/?done=search"} {
		r := form("/search", map[string][]string{"kind": {"movie"}, "id": {"1"}, "from": {from}})
		if res, _, _ := send(t, &fakeSource{}, r); res.Header().Get("Location") != want {
			t.Errorf("from %q: went to %q", from, res.Header().Get("Location"))
		}
	}
}

func TestPosters(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n")
	f := &fakeSource{poster: png}
	res, body, _ := send(t, f, get("/poster/movie/3"))
	if body != string(png) || res.Header().Get("Content-Type") != "image/png" || f.calls[0] != "poster movie 3" || !strings.HasPrefix(res.Header().Get("Cache-Control"), "private") {
		t.Errorf("%v %v", f.calls, res.Header())
	}
	for name, f := range map[string]*fakeSource{"missing": {err: errors.New("none")}, "a page": {poster: []byte("<script>x</script>")}} {
		res, body, _ := send(t, f, get("/poster/movie/3"))
		if _, err := gif.Decode(bytes.NewBufferString(body)); err != nil || res.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %v %v", name, err, res.Header())
		}
	}
	if res, _, _ := send(t, f, get("/poster/movie/x")); res.Code != http.StatusNotFound {
		t.Errorf("status %d without an ID", res.Code)
	}
}

func TestDaysAndSpans(t *testing.T) {
	now := time.Date(2026, 6, 1, 22, 0, 0, 0, time.FixedZone("", 10*3600)) // a Monday
	for after, want := range map[time.Duration]string{
		time.Hour: "Today", 3 * time.Hour: "Tomorrow", 30 * time.Hour: "Wednesday", 7 * 24 * time.Hour: "8 June",
	} {
		if got := day(now.Add(after).UTC(), now); got != want {
			t.Errorf("after %s: %s, not %s", after, got, want)
		}
	}
	for d, want := range map[time.Duration]string{10 * time.Second: "1 min", 2 * time.Hour: "2 h", 72 * time.Hour: "3 days"} {
		if got := short(d); got != want {
			t.Errorf("%s: %s, not %s", d, got, want)
		}
	}
	for title, want := range map[string]string{"The Quiet Coast": "QC", "x": "X", "": "", "¡Olé!": "", "2 Fast": "2F"} {
		if got := initials(title); got != want {
			t.Errorf("%q: %q, not %q", title, got, want)
		}
	}
}
