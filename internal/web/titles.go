package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// keptOnly is the filter for titles that the user keeps, or that Radarr or Sonarr looks after anyway.
const keptOnly supervisor.State = "kept"

// filter picks titles from the list. Empty fields leave it whole.
type filter struct {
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
	return filter{supervisor.State(q.Get("show")), q.Get("kind"), strings.TrimSpace(q.Get("find"))}
}

func (f filter) query() url.Values {
	q := url.Values{}
	for name, value := range map[string]string{"show": string(f.Show), "kind": f.Kind, "find": f.Find} {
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

func (f filter) shows(t supervisor.TitleStatus) bool {
	return f.Show == "" || t.Has(f.Show) || f.Show == keptOnly && t.Keeping
}

// showsKept is about the titles that aren't supervisarr's. What they're up to is their app's to say, so
// they're in none of the other states.
func (f filter) showsKept() bool { return f.Show == "" || f.Show == keptOnly }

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
	Useful   bool // whether searching now may change something
}

type titlesPage struct {
	notices
	Filter        filter
	Any           bool
	States, Kinds []choice
	Heading       string
	List          []listed
}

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
	if p.Filter.Show == "" {
		return "/titles"
	}
	return filter{Kind: p.Filter.Kind, Find: p.Filter.Find}.Path()
}

// Count is how many titles are listed, in words.
func (p titlesPage) Count() string { return plural(len(p.List), "title") }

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
		return newTitlesPage(st, kept.titles, top, f, h.now())
	})
}

func newTitlesPage(st supervisor.Status, kept []supervisor.KeptTitle, top notices, f filter, now time.Time) titlesPage {
	p := titlesPage{notices: top, Filter: f, Any: len(st.Titles)+len(kept) > 0, Heading: "All titles"}
	if f.Find != "" {
		p.Heading = "Yours"
	}
	var named []supervisor.TitleStatus
	for _, t := range st.Titles {
		if f.named(t.Kind, t.Title) {
			named = append(named, t)
		}
	}
	kept = slices.DeleteFunc(slices.Clone(kept), func(t supervisor.KeptTitle) bool { return !f.named(t.Kind, t.Title) })
	for _, s := range []struct {
		state supervisor.State
		name  string
	}{
		{"", "All"},
		{supervisor.Ready, "Ready to watch"},
		{supervisor.Coming, "On its way"},
		{supervisor.Looking, "Still looking"},
		{supervisor.Unaired, "Not out yet"},
		{supervisor.Deleted, "Deleted"},
		{keptOnly, "Kept"},
	} {
		to := filter{s.state, f.Kind, f.Find}
		c := choice{Name: s.name, Path: to.Path(), On: s.state == f.Show}
		for _, t := range named {
			if to.shows(t) {
				c.Titles++
			}
		}
		if to.showsKept() {
			c.Titles += len(kept)
		}
		if c.On && s.state != "" {
			p.Heading = s.name
		}
		p.States = append(p.States, c)
	}
	for _, k := range []struct{ kind, name string }{{"movie", "Films"}, {"series", "Shows"}} {
		c := choice{Name: k.name, Path: filter{f.Show, k.kind, f.Find}.Path(), On: k.kind == f.Kind}
		if c.On {
			c.Path = filter{Show: f.Show, Find: f.Find}.Path() // pressing it again lets go of it
		}
		p.Kinds = append(p.Kinds, c)
	}
	for _, t := range named {
		if f.shows(t) {
			p.List = append(p.List, newListed(t, f.Show, now))
		}
	}
	if f.showsKept() {
		for _, t := range kept {
			p.List = append(p.List, newKeptListed(t, now))
		}
		slices.SortStableFunc(p.List, func(a, b listed) int { return b.Added.Compare(a.Added) })
	}
	return p
}

// newKeptListed has no buttons, as the title is its app's.
func newKeptListed(t supervisor.KeptTitle, now time.Time) listed {
	text, tone := whereKept(t, now)
	return listed{Initials: initials(t.Title), row: row{
		TitleStatus: supervisor.TitleStatus{Kind: t.Kind, ID: t.ID, Title: t.Title, Added: t.Added}, Where: text, Tone: tone,
	}}
}

func newListed(t supervisor.TitleStatus, only supervisor.State, now time.Time) listed {
	l := listed{row: newRow(t, only, now), Initials: initials(t.Title), Useful: t.CanSearch() && t.Reason != "" && !t.NotLive}
	if t.State != supervisor.Deleted {
		l.Again = "" // its page has that for a few episodes
	}
	return l
}
