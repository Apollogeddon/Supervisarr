package web

import (
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/lang"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestNeedsYouHasEveryWarning(t *testing.T) {
	now := time.Now()
	subtitles := []supervisor.Speaks{{Lacks: []supervisor.Lacking{{Language: lang.Language{Name: "English", Subtitles: true}}}}}
	f := &fakeSource{
		status: supervisor.Status{
			Health: supervisor.Health{Refused: []supervisor.Refused{{Kind: "movie", ID: 7, Title: "Far Shore", Hash: "AB"}}},
			Titles: []supervisor.TitleStatus{{Kind: "movie", ID: 1, Title: "Signal Hill", State: supervisor.Ready, Lacks: subtitles}},
		},
		keptOnes: []supervisor.KeptTitle{
			{Kind: "series", ID: 2, Title: "Low Tide", State: supervisor.Ready, Missing: 2, Watching: now},
			{Kind: "movie", ID: 3, Title: "Northbound", State: supervisor.Looking, Idle: true},
			{Kind: "movie", ID: 4, Title: "Harbour Lights", State: supervisor.Ready, Finished: true, Lacks: subtitles, Blank: supervisor.NoVideo},
			{Kind: "movie", ID: 5, Title: "Ninefold Bridge", State: supervisor.Ready},
			{Kind: "movie", ID: 7, Title: "Far Shore", State: supervisor.Ready},
			{Kind: "movie", ID: 8, Title: "A Winter", State: supervisor.Ready, Lacks: subtitles},
		},
	}
	page := func(query string) titlesPage {
		return newTitlesPage(f.status, f.keptOnes, nil, notices{}, readFilter(query), now)
	}
	const urgent = "Needs you: Far Shore|Harbour Lights|Low Tide|Northbound|Signal Hill|A Winter"
	for query, want := range map[string]string{
		"":                     urgent + " / Up next: Signal Hill|Low Tide / Finished: Harbour Lights / 7 in all at /titles?view=library",
		"view=needs":           urgent,
		"view=needs&sort=name": "Needs you: Far Shore|Harbour Lights|Low Tide|Northbound|Signal Hill|A Winter",
		"view=needs&sort=size": "Needs you: Far Shore|Harbour Lights|Low Tide|Northbound|Signal Hill|A Winter",
		"view=next&sort=name":  "Up next: Low Tide|Signal Hill",
	} {
		if got := onPage(page(query)); got != want {
			t.Errorf("%q:\n%s, want\n%s", query, got, want)
		}
	}
	var says []string
	for _, c := range page("view=needs").Grid {
		says = append(says, c.Says+" at "+c.Fix)
	}
	equal := "Needs fixing at /fix/movie/AB, Might not play at /title/movie/4, Without two episodes at /title/series/2, Not looking for it at /title/movie/3, No English subtitles at /title/movie/1, No English subtitles at /title/movie/8"
	if got := strings.Join(says, ", "); got != equal {
		t.Errorf("says %s, want %s", got, equal)
	}
	_, body, _ := send(t, f, get("/titles"))
	wants(t, "the shelf", body, `href="/title/movie/4">`, `<span class="sr-only">: Harbour Lights</span>`)
	_, body, _ = send(t, f, get("/titles?view=needs"))
	wants(t, "the list", body, `<span class="sr-only">Sorted by </span>Urgency`, `href="/titles?sort=name&amp;view=needs"`, `<p class="status tone-warn">Might not play</p>`)
}

// The page of a title has the warnings of its card.
func TestPageSaysThatNotAllIsThere(t *testing.T) {
	show := func(state supervisor.State, without int, idle bool) supervisor.Details {
		return supervisor.Details{Kept: true, Without: without, Idle: idle, TitleStatus: supervisor.TitleStatus{Kind: "series", State: state}}
	}
	film := supervisor.Details{Kept: true, Idle: true, TitleStatus: supervisor.TitleStatus{Kind: "movie", State: supervisor.Looking}}
	stream := show(supervisor.Ready, 2, false)
	stream.Kept = false
	for name, c := range map[string]struct {
		d    supervisor.Details
		want string
	}{
		"some are missing":     {show(supervisor.Ready, 2, false), "Without two episodes"},
		"all are there":        {show(supervisor.Ready, 0, true), ""},
		"they're on their way": {show(supervisor.Coming, 2, false), ""},
		"none, and it's off":   {show(supervisor.Deleted, 3, true), notLooking},
		"none yet":             {show(supervisor.Looking, 3, false), ""},
		"a film that is off":   {film, notLooking},
		"a stream":             {stream, ""},
	} {
		if got := notAll(c.d); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestEpisodeSaysWhichLanguageItLacks(t *testing.T) {
	english := lang.Language{Name: "English", Subtitles: true}
	d := supervisor.Details{Kept: true, TitleStatus: supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Ready, Seasons: []supervisor.Season{{Number: 1, Episodes: []supervisor.Episode{
		{ID: 11, Number: 1, State: supervisor.Ready, Lacks: []lang.Language{{Name: "English"}, english}},
		{ID: 12, Number: 2, State: supervisor.Ready, Lacks: []lang.Language{english}, Seen: true},
		{ID: 13, Number: 3, State: supervisor.Ready, Seen: true},
	}}}}}
	_, body, _ := send(t, &fakeSource{err: supervisor.ErrUnknownTitle, kept: &d}, get("/title/series/4"))
	wants(t, "the show", body, `<li class="blank" title="Episode 1, No English audio or English subtitles"`, `data-blank="No English subtitles."`,
		`<li class="blank ticked" title="Episode 2, No English subtitles, watched"`, `<li class="seen" title="Episode 3, Watched, still here"`)
}
