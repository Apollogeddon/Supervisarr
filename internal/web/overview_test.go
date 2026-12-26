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
			Kind: "series", ID: 1, Title: "The Half Show", State: coming, CanStart: true, Download: arr.Download{Size: 200, Left: 50},
			Seasons:  []supervisor.Season{{Number: 1, Episodes: episodes(supervisor.Deleted, ready, coming, supervisor.Unaired)}},
			Grab:     &store.Grab{At: now.Add(-5 * time.Minute), Quality: "Bluray-1080p", Seeders: 40},
			Upcoming: &supervisor.Upcoming{At: now.Add(9 * 24 * time.Hour), Season: 2, Episode: 1},
		},
		{Kind: "movie", ID: 2, Title: "Film", State: ready, Runtime: 112, Quality: "WEBDL-1080p", Arrived: now.Add(-time.Hour)},
		{Kind: "movie", ID: 3, Title: "Stuck", State: looking, Reason: "nothing usable", TurnedDown: "Too big", Since: now.Add(-73 * time.Hour)},
		{Kind: "movie", ID: 4, Title: "New", State: looking, Reason: "nothing usable", Since: now.Add(-time.Hour)},
		{Kind: "movie", ID: 5, Title: "Unknown size", State: coming},
		{Kind: "movie", ID: 6, Title: "Far off", State: supervisor.Unaired, Upcoming: &supervisor.Upcoming{At: now.Add(comingUp + time.Hour)}},
	}}}
	_, body, _ := send(t, f, get("/"))
	for _, want := range []string{
		"about 2 hours to arrive", "Can&#39;t find <a href=\"/title/movie/3\">Stuck</a>", "No good copy has turned up yet. It looks again in the next few minutes.",
		">HS<", `src="/poster/series/1"`, "Season 1, episode 2 is ready", "Film, 1 h 52 min",
		"One more episode, 75% downloaded", "Season 2, episode 1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	// The film arrived later than the show was added.
	if first := strings.Index(body, `src="/poster/movie/2"`); first < 0 || first > strings.Index(body, `src="/poster/series/1"`) {
		t.Error("what just arrived isn't first")
	}
	if strings.Contains(body, "Far off") || strings.Count(body, `action="/search"`) != 1 || strings.Count(body, `<progress`) != 1 {
		t.Error("shows something it should leave out")
	}
	for _, jargon := range []string{"seeder", "WEBDL", "nothing usable", "Too big"} {
		if strings.Contains(body, jargon) {
			t.Errorf("%q on the overview", jargon)
		}
	}
}

func TestQuietOverview(t *testing.T) {
	f := &fakeSource{status: supervisor.Status{Titles: []supervisor.TitleStatus{{Title: "Soon", State: supervisor.Unaired}}}}
	_, body, _ := send(t, f, get("/"))
	if !strings.Contains(body, "Nothing is ready yet") || strings.Count(body, "<h2>") != 1 {
		t.Error("no words for nothing ready, or an empty section")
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
	for range shownStuck + 2 {
		f.status.Titles = append(f.status.Titles, supervisor.TitleStatus{Kind: "movie", Title: "Stuck", State: supervisor.Looking, Reason: "x"})
	}
	_, body, _ := send(t, f, get("/"))
	if n := strings.Count(body, "<img"); n != shownReady || !strings.Contains(body, "See all 15") {
		t.Errorf("%d posters", n)
	}
	if n := strings.Count(body, `action="/search"`); n != shownStuck || !strings.Contains(body, "2 more can't be found") {
		t.Errorf("%d stuck titles", n)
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

func TestSaysAboveTheListThatSomethingIsBroken(t *testing.T) {
	down := func(name string) supervisor.Connection {
		return supervisor.Connection{Name: name, Err: errors.New("refused")}
	}
	way := []supervisor.TitleStatus{{Kind: "movie", ID: 1, Title: "Film", State: supervisor.Coming}}
	for name, tc := range map[string]struct {
		titles []supervisor.TitleStatus
		apps   []supervisor.Connection
		want   string
	}{
		"one app":            {way, []supervisor.Connection{down("Torrent client")}, "The torrent client isn&#39;t answering."},
		"several":            {way, []supervisor.Connection{down("Plex"), down("Radarr")}, "Two apps aren&#39;t working."},
		"none":               {way, []supervisor.Connection{{Name: "Plex"}}, ""},
		"nothing on its way": {nil, []supervisor.Connection{down("Plex")}, ""},
	} {
		_, body, _ := send(t, &fakeSource{status: supervisor.Status{Titles: tc.titles, Connections: tc.apps}}, get("/"))
		line := strings.Index(body, `class="trouble`)
		if (line >= 0) != (tc.want != "") {
			t.Errorf("%s: a line about it: %v", name, line >= 0)
		}
		if tc.want != "" && (!strings.Contains(body, tc.want+` <a href="#needs">`) || !strings.Contains(body, `id="needs"`) || line > strings.Index(body, "<h2>On its way</h2>")) {
			t.Errorf("%s: no %q above the list", name, tc.want)
		}
	}
}

func TestCountsWhatNeedsALook(t *testing.T) {
	stuck := func(n int) (out []supervisor.TitleStatus) {
		for range n {
			out = append(out, supervisor.TitleStatus{Kind: "movie", Title: "Quarry", State: supervisor.Looking, Reason: "x"})
		}
		return append(out, supervisor.TitleStatus{Kind: "movie", Title: "Pell", State: supervisor.Coming})
	}
	down := []supervisor.Connection{{Name: "Plex", Err: errors.New("refused")}, {Name: "Radarr", Err: errors.New("refused")}}
	disk := supervisor.Health{Disks: []supervisor.Disk{{Folders: []string{"/films"}, Free: 1e10, Total: 1e12, Low: true}}}
	for name, tc := range map[string]struct {
		st    supervisor.Status
		want  string
		cards int
	}{
		"apps, a disk and a title": {supervisor.Status{Titles: stuck(1), Connections: down, Health: disk}, "Four things need a look.", 4},
		"apps and a title":         {supervisor.Status{Titles: stuck(1), Connections: down}, "Three things need a look.", 3},
		"a disk and a title":       {supervisor.Status{Titles: stuck(1), Health: disk}, "Two things need a look.", 2},
		"more titles than fit":     {supervisor.Status{Titles: stuck(shownStuck + 3), Health: disk}, "Three things need a look.", 1 + shownStuck},
		"only a title":             {supervisor.Status{Titles: stuck(1)}, "", 1},
	} {
		_, body, _ := send(t, &fakeSource{status: tc.st}, get("/"))
		if n := strings.Count(body, `class="card need"`); n != tc.cards {
			t.Errorf("%s: %d cards, not %d", name, n, tc.cards)
		}
		if strings.Contains(body, `class="trouble"`) != (tc.want != "") || !strings.Contains(body, tc.want) {
			t.Errorf("%s: no line that says %q", name, tc.want)
		}
	}
}
