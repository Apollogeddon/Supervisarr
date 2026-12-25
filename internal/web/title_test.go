package web

import (
	"errors"
	"net/http"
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
			Kind: "series", ID: 4, Title: "A & B", State: supervisor.Coming, Download: arr.Download{Size: 4, Left: 1},
			Reason: "nothing usable", Upcoming: &supervisor.Upcoming{At: airs, Season: 2, Episode: 1},
			Grab: &store.Grab{Quality: "Bluray-1080p", Release: "A.and.B.S01", Seeders: 54},
			Seasons: []supervisor.Season{
				{Number: 1, Episodes: []supervisor.Episode{
					{Number: 1, Title: "Pilot", State: supervisor.Ready, Aired: &aired}, {Number: 2, State: supervisor.Looking}, {Number: 3, State: supervisor.Deleted},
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
		"75% downloaded", "Last search: nothing usable.", "Bluray-1080p", ">54<", "A.and.B.S01", "12 min",
		airs.Format("2 January 2006") + ", season 2 episode 1", "Episode 1: Pilot, Ready, aired 3 May 2020", "Episode 2, Still looking",
		"Not out yet, airs " + airs.Format("2 January 2006"), "Get deleted episodes again", "Found nothing for A &amp; B S01E02",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, "</i>For later") {
		t.Error("the key lists a state that no episode is in")
	}
}

func TestFilmPage(t *testing.T) {
	f := &fakeSource{details: supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Film", State: supervisor.Ready, Runtime: 112, Quality: "WEBDL-1080p"}}}
	_, body, _ := send(t, f, get("/title/movie/2"))
	for _, want := range []string{"Ready to watch.", "1 h 52 min", "WEBDL-1080p", "Nothing in the last 90 days"} {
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
