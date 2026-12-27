package web

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func aired(daysAgo int) *time.Time {
	at := time.Now().AddDate(0, 0, -daysAgo)
	return &at
}

func has(t *testing.T, body string, want bool, all ...string) {
	t.Helper()
	for _, x := range all {
		if strings.Contains(body, x) != want {
			t.Errorf("%q in the page is %v", x, !want)
		}
	}
}

func aPreview() supervisor.Preview {
	return supervisor.Preview{
		Overview: "Two <sisters>.", Genres: []string{"Drama", "Sci-Fi", "Mystery"}, Score: 8.26, Certification: "M", Runtime: 50,
		Seasons: []supervisor.Season{{Number: 1, Episodes: []supervisor.Episode{
			{Number: 1, Title: "Pilot", State: supervisor.Later, Aired: aired(30)}, {Number: 2, State: supervisor.Unaired, Aired: aired(-30)},
		}}},
	}
}

func aSuggestion(kind string) supervisor.Suggestion {
	return supervisor.Suggestion{
		Pick:    feed.Pick{Key: feed.Key{Kind: kind, ID: "abc"}, Name: "Low Tide", Year: 2024, Reason: "Because you liked Dunes"},
		Preview: aPreview(), Streams: true,
	}
}

func TestSuggestionPage(t *testing.T) {
	f := &fakeSource{forYou: &supervisor.ForYou{}, suggestion: aSuggestion("series")}
	res, body, _ := send(t, f, get("/for-you/series/abc?genre=drama"))
	if res.Code != http.StatusOK {
		t.Fatalf("status %d", res.Code)
	}
	has(t, body, true, "<h1>Low Tide</h1>", "Show from 2024, 1 season, 50 min an episode", "Drama, Sci-Fi and mystery, rated 8.3 out of 10, M",
		"Two &lt;sisters&gt;.", "Because you liked Dunes", "Season 1", `<li class="later"`, `<li class="unaired"`, "Out</li>", "Not out yet</li>",
		`src="/for-you/poster/series/abc"`, `name="genre" value="drama"`, `value="add">Stream<`, `value="seen"`, `value="no"`, `href="/for-you?genre=drama"`)

	change := func(edit func(*supervisor.Suggestion)) string {
		t.Helper()
		d := aSuggestion("movie")
		d.Seasons = nil
		edit(&d)
		_, body, _ := send(t, &fakeSource{forYou: &supervisor.ForYou{}, suggestion: d}, get("/for-you/movie/abc"))
		return body
	}
	has(t, change(func(*supervisor.Suggestion) {}), true, "Film from 2024, 50 min")
	has(t, change(func(*supervisor.Suggestion) {}), false, "Episodes", "didn't list")
	has(t, change(func(d *supervisor.Suggestion) { d.Mark = store.Added }), true, ">Added</p>")
	has(t, change(func(d *supervisor.Suggestion) { d.Mark = store.Added }), false, `name="answer"`)
	has(t, change(func(d *supervisor.Suggestion) { d.NotLive = true }), false, `value="add"`)
	has(t, change(func(d *supervisor.Suggestion) { d.Released = time.Now().AddDate(0, 1, 0) }), false, `value="seen"`)
	has(t, change(func(d *supervisor.Suggestion) { d.Kind = "series" }), false, "<h2>Episodes")
}

func TestResultPage(t *testing.T) {
	d := supervisor.Result{Preview: aPreview(), Streams: true, Offer: supervisor.Offer{
		Found: supervisor.Found{Kind: "series", Details: arr.Details{TMDB: 5, Title: "Low Tide", Year: 2024}}, KeepsIn: "Series",
	}}
	f := &fakeSource{result: d}
	_, body, _ := send(t, f, get("/new/series/5?find=tide"))
	has(t, body, true, "<h1>Low Tide</h1>", "rated 8.3 out of 10", "Season 1", `src="/new/poster/series/5"`, `value="stream"`, `value="keep"`,
		`href="/titles?find=tide"`, `name="filter" value="find=tide"`, `data-opens="keep-0"`)

	f.result.Seasons, f.result.Seasons, f.result.Asked = nil, nil, true
	_, body, _ = send(t, f, get("/new/series/5?find=tide"))
	has(t, body, true, "Plex didn't list its episodes", ">Added</p>")
	has(t, body, false, `value="stream"`)

	// One that is there by now has a page of its own.
	for _, change := range []func(*supervisor.Result){func(d *supervisor.Result) { d.Ours = true }, func(d *supervisor.Result) { d.There = true }} {
		there := d
		there.ID = 9
		change(&there)
		if res, _, _ := send(t, &fakeSource{result: there}, get("/new/series/5")); res.Header().Get("Location") != "/title/series/9" {
			t.Errorf("went to %q", res.Header().Get("Location"))
		}
	}
}

func TestPreviewThatCannotBeShown(t *testing.T) {
	for _, path := range []string{"/for-you/movie/abc", "/new/movie/5"} {
		for err, want := range map[error]int{supervisor.ErrUnknownTitle: http.StatusNotFound, errors.New("private"): http.StatusBadGateway} {
			res, body, _ := send(t, &fakeSource{forYou: &supervisor.ForYou{}, err: err}, get(path))
			if res.Code != want || strings.Contains(body, "private") {
				t.Errorf("%s: status %d", path, res.Code)
			}
		}
	}
	if res, _, _ := send(t, &fakeSource{}, get("/new/movie/x")); res.Code != http.StatusNotFound {
		t.Errorf("status %d without an ID", res.Code)
	}
}

func TestInfo(t *testing.T) {
	for _, c := range []struct {
		genres []string
		score  float64
		cert   string
		want   string
	}{
		{nil, 0, "", ""}, {nil, 7, "", "Rated 7.0 out of 10"}, {nil, 0, "MA15+", "MA15+"}, {[]string{"Sci-Fi"}, 0, "", "Sci-Fi"}, {[]string{"Horror", "Comedy"}, 6.05, "M", "Horror and comedy, rated 6.0 out of 10, M"},
	} {
		if got := newInfo(c.genres, c.score, c.cert, "").Line; got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
