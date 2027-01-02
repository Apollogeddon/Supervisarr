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
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// onPage is what a page of titles has, one shelf after the other.
func onPage(p titlesPage) string {
	var out []string
	line := func(name string, titles []string) { out = append(out, name+": "+strings.Join(titles, "|")) }
	for _, s := range p.Shelves {
		var titles []string
		for _, l := range s.List {
			titles = append(titles, l.Title)
		}
		line(s.Name, titles)
	}
	if p.Rest != nil {
		out = append(out, fmt.Sprintf("%d in all at %s", p.Rest.Titles, p.Rest.All))
	}
	if p.Heading != "" {
		var titles []string
		for _, c := range p.Grid {
			title := c.Title
			if c.Heading != "" {
				title = "[" + c.Heading + "] " + title
			}
			titles = append(titles, strings.TrimSpace(title+" "+c.Rated))
		}
		line(p.Heading, titles)
	}
	return strings.Join(out, " / ")
}

// aLibrary has a title for each shelf, in five libraries.
func aLibrary(now time.Time) *fakeSource {
	about := func(score float64, tmdb int, genres ...string) arr.Details {
		return arr.Details{Score: arr.Score(score), Genres: genres, TMDB: tmdb}
	}
	st := supervisor.Status{
		Streams: true, Libraries: []string{"Streamed films", "Streamed shows", "Films", "Anime", "Shows"},
		Health: supervisor.Health{Refused: []supervisor.Refused{{Kind: "series", ID: 3, Title: "Tidewater", Hash: "AB"}, {Kind: "movie", Name: "some.file", Hash: "C/D"}}},
		Titles: []supervisor.TitleStatus{
			{Kind: "series", ID: 1, Title: "Harbour Lights", Library: "Streamed shows", State: supervisor.Ready, CanStart: true, About: about(8, 0, "Drama"), Seasons: []supervisor.Season{{Number: 1, Episodes: episodes(supervisor.Ready, supervisor.Coming)}}},
			{Kind: "movie", ID: 2, Title: "The Lightship", Library: "Streamed films", State: supervisor.Ready, About: about(6.5, 21, "Mystery", "Drama")},
			{Kind: "movie", ID: 5, Title: "Seen It", Library: "Streamed films", State: supervisor.Ready, Arrived: now.Add(-48 * time.Hour), About: about(7, 22)},
			{Kind: "movie", ID: 6, Title: "Marble Arch", Library: "Streamed films", State: supervisor.Deleted},
			{Kind: "series", ID: 7, Title: "All Seen", Library: "Streamed shows", State: supervisor.Ready, CanStart: true, Watched: &store.Place{Season: 1, Episode: 2, Seen: true}, Seasons: []supervisor.Season{{Number: 1, Episodes: episodes(supervisor.Ready, supervisor.Ready)}}},
			{Kind: "movie", ID: 8, Title: "Night Porter", Library: "Streamed films", State: supervisor.Looking},
		},
	}
	kept := []supervisor.KeptTitle{
		{Kind: "series", ID: 3, Title: "Tidewater", Library: "Shows", State: supervisor.Coming, Files: 20, Size: 41e9},
		{Kind: "movie", ID: 3, Title: "A Winter", Library: "Films", State: supervisor.Ready, Size: 9e9, Genres: []string{"Drama"}, Score: 7.5, Added: now.Add(-time.Hour)},
		{Kind: "movie", ID: 4, Title: "The Brook", Library: "Films", State: supervisor.Ready, Size: 12e9, Genres: []string{"Comedy", "Drama"}, Score: 6, Added: now.Add(-2 * time.Hour)},
		{Kind: "series", ID: 9, Title: "Half Way", Library: "Shows", State: supervisor.Ready, Watching: now.Add(-time.Hour)},
		{Kind: "series", ID: 10, Title: "Given Up", State: supervisor.Ready, Missing: 3, Watching: now.AddDate(-1, 0, 0)},
		{Kind: "movie", Title: "Home Film", Library: "Films", State: supervisor.Ready, OnlyPlex: true},
	}
	return &fakeSource{status: st, keptOnes: kept, seen: map[int]time.Time{21: now.AddDate(-1, 0, 0), 22: now.Add(-time.Hour)}}
}

func TestTitlesShelves(t *testing.T) {
	now := time.Now()
	f := aLibrary(now)
	f.status.Titles[1].Arrived = now.Add(-time.Hour) // it was watched long before that
	const shelves = "Needs you: some.file|Tidewater|Given Up / Up next: Harbour Lights|The Lightship|Half Way / On its way: Night Porter / Finished: Seen It|All Seen / 13 in all at /titles?view=library"
	for query, want := range map[string]string{
		"":         shelves,
		"find=%zz": shelves, "view=nonsense&sort=x": shelves,
		"library=Films":               "Library: The Brook|Home Film|A Winter", // nothing else is going on there
		"library=Streamed+films":      "Up next: The Lightship / On its way: Night Porter / Finished: Seen It / 4 in all at /titles?library=Streamed+films&view=library",
		"view=library":                "Library: All Seen|The Brook|Given Up|Half Way|Harbour Lights|Home Film|The Lightship|Marble Arch|Night Porter|Seen It|some.file|Tidewater|A Winter",
		"view=next":                   "Up next: Half Way|Harbour Lights|The Lightship",
		"view=library&sort=genre":     "Library: [Comedy] The Brook|[Drama] Harbour Lights|A Winter|[Mystery] The Lightship|[No genre] All Seen|Given Up|Half Way|Home Film|Marble Arch|Night Porter|Seen It|some.file|Tidewater",
		"view=library&sort=score":     "Library: Harbour Lights 8.0|A Winter 7.5|Seen It 7.0|The Lightship 6.5|The Brook 6.0|All Seen|Given Up|Half Way|Home Film|Marble Arch|Night Porter|some.file|Tidewater",
		"view=library&sort=size":      "Library: Tidewater|The Brook|A Winter|All Seen|Given Up|Half Way|Harbour Lights|Home Film|The Lightship|Marble Arch|Night Porter|Seen It|some.file",
		"sort=added&find=er":          "Results: A Winter|Night Porter|Tidewater",
		"find=+LIGHT+":                "Results: Harbour Lights|The Lightship",
		"find=light&library=Films":    "Results: ",
		"genre=Drama":                 "Results: The Brook|Harbour Lights|The Lightship|A Winter",
		"genre=Drama&view=library":    "Results: The Brook|Harbour Lights|The Lightship|A Winter",
		"genre=Drama&library=Films":   "Results: The Brook|A Winter",
		"show=deleted":                "Results: Marble Arch",
		"show=coming":                 "Results: Harbour Lights|Tidewater",
		"show=stuck":                  "Results: some.file|Tidewater",
		"in=streaming&show=looking":   "Results: Night Porter",
		"in=downloads&kind=series":    "Results: Given Up|Half Way|Tidewater",
		"show=kept&kind=movie&find=w": "Results: A Winter", // an older link
	} {
		p := newTitlesPage(f.status, f.keptOnes, f.seen, notices{}, readFilter(query), now)
		if got := onPage(p); got != want {
			t.Errorf("%q:\n%s, want\n%s", query, got, want)
		}
	}
}

func TestTitlesLibraries(t *testing.T) {
	now := time.Now()
	f := aLibrary(now)
	names := func(query string) string {
		var out []string
		for _, c := range newTitlesPage(f.status, f.keptOnes, f.seen, notices{}, readFilter(query), now).Libraries {
			one := fmt.Sprintf("%s %d", c.Name, c.Titles)
			if c.On {
				one = "[" + one + "]"
			}
			out = append(out, one)
		}
		return strings.Join(out, ", ")
	}
	for query, want := range map[string]string{
		"":                        "[All 13], Streamed films 4, Streamed shows 2, Films 3, Shows 2", // Anime has none
		"library=Shows":           "All 13, Streamed films 4, Streamed shows 2, Films 3, [Shows 2]",
		"library=Anime&find=tide": "All 1, [Anime 0], Shows 1",
	} {
		if got := names(query); got != want {
			t.Errorf("%q: %s, want %s", query, got, want)
		}
	}
	_, body, _ := send(t, f, get("/titles?find=light&library=Streamed+shows&page=2"))
	wants(t, "the links", body, `href="/titles?find=light"`, `href="/titles?find=light&amp;library=Streamed&#43;films"`)
	// Another library starts from its shelves, and not from the list that was open.
	_, body, _ = send(t, f, get("/titles?view=library&sort=score&library=Shows"))
	wants(t, "the links from a list", body, `href="/titles"`, `href="/titles?library=Films"`, `href="/titles?library=Shows" aria-current="true"`)
	f.status.Libraries = nil
	if got := names(""); got != "" {
		t.Errorf("without libraries: %s", got)
	}
}

func TestTitlesPage(t *testing.T) {
	f := aLibrary(time.Now())
	f.keptOnes[1].Title = "A <i>Winter"
	page := func(query string) string {
		_, body, _ := send(t, f, get("/titles"+query))
		return body
	}
	body := page("")
	has(t, body, true, `<h2>Needs you <span class="count">3</span></h2>`, `href="/fix/series/AB"`, `href="/fix/movie/C%2FD"`, ">Needs fixing</p>", ">S01 E01</p>", ">Watched</p>",
		`title="Streamed"`, `title="On disk"`, `class="card rest" href="/titles?view=library"`, `data-opens="filter"`, `<option value="Mystery">`, `src="/poster/series/1"`)
	has(t, body, false, `/title/movie/0`, `/poster/movie/0`, "Filters that are on", "Films or shows", `class="menu sort"`, "A &lt;i&gt;Winter")

	body = page("?view=library&sort=score")
	has(t, body, true, `<a href="/title/movie/3">A &lt;i&gt;Winter</a>`, `<span class="sr-only">Score </span>7.5`, `title="Without three episodes"`, `title="Only in Plex"`, `title="Deleted"`,
		`<span class="sr-only">Sorted by </span>Score`, `href="/titles?sort=genre&amp;view=library"`, `<p class="back"><a href="/titles">`)
	has(t, body, false, "Needs you", "/fix/")

	body = page("?kind=series&genre=Drama&in=streaming&library=Streamed+shows&sort=genre&page=3")
	has(t, body, true, `<span class="on">3<`, `<a href="/titles?genre=Drama&amp;in=streaming&amp;library=Streamed&#43;shows&amp;sort=genre"><span class="sr-only">Remove </span>Shows`,
		`<option value="Drama" selected>`, `<option value="streaming" selected>Streamed`, `<option value="series" selected>Shows`, `name="library" value="Streamed shows"`, `href="/titles?library=Streamed&#43;shows&amp;sort=genre">Clear</a>`)
	body = page(`?find="><script>`)
	has(t, body, true, "No titles match", `data-from="/new?find=`)
	has(t, body, false, "<script>")
	f.status.Streams, f.status.Libraries = false, nil
	has(t, page(""), true, "Films or shows", "From the watchlist")
}

func TestTitlesInParts(t *testing.T) {
	many := make([]supervisor.KeptTitle, 2*gridTitles+1)
	for i := range many {
		many[i] = supervisor.KeptTitle{Kind: "movie", ID: i + 1, Title: fmt.Sprintf("Film %03d", i), State: supervisor.Ready}
	}
	for query, want := range map[string]struct {
		titles int
		more   string
	}{
		"":                    {gridTitles, "/titles?page=2&view=library"},
		"view=library&page=2": {2 * gridTitles, "/titles?page=3&view=library"},
		"page=3":              {len(many), ""}, "page=99": {len(many), ""}, "page=-1": {gridTitles, "/titles?page=2&view=library"},
	} {
		if p := newTitlesPage(supervisor.Status{}, many, nil, notices{}, readFilter(query), time.Now()); len(p.Grid) != want.titles || p.Count != len(many) || p.More != want.more {
			t.Errorf("%q: %d of %d, in all at %q", query, len(p.Grid), p.Count, p.More)
		}
	}
	for i := range many {
		many[i].State = supervisor.Coming
	}
	p := newTitlesPage(supervisor.Status{}, many, nil, notices{}, filter{}, time.Now())
	if s := p.Shelves[0]; len(s.List) != shelfTitles || s.Titles != len(many) || s.All != "/titles?view=way" {
		t.Errorf("%d of %d, all at %q", len(s.List), s.Titles, s.All)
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

func TestRadarrBeingDownIsSaidOnce(t *testing.T) {
	f := &fakeSource{keptErr: errors.New("radarr: refused")}
	for problems := range 2 {
		f.status.Problems = slices.Repeat([]error{errors.New("radarr: down")}, problems)
		_, body, _ := send(t, f, get("/titles"))
		if n := strings.Count(body, "<p>"+someMissing+"</p>"); n != 1 {
			t.Errorf("with %d known problems it's said %d times", problems, n)
		}
	}
}

func TestPlacesWhatIsKept(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC) // a Monday
	friday := now.AddDate(0, 0, 4)
	for want, k := range map[string]supervisor.KeptTitle{
		"library":                        {Kind: "movie", State: supervisor.Ready, Idle: true},
		"library Without three episodes": {Kind: "series", State: supervisor.Ready, Missing: 3},
		"library Out on Friday":          {Kind: "movie", State: supervisor.Unaired, Next: &friday},
		"library Not out yet":            {Kind: "movie", State: supervisor.Unaired},
		"library Not looking for it":     {Kind: "series", State: supervisor.Looking, Idle: true},
		"library Only in Plex":           {Kind: "movie", State: supervisor.Ready, OnlyPlex: true},
		"next Part-way through":          {Kind: "series", State: supervisor.Ready, Missing: 1, Watching: now.Add(-time.Hour)},
		"way On its way":                 {Kind: "series", State: supervisor.Coming, Next: &friday},
		"way Finding a copy":             {Kind: "movie", State: supervisor.Looking},
		"way Keeping":                    {Kind: "movie", State: supervisor.Ready, Keeping: true},
	} {
		if p := placeOfKept(k, now); strings.TrimSpace(p.Shelf+" "+p.Says) != want {
			t.Errorf("%+v, want %q", p, want)
		}
	}
}
