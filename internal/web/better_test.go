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
		"Compared 40 of 320 seasons and films so far. The rest takes about 25 hours.", "Swapping your download would take about 6 GB more space.",
		"3 were compared while an indexer was down", "Streaming", "Northbound.S01", "2 searches didn&#39;t work", "1080p Blu-ray, score 250, 18 GB", "1080p streaming copy, score 0, 12 GB", `data-from="/swap/series/4" data-whole="2"`,
		"Can&#39;t be sure", "Being swapped")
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
	f.err = errors.New("down")
	if res, _, _ := send(t, f, get("/better")); res.Code != http.StatusBadGateway {
		t.Errorf("an app that is down: status %d", res.Code)
	}
	if res, _, _ := send(t, &fakeSource{}, get("/better")); res.Code != http.StatusNotFound {
		t.Errorf("when it's off: status %d", res.Code)
	}
}
