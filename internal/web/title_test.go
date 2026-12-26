package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestShowPage(t *testing.T) {
	now := time.Now()
	aired, airs := time.Date(2020, 5, 3, 12, 0, 0, 0, time.Local), now.AddDate(2, 0, 0)
	f := &fakeSource{details: supervisor.Details{
		DryRun: true, Took: 12 * time.Minute,
		TitleStatus: supervisor.TitleStatus{
			Kind: "series", ID: 4, Title: "A & B", State: supervisor.Coming, CanStart: true, Download: arr.Download{Size: 4, Left: 1},
			Reason: "nothing usable", Upcoming: &supervisor.Upcoming{At: airs, Season: 2, Episode: 1},
			Grab: &store.Grab{Quality: "Bluray-1080p", Release: "A.and.B.S01", Seeders: 54},
			Seasons: []supervisor.Season{
				{Number: 1, Episodes: []supervisor.Episode{
					{Number: 1, Title: "Pilot", State: supervisor.Ready, Aired: &aired}, {Number: 2, State: supervisor.Looking}, {Number: 3, State: supervisor.Deleted}, {Number: 4, State: supervisor.Coming},
				}},
				{Number: 2, Episodes: []supervisor.Episode{{Number: 1, State: supervisor.Unaired, Aired: &airs}}},
			},
		},
		History: []store.Decision{{At: now, Action: "wait", Title: "A & B S01E02", Reason: "nothing usable"}},
	}}
	res, body, _ := send(t, f, get("/title/series/4?done=search"))
	if res.Code != http.StatusOK || f.calls[0] != "details series 4" {
		t.Fatalf("status %d, calls %v", res.Code, f.calls)
	}
	for _, want := range []string{
		"<title>A &amp; B · supervisarr", `href="/titles" aria-current="page"`, "This is a dry run", "Searching now",
		"Season 1, episode 1 is ready.", "One more episode, 75% downloaded.", "Can&#39;t find season 1, episode 2 yet.", "Nothing usable.", "1 ready, 1 on the way", "Bluray-1080p", ">54<", "A.and.B.S01", "12 min",
		airs.Format("2 January 2006") + ", season 2 episode 1", "Episode 1: Pilot, Ready, aired 3 May 2020", "Episode 2, Still looking",
		"Not out yet, airs " + airs.Format("2 January 2006"), "Get deleted episodes again", "Couldn&#39;t find season 1, episode 2 of A &amp; B yet",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, "</i>For later") {
		t.Error("the key lists a state that no episode is in")
	}
}

// Each button that asks something first has its own dialog to open, with a name.
func TestDialogs(t *testing.T) {
	f := &fakeSource{details: supervisor.Details{Streams: true, TitleStatus: supervisor.TitleStatus{
		Kind: "series", ID: 4, Title: "A & B", State: supervisor.Ready, CanStart: true, KeepsIn: "Shows",
		Seasons: []supervisor.Season{{Number: 1, Episodes: []supervisor.Episode{{ID: 11, Number: 1, State: supervisor.Ready}}}},
	}}}
	_, body, _ := send(t, f, get("/title/series/4"))
	for _, id := range []string{"start-from", "start-here", "keep", "swap"} {
		for _, want := range []string{`data-opens="` + id + `"`, `id="` + id + `" aria-labelledby="` + id + `-title"`, `<h2 id="` + id + `-title">`} {
			if strings.Count(body, want) != 1 {
				t.Errorf("not exactly one %q in the page", want)
			}
		}
	}
}

func TestFilmPage(t *testing.T) {
	f := &fakeSource{details: supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Film", State: supervisor.Ready, Runtime: 112, Quality: "WEBDL-1080p"}}}
	_, body, _ := send(t, f, get("/title/movie/2"))
	for _, want := range []string{">Ready to watch.<", "1 h 52 min", "WEBDL-1080p", "Nothing in the last 90 days"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, "Episodes") || strings.Contains(body, `action="/search"`) {
		t.Error("shows something that isn't for a film that is ready")
	}
}

func TestTitlePageThatCannotBeShown(t *testing.T) {
	for path, tt := range map[string]struct {
		err  error
		want int
	}{
		"/title/movie/x": {nil, http.StatusNotFound},
		"/title/movie/9": {supervisor.ErrUnknownTitle, http.StatusNotFound},
		"/title/movie/1": {errors.New("private"), http.StatusBadGateway},
	} {
		res, body, _ := send(t, &fakeSource{err: tt.err}, get(path))
		if res.Code != tt.want || strings.Contains(body, "private") {
			t.Errorf("%s: status %d, %q", path, res.Code, body)
		}
	}
}

func TestPageOfAKeptTitle(t *testing.T) {
	kept := supervisor.Details{Kept: true, TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Film", Keeping: true}}
	f := &fakeSource{err: supervisor.ErrUnknownTitle, kept: &kept}
	page := func() string {
		t.Helper()
		res, body, _ := send(t, f, get("/title/movie/2"))
		if res.Code != http.StatusOK || strings.Contains(body, `class="title-actions"`) {
			t.Errorf("status %d, or buttons for a title that isn't supervisarr's", res.Code)
		}
		return body
	}
	if body := page(); !strings.Contains(body, ">Keeping<") || strings.Contains(body, "In your library") {
		t.Error("it isn't being kept before anything was downloaded")
	}
	kept.Keeping = false
	if body := page(); !strings.Contains(body, ">In your library<") || strings.Contains(body, ">Keeping<") {
		t.Error("it isn't in the library once something was downloaded")
	}

	// From the button until the next check, it is still one of supervisarr's.
	f = &fakeSource{details: supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Film", State: supervisor.Ready, KeepsIn: "Films", Keeping: true}}}
	if _, body, _ := send(t, f, get("/title/movie/2")); !strings.Contains(body, ">Keeping<") || strings.Contains(body, `data-opens="keep"`) {
		t.Error("asks to keep it a second time")
	}
}

func TestSwap(t *testing.T) {
	f := &fakeSource{details: supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "series", ID: 4, Title: "S", State: supervisor.Ready, Seasons: []supervisor.Season{
		{Number: 1, Episodes: []supervisor.Episode{{ID: 11, Number: 1, Title: "Pilot", State: supervisor.Ready}, {ID: 12, Number: 2, State: supervisor.Coming}, {ID: 13, Number: 3, State: supervisor.Deleted}}},
	}}}}
	_, body, _ := send(t, f, get("/title/series/4"))
	for want, there := range map[string]bool{
		`<option value="11">Season 1, episode 1: Pilot</option>`: true, `<option value="12">Season 1, episode 2</option>`: true, `value="13"`: false,
	} {
		if strings.Contains(body, want) != there {
			t.Errorf("%q in the page: %v", want, !there)
		}
	}
	for query, want := range map[string]int{
		"kind=series&id=4&episode=11&from=title": http.StatusSeeOther, "kind=movie&id=2": http.StatusSeeOther, "kind=series&id=4&episode=x": http.StatusBadRequest,
	} {
		values, _ := url.ParseQuery(query)
		if res, _, _ := send(t, f, form("/swap", values)); res.Code != want {
			t.Errorf("%s: status %d", query, res.Code)
		}
	}
	if !strings.Contains(strings.Join(f.calls, ","), "swap series 4 11") || !strings.Contains(strings.Join(f.calls, ","), "swap movie 2 0") {
		t.Errorf("calls %v", f.calls)
	}
	f.err = supervisor.ErrNothingToSwap
	if res, _, _ := send(t, f, post("/swap", "movie", "2")); res.Code != http.StatusConflict {
		t.Errorf("with nothing to swap: status %d", res.Code)
	}
}

func TestStartFrom(t *testing.T) {
	episodes := func(first, n int, state supervisor.State) (out []supervisor.Episode) {
		for i := range n {
			out = append(out, supervisor.Episode{ID: first + i, Number: i + 1, State: state})
		}
		return out
	}
	f := &fakeSource{details: supervisor.Details{TitleStatus: supervisor.TitleStatus{
		Kind: "series", ID: 4, Title: "S", State: supervisor.Ready, CanStart: true, Watched: &store.Place{Season: 1, Episode: 2, Seen: true},
		Seasons: []supervisor.Season{{Number: 1, Episodes: episodes(11, 2, supervisor.Past)}, {Number: 2, Episodes: append(episodes(21, 3, supervisor.Later), supervisor.Episode{ID: 29, Number: 4, State: supervisor.Unaired})}},
	}}}
	_, body, _ := send(t, f, get("/title/series/4"))
	for _, want := range []string{
		`data-opens="start-here" data-episode="22" data-name="season 2, episode 2" aria-label="Season 2, Episode 2, For later">2</button>`,
		`name="episode" value="21"><button class="btn btn-primary">Latest 3 episodes`, `<option value="23">Season 2, episode 3</option><option value="22">`,
		"Last watched", "Season 1, episode 2", "Before where you&#39;re up to", "2 before where you are",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, `<option value="29"`) || strings.Contains(body, `data-episode="29"`) {
		t.Error("offers to start from an episode that isn't out")
	}
	f.calls = nil
	res, _, _ := send(t, f, form("/start", url.Values{"kind": {"series"}, "id": {"4"}, "episode": {"21"}, "from": {"title"}}))
	if res.Code != http.StatusSeeOther || !slices.Equal(f.calls, []string{"start series 4 21"}) {
		t.Errorf("status %d, calls %v", res.Code, f.calls)
	}
	f.details.CanStart = false
	if _, body, _ = send(t, f, get("/title/series/4")); strings.Contains(body, "Start from") || strings.Contains(body, "data-episode") {
		t.Error("offers a start when whole shows are fetched")
	}
}

func TestKeep(t *testing.T) {
	f := &fakeSource{details: supervisor.Details{Streams: true, TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Film", State: supervisor.Ready, KeepsIn: "Films"}}}
	_, body, _ := send(t, f, get("/title/movie/2"))
	for _, want := range []string{"Keep in Films", "Moves this film to Films", "go on watching the stream"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	f.calls = nil
	in := url.Values{"kind": {"movie"}, "id": {"2"}, "from": {"titles"}}
	res, _, woken := send(t, f, form("/keep", in))
	if at := res.Header().Get("Location"); at != "/titles?done=keep" || woken != 1 || !slices.Equal(f.calls, []string{"keep movie 2"}) {
		t.Errorf("went to %q, woken %d, calls %v", at, woken, f.calls)
	}
	f.refuse = supervisor.ErrNowhereToKeep
	if res, _, _ = send(t, f, form("/keep", in)); res.Code != http.StatusConflict {
		t.Errorf("status %d", res.Code)
	}
	f.details.KeepsIn = ""
	if _, body, _ = send(t, f, get("/title/movie/2")); strings.Contains(body, "/keep") {
		t.Error("offers to keep it without a library for it")
	}
}
