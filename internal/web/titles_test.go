package web

import (
	"errors"
	"fmt"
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
		{Kind: "movie", ID: 2, Title: "The Lightship", State: supervisor.Ready, Quality: "Bluray-1080p"},
		{Kind: "movie", ID: 3, Title: "Winter", State: supervisor.Unaired},
		{Kind: "series", ID: 4, Title: "Finished", State: supervisor.Deleted},
	}}
	for query, want := range map[string]struct {
		titles string
		states []int // in any state, needing to be fixed, and then in the order they're shown
	}{
		"":                         {"1 2 3 4", []int{4, 0, 2, 1, 1, 1, 1}},
		"show=ready":               {"1 2", []int{4, 0, 2, 1, 1, 1, 1}},
		"show=unaired":             {"3", []int{4, 0, 2, 1, 1, 1, 1}}, // not a show with an episode to come
		"show=deleted&kind=series": {"4", []int{2, 0, 1, 1, 1, 0, 1}},
		"find=+LIGHT+":             {"1 2", []int{2, 0, 2, 1, 1, 0, 0}},
		"find=light&kind=movie":    {"2", []int{1, 0, 1, 0, 0, 0, 0}},
		"find=light&show=deleted":  {"", []int{2, 0, 2, 1, 1, 0, 0}},
		"show=nonsense":            {"", []int{4, 0, 2, 1, 1, 1, 1}},
		"find=%zz":                 {"1 2 3 4", []int{4, 0, 2, 1, 1, 1, 1}},
	} {
		p := newTitlesPage(st, nil, notices{}, readFilter(query), time.Now())
		var ids []string
		for _, l := range slices.Concat(p.Parts[0].List, p.Parts[1].List) {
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
		`name="filter" value="find=light&amp;kind=series"`, `href="/titles?find=light&amp;kind=series&amp;show=ready"`, `<span class="count">1</span></h2>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if _, body, _ := send(t, f, get(`/titles?find="><script>`)); !strings.Contains(body, "No titles here match") || strings.Contains(body, "<script>") {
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
		{Kind: "series", ID: 3, Title: "The <i>Lightship", State: supervisor.Ready, Next: &soon, Added: at(-time.Hour)},
		{Kind: "movie", ID: 2, Title: "Winter", State: supervisor.Ready, Added: at(-3 * time.Hour)},
	}}
	for query, want := range map[string]struct{ titles, chip string }{
		"":                       {"Harbour Lights / The <i>Lightship|Winter|Moving House", "All 4, Watchlist 1, Downloads 3"},
		"in=streaming":           {"Harbour Lights", "All 4, Watchlist 1, Downloads 3"},
		"in=downloads":           {"The <i>Lightship|Winter|Moving House", "All 4, Watchlist 1, Downloads 3"},
		"show=kept&kind=movie":   {"Winter|Moving House", "All 2, Watchlist 0, Downloads 2"}, // an older link
		"in=nonsense&find=light": {"Harbour Lights / The <i>Lightship", "All 2, Watchlist 1, Downloads 1"},
		"show=ready":             {"Harbour Lights / The <i>Lightship|Winter|Moving House", "All 4, Watchlist 1, Downloads 3"},
	} {
		p := newTitlesPage(f.status, f.keptOnes, notices{}, readFilter(query), time.Now())
		var parts, chips []string
		for _, part := range p.Parts {
			var titles []string
			for _, l := range part.List {
				titles = append(titles, l.Title)
			}
			parts = append(parts, strings.Join(titles, "|"))
		}
		for _, c := range p.Ins {
			chips = append(chips, fmt.Sprintf("%s %d", c.Name, c.Titles))
		}
		if titles, chip := strings.Join(parts, " / "), strings.Join(chips, ", "); titles != want.titles || chip != want.chip {
			t.Errorf("%q: titles %q, %s", query, titles, chip)
		}
	}
	_, body, _ := send(t, f, get("/titles?show=kept"))
	if !strings.Contains(body, `<a href="/title/series/3">The &lt;i&gt;Lightship</a>`) || !strings.Contains(body, ">Next episode to") || strings.Contains(body, `action="/search"`) || strings.Contains(body, `action="/again"`) {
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
		"Only in Plex":                    {Kind: "movie", State: supervisor.Ready, OnlyPlex: true},
		"Keeping":                         {Kind: "movie", State: supervisor.Ready, Keeping: true},
	} {
		if got, _ := whereKept(k, now); got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
}

func TestTitlesSections(t *testing.T) {
	st := supervisor.Status{Streams: true, Health: supervisor.Health{Refused: []supervisor.Refused{
		{Kind: "series", ID: 3, Title: "Tidewater", Hash: "AB"}, {Kind: "movie", Name: "some.file", Hash: "C/D"},
	}}, Titles: []supervisor.TitleStatus{{Kind: "series", ID: 1, Title: "Harbour Lights", State: supervisor.Ready}}}
	kept := []supervisor.KeptTitle{
		{Kind: "movie", Title: "Home Film", State: supervisor.Ready, OnlyPlex: true},
		{Kind: "series", ID: 3, Title: "Tidewater", State: supervisor.Coming, Files: 20, Size: 41.2e9},
		{Kind: "movie", ID: 3, Title: "Winter", State: supervisor.Ready, Quality: "Bluray-1080p", Size: 9.4e9},
	}
	_, body, _ := send(t, &fakeSource{status: st, keptOnes: kept}, get("/titles"))
	for _, want := range []string{
		`>Streaming <span class="count">1</span>`, `>Downloads <span class="count">4</span>`, "20 episodes, 41 GB", "1080p Blu-ray, 9.4 GB", "Only in Plex",
		`href="/fix/series/AB"`, `href="/fix/movie/C%2FD"`, "Sonarr couldn&#39;t add it", `Needs fixing <span>2</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, `/title/movie/0`) || strings.Contains(body, `/poster/movie/0`) {
		t.Error("a link for a title that has no page")
	}
	p := newTitlesPage(st, kept, notices{}, filter{}, time.Now())
	if first, last := p.Parts[1].List[0].Title, p.Parts[1].List[3].Title; first != "some.file" || last != "Home Film" {
		t.Errorf("downloads start with %q and end with %q", first, last)
	}
	many := make([]supervisor.KeptTitle, shownTitles+1)
	for i := range many {
		many[i] = supervisor.KeptTitle{Kind: "movie", ID: i + 1, Title: "Film", State: supervisor.Ready}
	}
	p = newTitlesPage(supervisor.Status{}, many, notices{}, filter{}, time.Now())
	if d := p.Parts[1]; len(d.List) != shownTitles || d.Titles != shownTitles+1 || d.All != "/titles?in=downloads" {
		t.Errorf("%d of %d listed, all at %q", len(d.List), d.Titles, d.All)
	}
	if p = newTitlesPage(supervisor.Status{}, many, notices{}, filter{In: inDownloads}, time.Now()); len(p.Parts) != 1 || len(p.Parts[0].List) != len(many) {
		t.Error("not all of them, when asked for")
	}
}
