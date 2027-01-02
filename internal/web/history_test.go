package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func someHistory() []supervisor.Viewed {
	day := func(month time.Month, d int) time.Time { return time.Date(2026, month, d, 12, 0, 0, 0, time.UTC) }
	return []supervisor.Viewed{
		{Kind: "series", ID: "s1", App: 4, Title: "The Low Tide", Year: 2022, Genre: "Drama", Score: 8.1, Seen: 5, Of: 16, CanUndo: true, At: day(time.December, 9)},
		{Kind: "movie", ID: "f1", Title: "Far Shore", Year: 2021, Genre: "Comedy", Score: 6.4, Gone: true, At: day(time.December, 2)},
		{Kind: "series", ID: "s2", Title: "Harbour Lights", Genre: "Drama", Seen: 8, Of: 8, Ticked: true, CanUndo: true, At: day(time.May, 1)},
		{Kind: "movie", ID: "f2", Title: "Ninefold <Bridge>", Year: 2020, Ticked: true, CanUndo: true},
	}
}

func listedInOrder(t *testing.T, body string, all ...string) {
	t.Helper()
	for _, x := range all {
		i := strings.Index(body, x)
		if i < 0 {
			t.Fatalf("no %q after the ones before it", x)
		}
		body = body[i+len(x):]
	}
}

func TestShowsTheWatchHistory(t *testing.T) {
	f := &fakeSource{forYou: suggestions(), viewed: someHistory()}
	page := func(path string) string {
		t.Helper()
		res, body, _ := send(t, f, get(path))
		if res.Code != http.StatusOK {
			t.Fatalf("%s: status %d", path, res.Code)
		}
		return body
	}
	has(t, page("/for-you"), true, `href="/for-you/history"`)
	body := page("/for-you/history")
	listedInOrder(t, body, `All <span>4`, `Shows <span>2`, `Films <span>2`, `Watched <span class="count">4`, "Last watched", "<h3>December 2026", "The Low Tide", "Played 9 Dec", "5 of 16 episodes",
		"Far Shore", "Not in library", "<h3>May 2026", "Harbour Lights", "Marked 1 May", "<h3>No date", "Ninefold &lt;Bridge&gt;", "Marked</p>")
	has(t, body, true, `href="/title/series/4"`, `data-sees="/for-you/history/parts/s1`, `data-asks="Unwatch Ninefold &lt;Bridge&gt;?"`, `src="/for-you/history/poster/movie/f1"`)
	has(t, body, false, `data-asks="Unwatch Far Shore?"`, "data-more", `class="rated"`, "8 of 8", `aria-label="Unwatch: Far Shore"`)

	listedInOrder(t, page("/for-you/history?sort=name"), "Far Shore", "Played 2 Dec 2026", "Harbour Lights", "The Low Tide", "Ninefold")
	listedInOrder(t, page("/for-you/history?sort=genre"), "<h3>Comedy", "Far Shore", "<h3>Drama", "Harbour Lights", "The Low Tide", "<h3>No genre", "Ninefold")
	listedInOrder(t, page("/for-you/history?sort=score&kind=series"), "The Low Tide", "Harbour Lights")
	has(t, page("/for-you/history?sort=score"), true, "Score </span>8.1", "Score </span>6.4")
	body = page("/for-you/history?find=LIGHTS&kind=series&sort=name")
	has(t, body, true, "Harbour Lights", `name="kind" value="series"`, `name="sort" value="name"`, "/for-you/history?find=LIGHTS&amp;kind=movie&amp;sort=name")
	has(t, body, false, "Far Shore", "The Low Tide")
	has(t, page("/for-you/history?find=nothing"), true, "No titles match.")
	has(t, page("/for-you/history?sort=bogus&kind=bogus&page=-2"), true, "The Low Tide", "Ninefold")
	has(t, page("/for-you/history?done=unwatched"), true, "No longer watched.")

	f.viewed = nil
	has(t, page("/for-you/history"), true, "Nothing watched yet.")
	f.err = errors.New("private")
	if res, body, _ := send(t, f, get("/for-you/history")); res.Code != http.StatusBadGateway || strings.Contains(body, "private") {
		t.Errorf("status %d", res.Code)
	}
}

func TestShowsMoreOfTheWatchHistory(t *testing.T) {
	f := &fakeSource{forYou: suggestions()}
	for i := range gridTitles + 5 {
		f.viewed = append(f.viewed, supervisor.Viewed{Kind: "movie", ID: fmt.Sprint("f", i), Title: fmt.Sprintf("Film %02d", i), At: time.Date(2026, time.May, 20, 0, 0, -i, 0, time.UTC)})
	}
	_, body, _ := send(t, f, get("/for-you/history?kind=movie"))
	has(t, body, true, `Watched <span class="count">65`, "Film 59", `data-more href="/for-you/history?kind=movie&amp;page=2"`)
	has(t, body, false, "Film 60")
	_, body, _ = send(t, f, get("/for-you/history?kind=movie&page=2"))
	has(t, body, true, "Film 64")
	has(t, body, false, "data-more")
}

func TestAsksHowMuchToUnwatch(t *testing.T) {
	f := &fakeSource{forYou: suggestions(), viewed: someHistory(), parts: []supervisor.Part{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}, {Season: 2, Episode: 1}}}
	_, body, _ := send(t, f, get("/for-you/history/parts/s1?view=kind%3Dseries"))
	has(t, body, true, `class="sees"`, "<small>5 episodes</small>", `<option value="2">Season 02`, `<option value="1/2">S01 E02`, `name="view" value="kind=series"`, `name="id" value="s1"`)
	f.parts = nil
	_, body, _ = send(t, f, get("/for-you/history/parts/s1"))
	has(t, body, true, `type="hidden" name="part" value="all"`)
	f.err = errors.New("private")
	if res, body, _ := send(t, f, get("/for-you/history/parts/s1")); res.Code != http.StatusBadGateway || strings.Contains(body, "private") {
		t.Errorf("status %d", res.Code)
	}
}

func TestUnwatchesFromTheHistory(t *testing.T) {
	for name, tc := range map[string]struct {
		form   url.Values
		err    error
		asked  string
		status int
		to     string
	}{
		"all":          {url.Values{"part": {"all"}}, nil, "series/s1 0/0", 303, "/for-you/history?done=unwatched"},
		"a season":     {url.Values{"part": {"season"}, "season": {"2"}, "view": {"sort=name&page=2"}}, nil, "series/s1 2/0", 303, "/for-you/history?done=unwatched&page=2&sort=name"},
		"from one on":  {url.Values{"part": {"along"}, "episode": {"2/7"}}, nil, "series/s1 2/7", 303, "/for-you/history?done=unwatched"},
		"elsewhere":    {url.Values{"part": {"all"}, "view": {"https://elsewhere.example/"}}, nil, "series/s1 0/0", 303, "/for-you/history?done=unwatched"},
		"a dry run":    {url.Values{"part": {"all"}}, supervisor.ErrDryRun, "series/s1 0/0", 303, "/for-you/history?done=dry"},
		"not live":     {url.Values{"part": {"all"}}, supervisor.ErrNotLive, "series/s1 0/0", 409, ""},
		"gone":         {url.Values{"part": {"all"}}, supervisor.ErrUnknownTitle, "series/s1 0/0", 404, ""},
		"no season":    {url.Values{"part": {"all"}}, supervisor.ErrNoSeason, "series/s1 0/0", 409, ""},
		"Plex is down": {url.Values{"part": {"all"}}, errors.New("private"), "series/s1 0/0", 502, ""},
		"no part":      {url.Values{}, nil, "", 400, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeSource{forYou: suggestions(), err: tc.err}
			tc.form.Set("kind", "series")
			tc.form.Set("id", "s1")
			res, body, woken := send(t, f, form("/for-you/history", tc.form))
			if res.Code != tc.status || res.Header().Get("Location") != tc.to || f.asked != tc.asked || strings.Contains(body, "private") {
				t.Errorf("status %d, location %q, asked %q", res.Code, res.Header().Get("Location"), f.asked)
			}
			if want := tc.status == 303 && tc.err == nil; (woken == 1) != want {
				t.Errorf("woken %d times", woken)
			}
		})
	}
}

func TestPostersOfTheWatchHistory(t *testing.T) {
	f := &fakeSource{forYou: suggestions()}
	res, _, _ := send(t, f, get("/for-you/history/poster/movie/name%20far%20shore%202020"))
	if res.Header().Get("Content-Type") != "image/png" || f.asked != "movie/name far shore 2020" {
		t.Errorf("asked for %q", f.asked)
	}
}
