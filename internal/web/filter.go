package web

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// filter picks titles from the list, and says how the page has them. Empty fields leave it whole.
type filter struct {
	Library string // by its name
	View    string // the shelf to see all of
	Sort    string
	Page    int // how far the grid goes

	In    string // inStreaming or inDownloads
	Show  supervisor.State
	Kind  string
	Genre string
	Find  string
}

// readFilter reads a filter from the query of the page's address.
func readFilter(query string) filter {
	q, err := url.ParseQuery(query)
	if err != nil {
		return filter{}
	}
	f := filter{
		Library: q.Get("library"), View: q.Get("view"), Sort: q.Get("sort"),
		In: q.Get("in"), Show: supervisor.State(q.Get("show")), Kind: q.Get("kind"), Genre: q.Get("genre"), Find: strings.TrimSpace(q.Get("find")),
	}
	if n, err := strconv.Atoi(q.Get("page")); err == nil && n > 1 {
		f.Page = n
	}
	if f.Show == "kept" { // which older links have
		f.In, f.Show = inDownloads, ""
	}
	if f.In != inStreaming && f.In != inDownloads {
		f.In = ""
	}
	if !slices.ContainsFunc(sorts, func(s sorting) bool { return s.sort == f.Sort }) && (f.Sort != byName || f.View != onNeeds) {
		f.Sort = ""
	}
	known := false
	for _, s := range shelfNames {
		known = known || s.view == f.View
	}
	if !known || f.narrows() { // as that looks through all of them
		f.View = ""
	}
	return f
}

func (f filter) query() url.Values {
	q := url.Values{}
	for name, value := range map[string]string{
		"library": f.Library, "view": f.View, "sort": f.Sort, "in": f.In, "show": string(f.Show), "kind": f.Kind, "genre": f.Genre, "find": f.Find,
	} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if f.Page > 1 {
		q.Set("page", strconv.Itoa(f.Page))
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

// at is a shelf, or all of them, in the same library.
func (f filter) at(view string) filter { return filter{Library: f.Library, View: view} }

func (f filter) in(library string) filter {
	f.Library = library
	return f
}

// narrows reports whether it leaves titles out, other than by library.
func (f filter) narrows() bool {
	return f.In != "" || f.Show != "" || f.Kind != "" || f.Genre != "" || f.Find != ""
}

// Clear is the page without what the filter sheet can set.
func (f filter) Clear() string {
	return filter{Library: f.Library, Sort: f.Sort, Find: f.Find}.Path()
}

// named reports whether a title is of the right kind and has the right name, whatever its state.
func (f filter) named(l listed) bool {
	return (f.Kind == "" || l.Kind == f.Kind) && strings.Contains(strings.ToLower(l.Title), strings.ToLower(f.Find))
}

func (f filter) library(l listed) bool { return f.Library == "" || l.Library == f.Library }

func (f filter) shows(l listed) bool {
	return (f.In == "" || l.in == f.In) && (f.Show == "" || l.has(f.Show)) && (f.Genre == "" || slices.Contains(l.Genres, f.Genre))
}

// The orders that the grid can have, besides by name.
const (
	byGenre = "genre"
	byScore = "score"
	byAdded = "added"
	bySize  = "size"
	byName  = "name" // where that isn't the usual order
)

type sorting struct{ sort, name string }

var sorts = []sorting{{"", "Name"}, {byGenre, "Genre"}, {byScore, "Score"}, {byAdded, "Recently added"}, {bySize, "Size"}}

func order(by string) func(a, b listed) int {
	name := func(a, b listed) int { return cmp.Compare(plainName(a.Title), plainName(b.Title)) }
	return func(a, b listed) int {
		first := 0
		switch by {
		case byGenre:
			first = cmp.Or(cmp.Compare(btoi(a.Genre() == ""), btoi(b.Genre() == "")), cmp.Compare(a.Genre(), b.Genre()))
		case byScore:
			first = cmp.Compare(b.Score, a.Score)
		case byAdded:
			first = b.Added.Compare(a.Added)
		case bySize:
			first = cmp.Compare(b.Size, a.Size)
		}
		return cmp.Or(first, name(a, b))
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// plainName is what a title is sorted by, without its article.
func plainName(title string) string {
	lower := strings.ToLower(title)
	for _, article := range []string{"the ", "a ", "an "} {
		if rest, ok := strings.CutPrefix(lower, article); ok && rest != "" {
			return rest
		}
	}
	return lower
}
