package web

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestTitlesFilter(t *testing.T) {
	st := supervisor.Status{Titles: []supervisor.TitleStatus{
		{Kind: "series", ID: 1, Title: "Harbour Lights", State: supervisor.Coming, CanStart: true, Reason: "nothing usable", Download: arr.Download{Size: 100, Left: 38}, Seasons: []supervisor.Season{
			{Number: 1, Episodes: episodes(supervisor.Ready, supervisor.Coming, supervisor.Looking, supervisor.Deleted, supervisor.Unaired)},
		}},
		{Kind: "movie", ID: 2, Title: "The Lighthouse", State: supervisor.Ready, Quality: "Bluray-1080p"},
		{Kind: "movie", ID: 3, Title: "Winter", State: supervisor.Unaired},
		{Kind: "series", ID: 4, Title: "Finished", State: supervisor.Deleted},
	}}
	for query, want := range map[string]struct {
		titles string
		states []int // All, then in the order they're shown
	}{
		"":                         {"1 2 3 4", []int{4, 2, 1, 1, 1, 1}},
		"show=ready":               {"1 2", []int{4, 2, 1, 1, 1, 1}},
		"show=unaired":             {"3", []int{4, 2, 1, 1, 1, 1}}, // not a show with an episode to come
		"show=deleted&kind=series": {"4", []int{2, 1, 1, 1, 0, 1}},
		"find=+LIGHT+":             {"1 2", []int{2, 2, 1, 1, 0, 0}},
		"find=light&kind=movie":    {"2", []int{1, 1, 0, 0, 0, 0}},
		"find=light&show=deleted":  {"", []int{2, 2, 1, 1, 0, 0}},
		"show=nonsense":            {"", []int{4, 2, 1, 1, 1, 1}},
		"find=%zz":                 {"1 2 3 4", []int{4, 2, 1, 1, 1, 1}},
	} {
		p := newTitlesPage(st, notices{}, readFilter(query), time.Now())
		var ids []string
		for _, l := range p.List {
			ids = append(ids, string(rune('0'+l.ID)))
		}
		var counts []int
		for _, s := range p.States {
			counts = append(counts, s.Titles)
		}
		if got := strings.Join(ids, " "); got != want.titles || !slices.Equal(counts, want.states) {
			t.Errorf("%q: titles %q, counts %v", query, got, counts)
		}
	}

	f := &fakeSource{status: st}
	_, body, _ := send(t, f, get("/titles?kind=series&find=light"))
	for _, want := range []string{
		"Season 1, episode 1 is ready. Can&#39;t find season 1, episode 3 yet", `src="/poster/series/1"`, `value="light"`,
		`name="filter" value="find=light&amp;kind=series"`, `href="/titles?find=light&amp;kind=series&amp;show=ready"`, ">Yours</h2>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if _, body, _ := send(t, f, get(`/titles?find="><script>`)); !strings.Contains(body, "No titles match") || strings.Contains(body, "<script>") {
		t.Error("a search for nothing, or not escaped")
	}
}

func TestButtonsKeepTheFilter(t *testing.T) {
	for given, want := range map[string]string{
		"show=ready&find=a+b": "/titles?done=search&find=a+b&show=ready",
		"done=swap&x=//evil":  "/titles?done=search",
	} {
		r := form("/search", url.Values{"kind": {"movie"}, "id": {"1"}, "from": {"titles"}, "filter": {given}})
		if res, _, _ := send(t, &fakeSource{}, r); res.Header().Get("Location") != want {
			t.Errorf("%q: went to %q", given, res.Header().Get("Location"))
		}
	}
}
