package web

import (
	"errors"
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
		"":                         {"1 2 3 4", []int{4, 2, 1, 1, 1, 1, 0}},
		"show=ready":               {"1 2", []int{4, 2, 1, 1, 1, 1, 0}},
		"show=unaired":             {"3", []int{4, 2, 1, 1, 1, 1, 0}}, // not a show with an episode to come
		"show=deleted&kind=series": {"4", []int{2, 1, 1, 1, 0, 1, 0}},
		"find=+LIGHT+":             {"1 2", []int{2, 2, 1, 1, 0, 0, 0}},
		"find=light&kind=movie":    {"2", []int{1, 1, 0, 0, 0, 0, 0}},
		"find=light&show=deleted":  {"", []int{2, 2, 1, 1, 0, 0, 0}},
		"show=nonsense":            {"", []int{4, 2, 1, 1, 1, 1, 0}},
		"find=%zz":                 {"1 2 3 4", []int{4, 2, 1, 1, 1, 1, 0}},
	} {
		p := newTitlesPage(st, nil, notices{}, readFilter(query), time.Now())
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

func TestTitlesKept(t *testing.T) {
	at := func(d time.Duration) time.Time { return time.Now().Add(d) }
	soon := at(time.Hour)
	f := &fakeSource{status: supervisor.Status{Titles: []supervisor.TitleStatus{
		{Kind: "series", ID: 1, Title: "Harbour Lights", State: supervisor.Ready, Added: at(-2 * time.Hour)},
		{Kind: "movie", ID: 2, Title: "Moving House", State: supervisor.Ready, Keeping: true, Added: at(-4 * time.Hour)},
	}}, keptOnes: []supervisor.KeptTitle{
		{Kind: "series", ID: 3, Title: "The <i>Lighthouse", State: supervisor.Ready, Next: &soon, Added: at(-time.Hour)},
		{Kind: "movie", ID: 2, Title: "Winter", State: supervisor.Ready, Added: at(-3 * time.Hour)},
	}}
	for query, want := range map[string]struct{ titles, chip string }{
		"":                     {"The <i>Lighthouse|Harbour Lights|Winter|Moving House", "All 4"},
		"show=kept":            {"The <i>Lighthouse|Winter|Moving House", "Kept 3"},
		"show=kept&kind=movie": {"Winter|Moving House", "Kept 2"},
		"find=light":           {"The <i>Lighthouse|Harbour Lights", "All 2"},
		"show=ready":           {"Harbour Lights|Moving House", "Ready to watch 2"},
	} {
		p := newTitlesPage(f.status, f.keptOnes, notices{}, readFilter(query), time.Now())
		var titles []string
		for _, l := range p.List {
			titles = append(titles, l.Title)
		}
		i := slices.IndexFunc(p.States, func(c choice) bool { return c.On })
		if chip := p.States[i].Name + " " + string(rune('0'+p.States[i].Titles)); strings.Join(titles, "|") != want.titles || chip != want.chip {
			t.Errorf("%q: titles %q, %s", query, titles, chip)
		}
	}
	_, body, _ := send(t, f, get("/titles?show=kept"))
	if !strings.Contains(body, `<a href="/title/series/3">The &lt;i&gt;Lighthouse</a>`) || !strings.Contains(body, ">Next episode to") || strings.Contains(body, `action="/search"`) || strings.Contains(body, `action="/again"`) {
		t.Error("no line, not escaped, or a button")
	}

	// Radarr being down is said once.
	f.keptErr = errors.New("radarr: refused")
	for problems := range 2 {
		f.status.Problems = slices.Repeat([]error{errors.New("radarr: down")}, problems)
		_, body, _ := send(t, f, get("/titles"))
		if n := strings.Count(body, "<p>"+someMissing+"</p>"); n != 1 {
			t.Errorf("with %d known problems it's said %d times", problems, n)
		}
	}
}

func TestWhereKept(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC) // a Monday
	friday, far := now.AddDate(0, 0, 4), now.AddDate(2, 0, 0)
	for want, k := range map[string]supervisor.KeptTitle{
		"In Plex":                         {Kind: "movie", State: supervisor.Ready, Idle: true},
		"In Plex, without three episodes": {Kind: "series", State: supervisor.Ready, Missing: 3},
		"Next episode Friday":             {Kind: "series", State: supervisor.Ready, Next: &friday, Missing: 1},
		"Next episode 1 June 2028":        {Kind: "series", State: supervisor.Unaired, Next: &far},
		"Out on Friday":                   {Kind: "movie", State: supervisor.Unaired, Next: &friday},
		"Not out yet":                     {Kind: "movie", State: supervisor.Unaired},
		"On its way":                      {Kind: "series", State: supervisor.Coming, Next: &friday},
		"Radarr is looking for it":        {Kind: "movie", State: supervisor.Looking},
		"Sonarr isn't looking for it":     {Kind: "series", State: supervisor.Looking, Idle: true},
		"Keeping":                         {Kind: "movie", State: supervisor.Ready, Keeping: true},
	} {
		if got, _ := whereKept(k, now); got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
}
