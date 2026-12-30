package web

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// watchedShow has two seasons that are out and a third to come, with the first few episodes watched.
func watchedShow(watched int) supervisor.Details {
	d := supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Ready, CanStart: true, KeepsIn: "Shows"}}
	for n := range 2 {
		s := supervisor.Season{Number: n + 1}
		for i := range 3 {
			e := supervisor.Episode{ID: 10*(n+1) + i + 1, Number: i + 1, State: supervisor.Ready, Seen: 3*n+i < watched}
			if e.Seen && n == 0 {
				e.State = supervisor.Past
			}
			s.Episodes = append(s.Episodes, e)
		}
		d.Seasons = append(d.Seasons, s)
	}
	d.Seasons = append(d.Seasons, supervisor.Season{Number: 3, Episodes: []supervisor.Episode{{ID: 31, Number: 1, State: supervisor.Unaired}}})
	return d
}

func TestShowsWhatWasWatched(t *testing.T) {
	now := time.Now()
	for watched, want := range map[int]string{
		0: "Watchlist done, Found done, [Ready done (6 of 6)], Not started todo",
		4: "Watchlist done, Found done, Ready done (3 of 6), [Up to S2 E2 now (4 of 6 watched)]",
		6: "Watchlist done, Found done, Ready done (3 of 6), [Watched all done (Waiting for season 3)]",
	} {
		d := watchedShow(watched)
		if got := told(journey(d, now)); got != want {
			t.Errorf("%d watched: %q", watched, got)
		}
	}
	d := watchedShow(4)
	_, body, _ := send(t, &fakeSource{details: d}, get("/title/series/4"))
	wants(t, "partway", body, `<li class="seen" title="Episode 1, Watched">`, `title="Episode 1, Watched, still here">`, `<i class="seen"></i>Watched</li><li><i class="ready">`,
		"Mark Low Tide as watched?", "fetched again. Nothing is deleted, and Plex is told too.", `value="along" checked`, `<option value="22" selected>S2 E2</option>`,
		`<small>six episodes</small>`, "And everything before it", "And everything after it", "data-unwatch aria-label=\"Season 1, Episode 1", "data-watch aria-label=\"Season 2, Episode 2")
	if strings.Contains(body, `<option value="31"`) {
		t.Error("offers to mark an episode that isn't out")
	}
	if ticks := regexp.MustCompile(`name="part" value="along" checked><span>And`).FindString(body); ticks != "" {
		t.Error("marks the episodes before it unasked")
	}
	d = watchedShow(6)
	_, body, _ = send(t, &fakeSource{details: d}, get("/title/series/4"))
	wants(t, "finished", body, `</svg>Unwatch</button>`, "Mark Low Tide as unwatched?", "<span>From an episode</span>", `action="/unwatched"`, "What you deleted stays deleted")

	// Once it's deleted, that it was there says nothing any more.
	for i := range d.Seasons {
		for j := range d.Seasons[i].Episodes {
			if d.Seasons[i].Episodes[j].State == supervisor.Ready {
				d.Seasons[i].Episodes[j].State = supervisor.Past
			}
		}
	}
	d.State = supervisor.Unaired
	if got := told(journey(d, now)); got != "Watchlist done, Found done, [Watched all done (Waiting for season 3)]" {
		t.Errorf("deleted: %q", got)
	}
	if p := placeOf(d.TitleStatus, time.Time{}, now); p.Shelf != onRest || p.Says != "Watched" {
		t.Errorf("deleted, in the list: %+v", p)
	}
	d.Kept = true
	if _, body, _ = send(t, &fakeSource{details: d}, get("/title/series/4")); strings.Contains(body, "fetched again") {
		t.Error("says what Sonarr does")
	}
}

func TestAWatchedFilm(t *testing.T) {
	d := supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Far Shore", State: supervisor.Deleted, Seen: true}}
	if got := told(journey(d, time.Now())); got != "Watchlist done, Found done, [Watched done]" {
		t.Errorf("got %q", got)
	}
	_, body, _ := send(t, &fakeSource{details: d}, get("/title/movie/2"))
	wants(t, "its page", body, `action="/unwatched"`, `data-asks="Mark Far Shore as unwatched?"`, "Restore")
	if p := placeOf(d.TitleStatus, time.Time{}, time.Now()); p.Says != "Watched" {
		t.Errorf("in the list: %+v", p)
	}
}

func TestMarksAsWatched(t *testing.T) {
	f := &fakeSource{details: watchedShow(4)}
	for _, c := range []struct {
		path string
		in   url.Values
		code int
		call string
	}{
		{"/watched", url.Values{"part": {"all"}, "episode": {"22"}, "season": {"1"}}, 303, "watched series 4 {Season:0 Specials:false Episode:0 Along:false} true"},
		{"/watched", url.Values{"part": {"season"}, "episode": {"22"}, "season": {"2"}}, 303, "watched series 4 {Season:2 Specials:false Episode:0 Along:false} true"},
		{"/watched", url.Values{"part": {"along"}, "episode": {"22"}, "season": {"2"}}, 303, "watched series 4 {Season:0 Specials:false Episode:22 Along:true} true"},
		{"/unwatched", url.Values{"episode": {"22"}}, 303, "watched series 4 {Season:0 Specials:false Episode:22 Along:false} false"},
		{"/watched", url.Values{"part": {"season"}, "season": {"0"}}, 303, "watched series 4 {Season:0 Specials:true Episode:0 Along:false} true"},
		{"/watched", url.Values{"part": {"season"}, "season": {"-1"}}, 409, ""},
		// A form that is broken must not mark all of it.
		{"/watched", url.Values{}, 404, ""},
		{"/watched", url.Values{"part": {"season"}}, 409, ""},
		{"/watched", url.Values{"part": {"along"}}, 404, ""},
	} {
		f.calls = nil
		c.in.Set("kind", "series")
		c.in.Set("id", "4")
		c.in.Set("from", "title")
		res, _, _ := send(t, f, form(c.path, c.in))
		calls := slices.DeleteFunc(f.calls, func(s string) bool { return !strings.HasPrefix(s, "watched") })
		if res.Code != c.code || strings.Join(calls, "; ") != c.call {
			t.Errorf("%s %v: status %d, %v", c.path, c.in, res.Code, calls)
		}
	}
	for done, want := range map[string]string{"watched": "Marked as watched.", "unwatched": "Marked as unwatched."} {
		_, body, _ := send(t, f, get("/title/series/4?done="+done))
		wants(t, done, body, want)
	}
	f.decisions = []store.Decision{{At: time.Now(), Action: "mark watched", Kind: "series", Title: "Low Tide", Reason: "you asked to: season 2"}}
	_, body, _ := send(t, f, get("/logs"))
	wants(t, "the log", body, "Marked Low Tide as watched")
}

// Specials can be marked, and that is all: they aren't fetched, and a show is finished without them.
func TestSpecialsAreSeasonZero(t *testing.T) {
	d := watchedShow(6)
	d.Specials = []supervisor.Episode{{ID: 1, Number: 1, State: supervisor.Skipped}, {ID: 2, Number: 2, State: supervisor.Skipped, Seen: true}, {ID: 3, Number: 3, State: supervisor.Unaired}}
	if !finished(d.TitleStatus) {
		t.Error("waits for the specials")
	}
	_, body, _ := send(t, &fakeSource{details: d}, get("/title/series/4"))
	wants(t, "its page", body, "<h3>Season 0</h3>", `<option value="0">Season 0</option>`, `<option value="2">S0 E2</option>`, "<small>eight episodes</small>",
		`data-about="Season 0, episode 1" data-watch aria-label`, `data-about="Season 0, episode 2" data-unwatch aria-label`)
	if strings.Contains(body, `data-season="0"`) || strings.Contains(body, `<option value="3"`) {
		t.Error("offers to get specials, or to mark one that isn't out")
	}
}
