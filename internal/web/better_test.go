package web

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestBetterCopiesPage(t *testing.T) {
	const gb = 1_000_000_000
	found := supervisor.BetterCopies{Looked: 40, Of: 320, Failed: 2, Partly: 3, Left: 25 * time.Hour, Copies: []supervisor.BetterCopy{
		{Kind: "series", ID: 4, Title: "Harbour Lights", Season: 2, Better: store.Better{Title: "Harbour.Lights.S02", Parts: 1, Quality: "Bluray-1080p", HadQuality: "WEBDL-1080p", Score: 250, Gain: 250, NewSize: 18 * gb, OldSize: 12 * gb}},
		{Kind: "series", ID: 6, Title: "Northbound", Season: 1, Stream: true, Better: store.Better{Title: "Northbound.S01", Parts: 1, NewSize: 90 * gb}},
		{Kind: "movie", ID: 5, Title: "Winter", Swapping: true, Better: store.Better{Title: "Winter.2020", Parts: 1, Guess: true, NewSize: 9 * gb}},
		{Kind: "series", ID: 7, Title: "Signal Hill", Season: 1, Whole: true, Better: store.Better{Title: "Signal.Hill.S01-S03", Parts: 1, Seasons: []int{1, 2, 3}, Gain: 120, NewSize: 60 * gb, OldSize: 50 * gb}},
		{Kind: "series", ID: 8, Title: "Low Tide", Season: 2, Better: store.Better{Title: "Low.Tide.S02-S03", Parts: 1, Seasons: []int{2, 3}, Gain: 60, NewSize: 30 * gb, OldSize: 40 * gb}},
		{Kind: "series", ID: 9, Title: "Far Shore", Season: 1, Better: store.Better{Title: "Far.Shore.DUAL", Parts: 1, Speaks: true, Gain: -130, NewSize: 50 * gb, OldSize: 4 * gb}},
	}}
	f := &fakeSource{better: &found, status: supervisor.Status{Titles: []supervisor.TitleStatus{{Kind: "movie", ID: 2, Title: "The Lightship"}}}}
	_, body, _ := send(t, f, get("/better"))
	wants(t, "the page", body,
		`value="40" max="320"`, "40 of 320 compared, about 25 hours left",
		"Compared while an indexer was down: 3.", "Streaming", "Northbound.S01", "Searches that didn&#39;t work: 2.", `<dt>Your copy</dt><dd><b>1080p</b> <span>Web copy</span> <small>12 GB</small>`, `the same</span></i></b> <span>Blu-ray<i class="better">`, "<span>18 GB</span> <span>(&#43;6 GB)</span>", "</svg>&#43;250 points</p>", `<p class="release quiet">Harbour.Lights.S02</p>`, `data-from="/swap/series/4" data-scope="season/2"`,
		"Whole show, seasons 1 to 3", `data-scope="seasons/1,2,3"`, "<p class=\"quiet\">Seasons 2 and 3</p>", `data-scope="seasons/2,3"`, "All of them: &#43;6 GB", "Adds a language", "\u2212130 points",
		"Can&#39;t be sure", "Swapping")
	if strings.Contains(body, `data-from="/swap/movie/5"`) {
		t.Error("offers to swap what is being swapped")
	}
	if _, body, _ := send(t, f, get("/titles")); !strings.Contains(body, `href="/better"`) {
		t.Error("no link from Titles")
	}
	found = supervisor.BetterCopies{Looked: 3, Of: 3}
	if _, body, _ := send(t, f, get("/better")); !strings.Contains(body, "Nothing better was found.") {
		t.Error("doesn't say that nothing was found")
	}
	found = supervisor.BetterCopies{Looked: 0, Of: 3, Left: time.Hour}
	if _, body, _ := send(t, f, get("/better")); !strings.Contains(body, "Nothing better so far.") {
		t.Error("an empty list while it's still comparing")
	}
	found = supervisor.BetterCopies{}
	if _, body, _ := send(t, f, get("/better")); !strings.Contains(body, "nothing to compare yet") || strings.Contains(body, "Nothing better") {
		t.Error("doesn't say that there is nothing to compare")
	}
	f.err = errors.New("down")
	if res, _, _ := send(t, f, get("/better")); res.Code != http.StatusBadGateway {
		t.Errorf("an app that is down: status %d", res.Code)
	}
	if res, _, _ := send(t, &fakeSource{}, get("/better")); res.Code != http.StatusNotFound {
		t.Errorf("when it's off: status %d", res.Code)
	}
}

func TestComparesCopies(t *testing.T) {
	const gb = 1_000_000_000
	for _, c := range []struct {
		quality, had, sharper, source string
	}{
		{"Bluray-1080p", "HDTV-720p", "better", "better"},
		{"WEBDL-2160p", "Bluray-1080p", "better", "worse"},
		{"Bluray-1080p", "WEBDL-1080p", "same", "better"},
		{"WEBRip-1080p", "WEBDL-1080p", "same", "same"},
		{"Bluray-720p", "WEBDL-1080p", "worse", "better"},
		{"Remux-2160p", "Bluray-2160p", "same", "better"},
		// Nobody can tell.
		{"Bluray-1080p", "Unknown", "", ""},
		{"Bluray-1080p", "DVD", "", ""},
		{"1080p", "Bluray-1080p", "same", ""},
	} {
		if v := compare(c.quality, c.had, 0, 0); v.Sharper != c.sharper || v.Source != c.source {
			t.Errorf("%s for %s: %+v", c.quality, c.had, v)
		}
	}
	v := compare("Bluray-1080p", "", 18*gb, 0)
	if v.New != (side{"1080p", "Blu-ray", "18 GB"}) || v.Had != (side{"", "Unknown", ""}) || v.More != "" {
		t.Errorf("%+v", v)
	}
	if v := compare("1080p", "Bluray-1080p", 0, 0); v.New.Sharp != "1080p" || v.New.Source != "Source unknown" {
		t.Errorf("%+v", v)
	}
	// One that was found before goes by the name of its release, not by that of the title.
	for release, want := range map[string]string{"Far.Shore.1080p.x265-GRP": "Source unknown", "Far.Shore.1080p.HDTV.x264-GRP": "TV recording"} {
		c := supervisor.BetterCopy{Kind: "movie", Title: "Far Shore", Better: store.Better{Parts: 1, Title: release, Quality: "HDTV-1080p", HadQuality: "Bluray-1080p"}}
		if v := newBetterPage(supervisor.BetterCopies{Copies: []supervisor.BetterCopy{c}}).Shelves[0].Copies[0]; v.New.Source != want {
			t.Errorf("%s: %+v", release, v)
		}
	}
	better := func(gain int) betterCopy {
		c := supervisor.BetterCopy{Kind: "movie", Better: store.Better{Parts: 1, Gain: gain}}
		return newBetterPage(supervisor.BetterCopies{Copies: []supervisor.BetterCopy{c}}).Shelves[0].Copies[0]
	}
	if c := better(0); c.Gain != "" {
		t.Errorf("as many points: %q", c.Gain)
	}
	if c := better(-1250); c.Gain != "\u22121,250 points" || !c.Fewer {
		t.Errorf("fewer points: %+v", c)
	}
	if more, less := difference(6*gb), difference(-2*gb); more != "+6 GB" || less != "\u22122 GB" {
		t.Error(more, less)
	}
}
