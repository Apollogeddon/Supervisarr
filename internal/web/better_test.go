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
		{Kind: "series", ID: 4, Title: "Harbour Lights", Season: 2, Better: store.Better{Title: "Harbour.Lights.S02", Parts: 1, Quality: "Bluray-1080p", HadQuality: "WEBDL-1080p", Score: 250, NewSize: 18 * gb, OldSize: 12 * gb}},
		{Kind: "series", ID: 6, Title: "Northbound", Season: 1, Stream: true, Better: store.Better{Title: "Northbound.S01", Parts: 1, NewSize: 90 * gb}},
		{Kind: "movie", ID: 5, Title: "Winter", Swapping: true, Better: store.Better{Title: "Winter.2020", Parts: 1, Guess: true, NewSize: 9 * gb}},
	}}
	f := &fakeSource{better: &found, status: supervisor.Status{Titles: []supervisor.TitleStatus{{Kind: "movie", ID: 2, Title: "The Lightship"}}}}
	_, body, _ := send(t, f, get("/better"))
	wants(t, "the page", body,
		`value="40" max="320"`, "40 of 320 compared, about 25 hours left",
		"Compared while an indexer was down: 3.", "Streaming", "Northbound.S01", "Searches that didn&#39;t work: 2.", `<dt>Your copy</dt><dd><b>1080p</b> <span>Web copy</span> <small>12 GB</small>`, `the same</span></i></b> <span>Blu-ray<i class="better">`, "<span>18 GB</span> <span>(&#43;6 GB)</span>", "</svg>&#43;250 points</p>", `<p class="release quiet">Harbour.Lights.S02</p>`, `data-from="/swap/series/4" data-whole="2"`,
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
	} {
		if v := compare(c.quality, c.had, 0, 0); v.Sharper != c.sharper || v.Source != c.source {
			t.Errorf("%s for %s: %+v", c.quality, c.had, v)
		}
	}
	v := compare("Bluray-1080p", "", 18*gb, 0)
	if v.New != (side{"1080p", "Blu-ray", "18 GB"}) || v.Had != (side{"", "Unknown", ""}) || v.More != "" {
		t.Errorf("%+v", v)
	}
	better := func(score, had int) betterCopy {
		c := supervisor.BetterCopy{Kind: "movie", Better: store.Better{Parts: 1, Score: score, HadScore: had}}
		return newBetterPage(supervisor.BetterCopies{Copies: []supervisor.BetterCopy{c}}).Shelves[0].Copies[0]
	}
	if c := better(50, 50); c.Gain != "" {
		t.Errorf("as many points: %q", c.Gain)
	}
	if c := better(-1000, 250); c.Gain != "\u22121,250 points" || !c.Fewer {
		t.Errorf("fewer points: %+v", c)
	}
	if more, less := difference(6*gb), difference(-2*gb); more != "+6 GB" || less != "\u22122 GB" {
		t.Error(more, less)
	}
}
