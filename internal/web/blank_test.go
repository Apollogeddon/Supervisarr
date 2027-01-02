package web

import (
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestSaysThatATitleMightNotPlay(t *testing.T) {
	episodes := []supervisor.Episode{
		{ID: 11, Number: 1, State: supervisor.Ready},
		{ID: 12, Number: 2, State: supervisor.Ready, Blank: supervisor.NoVideo},
		{ID: 13, Number: 3, State: supervisor.Ready, Blank: supervisor.NoPicture, Seen: true},
	}
	show := supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Ready, CanStart: true, Blank: supervisor.NoVideo, Seasons: []supervisor.Season{{Number: 1, Episodes: episodes}}}
	film := supervisor.TitleStatus{Kind: "movie", ID: 5, Title: "Signal Hill", State: supervisor.Ready, Quality: "WEBDL-720p", Blank: supervisor.NoPicture}
	f := &fakeSource{
		status:   supervisor.Status{Titles: []supervisor.TitleStatus{show}},
		keptOnes: []supervisor.KeptTitle{{Kind: "movie", ID: 5, Title: "Signal Hill", State: supervisor.Ready, Files: 1, Blank: supervisor.NoPicture}},
		details:  supervisor.Details{TitleStatus: show},
	}
	_, body, _ := send(t, f, get("/titles?show=warning"))
	if n := strings.Count(body, `<span class="corner warn" title="Might not play"`); n != 2 {
		t.Errorf("%d cards warn, want 2", n)
	}
	_, body, _ = send(t, f, get("/title/series/4"))
	wants(t, "the show", body, "Might not play</li>", `<li class="blank" title="Episode 2, No picture or sound found in the file"`, `data-blank="No picture or sound found in the file."`, `<i class="blank"></i>Has a warning`, `<li class="blank ticked" title="Episode 3, No picture found in the file, watched"`)
	if strings.Count(body, "data-blank=") != 2 || strings.Count(body, "data-starts") != 1 {
		t.Error("other than two episodes warn, or one can be started from")
	}
	f.details = supervisor.Details{TitleStatus: film, Size: 3.1e9}
	_, body, _ = send(t, f, get("/title/movie/5"))
	wants(t, "the film", body, "Might not play</li>", `<p class="quiet">No picture found in the file, 3.1 GB</p>`)
}
