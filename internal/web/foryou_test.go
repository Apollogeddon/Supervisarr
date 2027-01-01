package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func suggestions() *supervisor.ForYou {
	return &supervisor.ForYou{At: time.Now().Add(-3 * time.Hour), Rows: []feed.Row{{Heading: "Films for you", Picks: []feed.Pick{
		{Title: feed.Title{Key: feed.Key{Kind: "movie", ID: "abc"}, Name: "Haze <1>", Year: 1995}, Reason: "From Michael Marsh"},
		{Title: feed.Title{Key: feed.Key{Kind: "series", ID: "def"}, Name: "Dusk"}, Reason: "Popular right now"},
	}}}}
}

func TestForYouPage(t *testing.T) {
	failed := suggestions()
	failed.Err = errors.New("plex: 503")
	failed.DryRun = true
	for name, tc := range map[string]struct {
		feed *supervisor.ForYou
		want []string
		not  string
	}{
		"rows": {
			suggestions(),
			[]string{"Films for you", "Haze &lt;1&gt;", "Film from 1995", "From Michael Marsh", ">Show<", "/for-you/poster/movie/abc", "Updated 3 hours ago", `value="add"`, `formaction="/seen"`, `data-sees="/for-you/watched/series/def"`, `value="no"`},
			"This is a dry run",
		},
		"the first is being made":   {&supervisor.ForYou{}, []string{"first suggestions are being made"}, "Updated"},
		"nothing to suggest":        {&supervisor.ForYou{At: time.Now()}, []string{"Nothing to suggest"}, "being made"},
		"the last good one is kept": {failed, []string{"plex: 503", "Haze", "This is a dry run"}, "Nothing to suggest"},
	} {
		t.Run(name, func(t *testing.T) {
			res, body, _ := send(t, &fakeSource{forYou: tc.feed}, get("/for-you"))
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Errorf("no %q on the page", want)
				}
			}
			if res.Code != http.StatusOK || strings.Contains(body, tc.not) {
				t.Errorf("status %d, or the page says %q", res.Code, tc.not)
			}
		})
	}
}

// The button says the same as the one in a search, and what the icons mean comes before them.
func TestForYouButtons(t *testing.T) {
	for streams, word := range map[bool]string{true: "Stream", false: "Add it"} {
		feed := suggestions()
		feed.Streams = streams
		_, body, _ := send(t, &fakeSource{forYou: feed}, get("/for-you"))
		for _, want := range []string{`aria-label="` + word + `: Dusk"`, ">" + word + "</button>", word + ": puts it on your Plex watchlist", `href="#after-row-0"`, `id="after-row-0"`} {
			if !strings.Contains(body, want) {
				t.Errorf("no %q on the page", want)
			}
		}
		if strings.Index(body, `class="legend"`) > strings.Index(body, `class="shelf"`) {
			t.Error("explains the icons after the rows")
		}
	}
	if _, body, _ := send(t, &fakeSource{forYou: &supervisor.ForYou{}}, get("/for-you")); strings.Contains(body, `class="legend"`) {
		t.Error("explains icons that aren't there")
	}
}

// A long row has a page of its own, and everything on that leads back to it.
func TestAllOfARow(t *testing.T) {
	f := suggestions()
	for i := range rowTitles {
		f.Rows[0].Picks = append(f.Rows[0].Picks, feed.Pick{Title: feed.Title{Key: feed.Key{Kind: "movie", ID: fmt.Sprint("m", i)}, Name: fmt.Sprint("Film ", i)}})
	}
	f.Rows = append([]feed.Row{{Heading: "Shows for you", Picks: f.Rows[0].Picks[1:2]}}, f.Rows...)
	page := func(query string) string {
		_, body, _ := send(t, &fakeSource{forYou: f}, get("/for-you"+query))
		return body
	}
	body := page("")
	wants(t, "the page", body, `href="/for-you?row=Films&#43;for&#43;you">See all 22<`, "Film 17<")
	if strings.Contains(body, "Film 18<") || strings.Count(body, "See all") != 1 || strings.Contains(body, `class="back"`) {
		t.Error("a row is too long, or a short one has a page too")
	}
	body = page("?row=Films+for+you")
	wants(t, "all of it", body, `Films for you <span class="count">22</span>`, "Film 18<", "Film 19<", `<p class="back"><a href="/for-you#row-1">`, `name="row" value="Films for you"`,
		`href="/for-you/movie/abc?row=Films&#43;for&#43;you"`, `data-sees="/for-you/watched/series/def?row=Films&#43;for&#43;you"`)
	if strings.Contains(body, "Shows for you") || strings.Contains(body, "See all") {
		t.Error("has the other rows too")
	}
	wants(t, "a row that's gone", page("?row=Gone"), "Shows for you", "Films for you")
	f.Genre, f.Genres = "Crime", []string{"Comedy", "Crime"}
	wants(t, "of a genre", page("?genre=crime&row=Films+for+you"), `<a href="/for-you?genre=crime#row-1">`, `name="genre" value="crime"`, `href="/for-you?genre=comedy"`, `href="/for-you/movie/abc?genre=crime&amp;row=Films&#43;for&#43;you"`)
}

func TestForYouIsHiddenWhenOff(t *testing.T) {
	for on, f := range map[bool]*fakeSource{false: {}, true: {forYou: suggestions()}} {
		_, body, _ := send(t, f, get("/logs"))
		if strings.Contains(body, `href="/for-you"`) != on {
			t.Errorf("on is %v, and the menu says otherwise", on)
		}
		res, _, _ := send(t, f, get("/for-you"))
		if (res.Code == http.StatusOK) != on {
			t.Errorf("on is %v, and the page answers %d", on, res.Code)
		}
	}
}

func TestAnswersToSuggestions(t *testing.T) {
	for name, tc := range map[string]struct {
		answer string
		refuse error
		call   string
		status int
		to     string
		woken  int
	}{
		"add":            {"add", nil, "add movie abc", 303, "/for-you?done=add", 1},
		"add in dry run": {"add", supervisor.ErrDryRun, "add movie abc", 303, "/for-you?done=dry", 0},
		"not live":       {"add", supervisor.ErrNotLive, "add movie abc", 409, "", 0},
		"plex is down":   {"add", errors.New("down"), "add movie abc", 502, "", 0},
		"gone":           {"no", supervisor.ErrUnknownTitle, "not interested movie abc", 404, "", 0},
		"no":             {"no", nil, "not interested movie abc", 303, "/for-you?done=no", 0},
		"nonsense":       {"burn", nil, "", 400, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeSource{forYou: suggestions(), refuse: tc.refuse}
			res, _, woken := send(t, f, form("/for-you", url.Values{"kind": {"movie"}, "id": {"abc"}, "answer": {tc.answer}}))
			if res.Code != tc.status || res.Header().Get("Location") != tc.to || woken != tc.woken || strings.Join(f.calls, ",") != tc.call {
				t.Errorf("status %d, location %q, woken %d, calls %v", res.Code, res.Header().Get("Location"), woken, f.calls)
			}
		})
	}
	for done, want := range map[string]string{"add": "Added to your Plex watchlist", "dry": "it wasn&#39;t added", "seen": "Watched in Plex", "no": "Hidden for good"} {
		if _, body, _ := send(t, &fakeSource{forYou: suggestions()}, get("/for-you?done="+done)); !strings.Contains(body, want) {
			t.Errorf("%s: the page doesn't say %q", done, want)
		}
	}
}

func TestSuggestedPosters(t *testing.T) {
	for want, image := range map[string]string{"image/png": "\x89PNG\r\n\x1a\n", "image/gif": "<script>"} {
		f := &fakeSource{forYou: suggestions(), poster: []byte(image)}
		if res, _, _ := send(t, f, get("/for-you/poster/movie/abc")); res.Header().Get("Content-Type") != want {
			t.Errorf("sent as %s, want %s", res.Header().Get("Content-Type"), want)
		}
	}
}

func TestReadyTitlesHaveNoStreamButton(t *testing.T) {
	feed := suggestions()
	for i := range feed.Rows {
		for j := range feed.Rows[i].Picks {
			feed.Rows[i].Picks[j].Ready = true
		}
	}
	_, body, _ := send(t, &fakeSource{forYou: feed}, get("/for-you"))
	if strings.Contains(body, `value="add"`) || strings.Contains(body, "puts it on your Plex watchlist") || !strings.Contains(body, `formaction="/seen"`) {
		t.Error("offers to fetch what is there already, or can't hide it")
	}
}

func TestForYouGenres(t *testing.T) {
	feed := suggestions()
	const chips = `aria-label="Genre"`
	if _, body, _ := send(t, &fakeSource{forYou: feed}, get("/for-you")); strings.Contains(body, chips) {
		t.Error("has chips and nothing to filter by")
	}
	feed.Genres = []string{"Comedy", "Sci-Fi"}
	for path, want := range map[string][]string{
		"/for-you":               {chips, `<a href="/for-you" aria-current="true">All</a>`, `<a href="/for-you?genre=sci-fi">Sci-Fi</a>`},
		"/for-you?genre=comedy":  {`<a href="/for-you">All</a>`, `<a href="/for-you?genre=comedy" aria-current="true">Comedy</a>`, `name="genre" value="comedy"`},
		"/for-you?genre=western": {`<a href="/for-you" aria-current="true">All</a>`},
	} {
		_, body, _ := send(t, &fakeSource{forYou: feed}, get(path))
		for _, x := range want {
			if !strings.Contains(body, x) {
				t.Errorf("%s: no %s", path, x)
			}
		}
	}
	res, _, _ := send(t, &fakeSource{forYou: feed}, form("/for-you", url.Values{"kind": {"movie"}, "id": {"abc"}, "answer": {"no"}, "genre": {"sci-fi"}}))
	if to := res.Header().Get("Location"); to != "/for-you?done=no&genre=sci-fi" {
		t.Errorf("an answer goes to %s", to)
	}
	feed.Rows = nil
	if _, body, _ := send(t, &fakeSource{forYou: feed}, get("/for-you?genre=comedy")); !strings.Contains(body, "Nothing more to suggest in comedy") || !strings.Contains(body, chips) {
		t.Error("doesn't say that there are none left, or loses the chips")
	}
}

func TestSaysWhenATitleComesOut(t *testing.T) {
	at := time.Now().AddDate(1, 0, 0)
	pick := func(id string, at time.Time) feed.Pick {
		return feed.Pick{Title: feed.Title{Key: feed.Key{Kind: "movie", ID: id}, Name: id, Year: at.Year(), Released: at}}
	}
	exact, vague := time.Date(at.Year(), 1, 28, 0, 0, 0, 0, time.UTC), time.Date(at.Year(), 12, 31, 0, 0, 0, 0, time.UTC)
	source := &fakeSource{forYou: &supervisor.ForYou{At: time.Now(), Streams: true, Genre: "Drama", Genres: []string{"Drama"}, Rows: []feed.Row{
		{Heading: feed.FilmsToCome, Picks: []feed.Pick{pick("one", exact), pick("two", vague), pick("three", time.Date(1995, 5, 5, 0, 0, 0, 0, time.UTC))}},
	}}}
	_, body, _ := send(t, source, get("/for-you?genre=drama"))
	for _, want := range []string{
		"Films to come", ">" + exact.Format("Out 2 January 2006") + "<", ">" + vague.Format("Out in 2006") + "<", ">Film from 1995<",
		`aria-label="Add it: one"`, `aria-label="Stream: three"`, "Stream or Add it: puts it on your Plex watchlist", `aria-label="Watched: three"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q on the page", want)
		}
	}
	if strings.Contains(body, `aria-label="Watched: one"`) {
		t.Error("asks whether a title was seen that isn't out")
	}
}
