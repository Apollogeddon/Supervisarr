package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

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
func (f filter) named(t supervisor.TitleStatus) bool {
	return (f.Kind == "" || t.Kind == f.Kind) && strings.Contains(strings.ToLower(t.Title), strings.ToLower(f.Find))
}

func (f filter) shows(t supervisor.TitleStatus) bool { return f.Show == "" || t.Has(f.Show) }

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
	keptPill    = pill{"In your library", "tone-ok"}
)

type listed struct {
	row
	Initials string
	About    string
	Pills    []pill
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
	h.withStatus(w, r, "titles", func(st supervisor.Status, top notices) any {
		if done := r.URL.Query().Get("new"); done != "" {
			top.Notice, top.Undo = offerNotice(done, r.URL.Query().Get("on"), f)
		}
		return newTitlesPage(st, top, f, h.now())
	})
}

func newTitlesPage(st supervisor.Status, top notices, f filter, now time.Time) titlesPage {
	p := titlesPage{notices: top, Filter: f, Any: len(st.Titles) > 0, Heading: "All titles"}
	if f.Find != "" {
		p.Heading = "Yours"
	}
	var named []supervisor.TitleStatus
	for _, t := range st.Titles {
		if f.named(t) {
			named = append(named, t)
		}
	}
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
	} {
		to := filter{s.state, f.Kind, f.Find}
		c := choice{Name: s.name, Path: to.Path(), On: s.state == f.Show}
		for _, t := range named {
			if to.shows(t) {
				c.Titles++
			}
		}
		if c.On && s.state != "" {
			p.Heading = s.name
		}
		p.States = append(p.States, c)
	}
	for _, k := range []struct{ kind, name string }{{"", "All"}, {"movie", "Films"}, {"series", "Shows"}} {
		p.Kinds = append(p.Kinds, choice{Name: k.name, Path: filter{f.Show, k.kind, f.Find}.Path(), On: k.kind == f.Kind})
	}
	for _, t := range named {
		if f.shows(t) {
			p.List = append(p.List, newListed(t, now))
		}
	}
	return p
}

func newListed(t supervisor.TitleStatus, now time.Time) listed {
	l := listed{row: newRow(t, now), Initials: initials(t.Title)}
	l.About = strings.TrimPrefix(l.Summary, episodesAre)
	if len(t.Seasons) == 0 {
		l.About = "Film"
		if t.Kind != "movie" {
			l.About = "Show"
		}
		if t.Quality != "" {
			l.About += ", " + t.Quality
		}
	}
	if t.Keeping {
		l.Pills = append(l.Pills, keepingPill)
	}
	way := "On its way"
	if done, known := percent(t.Download); known {
		way += fmt.Sprintf(", %d%%", done)
	}
	for _, s := range []struct {
		state supervisor.State
		pill
	}{
		{supervisor.Ready, pill{"Ready", "tone-ok"}},
		{supervisor.Coming, pill{way, "tone-wait"}},
		{supervisor.Looking, pill{l.Pill, l.Tone}},
		{supervisor.Unaired, pill{"Not out yet", "tone-wait"}},
		{supervisor.Deleted, pill{"Deleted", "tone-wait"}},
	} {
		if t.Has(s.state) {
			l.Pills = append(l.Pills, s.pill)
		}
	}
	return l
}
