package web

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// The sections of the page: what supervisarr gets for the watchlist, and everything else.
const (
	inStreaming = "streaming"
	inDownloads = "downloads"
)

// needsFix is the filter for titles with a download that couldn't be imported.
const needsFix = supervisor.Stuck

// filter picks titles from the list. Empty fields leave it whole.
type filter struct {
	In   string
	Show supervisor.State
	Kind string
	Find string
}

// readFilter reads a filter from the query of the page's address.
func readFilter(query string) filter {
	q, err := url.ParseQuery(query)
	if err != nil {
		return filter{}
	}
	f := filter{q.Get("in"), supervisor.State(q.Get("show")), q.Get("kind"), strings.TrimSpace(q.Get("find"))}
	if f.Show == "kept" { // which older links have
		f.In, f.Show = inDownloads, ""
	}
	if f.In != inStreaming && f.In != inDownloads {
		f.In = ""
	}
	return f
}

func (f filter) query() url.Values {
	q := url.Values{}
	for name, value := range map[string]string{"in": f.In, "show": string(f.Show), "kind": f.Kind, "find": f.Find} {
		if value != "" {
			q.Set(name, value)
		}
	}
	return q
}

// Query is the filter as the query of the page's address.
func (f filter) Query() string { return f.query().Encode() }

// Path is the page with only the titles that the filter picks.
func (f filter) Path() string {
	if q := f.Query(); q != "" {
		return "/titles?" + q
	}
	return "/titles"
}

// named reports whether a title is of the right kind and has the right name, whatever its state.
func (f filter) named(kind, title string) bool {
	return (f.Kind == "" || kind == f.Kind) && strings.Contains(strings.ToLower(title), strings.ToLower(f.Find))
}

// choice is a link that changes the filter.
type choice struct {
	Name, Path string
	On         bool
	Titles     int
}

type pill struct{ Text, Tone string }

// A title that the user keeps is one of these, and only the second once something was downloaded.
var (
	keepingPill = pill{"Keeping", "tone-wait"}
	keptPill    = pill{"In Plex", "tone-ok"}
)

type listed struct {
	row
	Initials string
	Useful   bool   // whether searching now may change something
	About    string // what there is of it
	Fix      string // the page that deals with its download, or ""
	NoPage   bool   // it has no page of its own, nor a poster
	in       string
	has      func(supervisor.State) bool
}

// titlesPart is one section of the page.
type titlesPart struct {
	In, Name, About string
	Titles          int // that match
	List            []listed
	All             string // the page with every one, when they aren't all listed
}

type titlesPage struct {
	notices
	Filter             filter
	Any                bool
	Ins, States, Kinds []choice
	Parts              []titlesPart
}

// shownTitles is how many titles each section has when nothing was asked for, as a library can have thousands.
const shownTitles = 24

// New is where what was typed is looked for among titles that aren't here, or "" when it isn't.
func (p titlesPage) New() string {
	if p.Filter.Find == "" {
		return ""
	}
	return "/new?" + p.Filter.Query()
}

// Wider is the page with titles in every state, but still with the name that was typed when a state
// is all that keeps them out.
func (p titlesPage) Wider() string {
	if p.Filter.Show == "" && p.Filter.Find == "" && p.Filter.Kind == "" {
		return "/titles"
	}
	return filter{In: p.Filter.In, Kind: p.Filter.Kind, Find: p.Filter.Find}.Path()
}

func (h *handler) titles(w http.ResponseWriter, r *http.Request) {
	f := readFilter(r.URL.RawQuery)
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	type answer struct {
		titles []supervisor.KeptTitle
		err    error
	}
	asked := make(chan answer, 1)
	go func() {
		titles, err := h.source.KeptTitles(ctx)
		asked <- answer{titles, err}
	}()
	h.withStatus(w, r, "titles", func(st supervisor.Status, top notices) any {
		kept := <-asked
		// An app that is down has said so already.
		if kept.err != nil && len(st.Problems) == 0 {
			top.Warnings = append(top.Warnings, warning{someMissing, h.source.Redact(kept.err.Error()), kept.err})
		}
		if done := r.URL.Query().Get("new"); done != "" {
			top.Notice, top.Undo = offerNotice(done, r.URL.Query().Get("on"), f)
		}
		if r.URL.Query().Get("done") == "erase" {
			top.Notice = h.removedNotice(ctx)
		}
		return newTitlesPage(st, kept.titles, top, f, h.now())
	})
}

// removedNotice names the title that was just removed, which only the decisions still know.
func (h *handler) removedNotice(ctx context.Context) string {
	latest, err := h.source.Decisions(ctx, 50)
	if err != nil {
		h.log.Warn("could not read which title was removed", "err", err)
	}
	for _, d := range latest {
		if d.Action == "delete" && !d.DryRun {
			return "Removed " + d.Title + "."
		}
	}
	return doneNotice("erase")
}

func newTitlesPage(st supervisor.Status, kept []supervisor.KeptTitle, top notices, f filter, now time.Time) titlesPage {
	p := titlesPage{notices: top, Filter: f}
	all := everyTitle(st, kept, f, now)
	p.Any = len(all) > 0
	named := slices.DeleteFunc(all, func(l listed) bool { return !f.named(l.Kind, l.Title) })
	count := func(f filter) int {
		n := 0
		for _, l := range named {
			if f.shows(l) {
				n++
			}
		}
		return n
	}
	first := "Watchlist"
	if st.Streams {
		first = "Streaming"
	}
	for _, in := range []struct{ in, name string }{{"", "All"}, {inStreaming, first}, {inDownloads, "Downloads"}} {
		to := filter{in.in, f.Show, f.Kind, f.Find}
		p.Ins = append(p.Ins, choice{in.name, to.Path(), in.in == f.In, count(to)})
	}
	for _, s := range []struct {
		state supervisor.State
		name  string
	}{
		{"", "Any state"},
		{needsFix, "Needs fixing"},
		{supervisor.Ready, "Ready to watch"},
		{supervisor.Coming, "On its way"},
		{supervisor.Looking, "Still looking"},
		{supervisor.Unaired, "Not out yet"},
		{supervisor.Deleted, "Deleted"},
	} {
		to := filter{f.In, s.state, f.Kind, f.Find}
		p.States = append(p.States, choice{s.name, to.Path(), s.state == f.Show, count(to)})
	}
	for _, k := range []struct{ kind, name string }{{"movie", "Films"}, {"series", "Shows"}} {
		c := choice{Name: k.name, Path: filter{f.In, f.Show, k.kind, f.Find}.Path(), On: k.kind == f.Kind}
		if c.On {
			c.Path = filter{In: f.In, Show: f.Show, Find: f.Find}.Path() // pressing it again lets go of it
		}
		p.Kinds = append(p.Kinds, c)
	}
	about := "From your Plex watchlist."
	if st.Streams {
		about = "From your Plex watchlist. Nothing is stored for good."
	}
	for _, part := range []titlesPart{
		{In: inStreaming, Name: first, About: about},
		{In: inDownloads, Name: "Downloads", About: "Yours for good."},
	} {
		if f.In != "" && f.In != part.In {
			continue
		}
		one := f
		one.In = part.In
		for _, l := range named {
			if one.shows(l) {
				part.List = append(part.List, l)
			}
		}
		part.Titles = len(part.List)
		if f.In == "" && part.Titles > shownTitles {
			part.List, part.All = part.List[:shownTitles], one.Path()
		}
		p.Parts = append(p.Parts, part)
	}
	return p
}

func (f filter) shows(l listed) bool {
	return (f.In == "" || l.in == f.In) && (f.Show == "" || l.has(f.Show))
}

// everyTitle lists each title once, newest first, with those that are only in Plex last.
func everyTitle(st supervisor.Status, kept []supervisor.KeptTitle, f filter, now time.Time) []listed {
	type key struct {
		kind string
		id   int
	}
	fixes := map[key]string{}
	var out []listed
	for _, r := range st.Health.Refused {
		if r.ID != 0 {
			fixes[key{r.Kind, r.ID}] = fixPath(r.Kind, r.Hash)
			continue
		}
		out = append(out, listed{
			row:      row{TitleStatus: supervisor.TitleStatus{Kind: r.Kind, Title: r.Name}, Where: "Downloaded, but nobody knows which title it is", Tone: "tone-warn"},
			Initials: initials(r.Name), Fix: fixPath(r.Kind, r.Hash), NoPage: true, in: inDownloads, has: func(s supervisor.State) bool { return s == needsFix },
		})
	}
	add := func(l listed, has func(supervisor.State) bool) {
		l.Fix = fixes[key{l.Kind, l.ID}]
		if l.ID == 0 {
			l.Fix = ""
		}
		if l.Fix != "" {
			l.Where, l.Tone, l.Useful, l.Again = couldNot(l.Kind), "tone-warn", false, ""
		}
		l.has = func(s supervisor.State) bool { return s == needsFix && l.Fix != "" || s != needsFix && has(s) }
		out = append(out, l)
	}
	for _, t := range st.Titles {
		l := newListed(t, f.Show, now)
		if l.in = inStreaming; t.Keeping {
			l.in = inDownloads
		}
		add(l, t.Has)
	}
	for _, t := range kept {
		add(newKeptListed(t, now), t.Has)
	}
	slices.SortStableFunc(out, func(a, b listed) int {
		return cmp.Or(cmp.Compare(lastly(a), lastly(b)), b.Added.Compare(a.Added))
	})
	return out
}

// lastly is 1 for what is only in Plex, -1 for what needs a title, and 0 for the rest.
func lastly(l listed) int {
	switch {
	case !l.NoPage:
		return 0
	case l.Fix != "":
		return -1
	}
	return 1
}

func couldNot(kind string) string { return "Downloaded, but " + appOf(kind) + " couldn't add it" }

// newKeptListed has no buttons but the one to fix it, as the title is its app's.
func newKeptListed(t supervisor.KeptTitle, now time.Time) listed {
	text, tone := whereKept(t, now)
	l := listed{Initials: initials(t.Title), in: inDownloads, NoPage: t.OnlyPlex, row: row{
		TitleStatus: supervisor.TitleStatus{Kind: t.Kind, ID: t.ID, Title: t.Title, Added: t.Added}, Where: text, Tone: tone,
	}}
	var about []string
	if t.Files > 0 {
		about = append(about, plural(t.Files, "episode"))
	}
	if q := qualityName(t.Quality); q != "" {
		about = append(about, q)
	}
	if t.Size > 0 {
		about = append(about, bytesOf(rounded(t.Size)))
	}
	l.About = strings.Join(about, ", ")
	return l
}

func newListed(t supervisor.TitleStatus, only supervisor.State, now time.Time) listed {
	l := listed{row: newRow(t, only, now), Initials: initials(t.Title), Useful: t.CanSearch() && t.Reason != "" && !t.NotLive}
	if t.State != supervisor.Deleted {
		l.Again = "" // its page has that for a few episodes
	}
	return l
}
