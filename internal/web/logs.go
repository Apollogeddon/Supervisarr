package web

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/logs"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const (
	// latestDecisions is how many decisions Activity reads, and allDecisions how many when it looks for words.
	latestDecisions = 300
	allDecisions    = 5000
	// shownEntries is how many entries Activity lists.
	shownEntries = 300
	// longValue is how many characters a detail may have before the rest of it is folded away.
	longValue = 500
	// pathsAge is how old the list of titles with a page may be. An open page asks every few seconds,
	// and Radarr and Sonarr send every title they have.
	pathsAge = time.Minute
)

// logFilter picks entries from the log. Empty fields leave it whole.
type logFilter struct{ Show, Find string }

// logKinds is what Activity can show by itself.
var logKinds = []struct{ show, name, none string }{
	{"", "All", "Nothing yet. What supervisarr does with your watchlist is listed here, and anything that goes wrong."},
	{"decisions", "Decisions", "No decisions yet. What supervisarr does with your watchlist is listed here."},
	{"error", "Errors", "No errors in the log."},
	{"warning", "Warnings", "No warnings in the log."},
	{"info", "Info", "Nothing else in the log."},
}

func readLogFilter(q url.Values) logFilter {
	f := logFilter{q.Get("show"), strings.TrimSpace(q.Get("find"))}
	for _, k := range logKinds {
		if k.show == f.Show {
			return f
		}
	}
	f.Show = ""
	return f
}

// Path is the page with only what the filter picks.
func (f logFilter) Path() string {
	q := url.Values{}
	if f.Show != "" {
		q.Set("show", f.Show)
	}
	if f.Find != "" {
		q.Set("find", f.Find)
	}
	if len(q) == 0 {
		return "/logs"
	}
	return "/logs?" + q.Encode()
}

// finds reports whether a text has every word that is looked for.
func (f logFilter) finds(text string) bool {
	text = strings.ToLower(text)
	for word := range strings.FieldsSeq(strings.ToLower(f.Find)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

// movedActivity leads to the decisions, which is what Activity listed.
func movedActivity(w http.ResponseWriter, r *http.Request) {
	f := readLogFilter(r.URL.Query())
	if f.Show == "" {
		f.Show = "decisions"
	}
	http.Redirect(w, r, f.Path(), http.StatusMovedPermanently) //nolint:gosec // always /logs, with an escaped query
}

// entry is a decision, or a line from the log.
type entry struct {
	at     time.Time
	Tag    pill
	Event  *event // for a decision
	Text   string // for a line
	Fields []lineField
	Often  string // how often the line was logged that day
}

// At is the time of day, Stamp the same for computers, and Full for whoever points at it.
func (e entry) At() string    { return e.at.Format("3:04 pm") }
func (e entry) Stamp() string { return e.at.Format(time.RFC3339) }
func (e entry) Full() string  { return e.at.Format("Monday 2 January 2006, 3:04:05 pm") }

// lineField is a detail of a line. All is the whole value when Value is only the start of it.
type lineField struct{ Name, Value, All string }

func newField(f logs.Field) lineField {
	name := strings.ReplaceAll(f.Name, "_", " ")
	if name == "err" {
		name = "error"
	}
	if text := []rune(f.Value); len(text) > longValue {
		return lineField{name, string(text[:longValue/2]) + "…", f.Value}
	}
	return lineField{Name: name, Value: f.Value}
}

type logDay struct {
	Day  string
	List []entry
}

type logsPage struct {
	Filter  logFilter
	Kinds   []choice
	Days    []logDay
	More    bool   // whether there is more than what is listed
	Problem string // why there are no decisions
	None    string // what an empty page says
	Count   string
	Preview bool // whether it lists anything that wasn't done
}

// Wider is the page with everything that has the words, or all of it when a kind isn't what keeps them out.
func (p logsPage) Wider() string {
	if p.Filter.Show == "" {
		return "/logs"
	}
	return logFilter{Find: p.Filter.Find}.Path()
}

func (h *handler) logs(w http.ResponseWriter, r *http.Request) {
	f := readLogFilter(r.URL.Query())
	p := logsPage{Filter: f}
	var entries []entry
	if f.Show == "" || f.Show == "decisions" {
		decided, err := h.decided(r.Context(), f)
		if err != nil {
			// The rest of the log is what says more. This isn't logged, as an open page asks again and again.
			p.Problem = h.source.Redact(err.Error())
		}
		entries = decided
	}
	if f.Show != "decisions" {
		for _, line := range h.source.Lines() {
			if e, kind := newEntry(line, h.now().Location()); (f.Show == "" || f.Show == kind) && f.finds(e.words()) {
				entries = append(entries, e)
			}
		}
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return b.at.Compare(a.at) })
	if p.More = len(entries) > shownEntries; p.More {
		entries = entries[:shownEntries]
	}
	p.Count = fmt.Sprintf("%d entries", len(entries))
	if len(entries) == 1 {
		p.Count = "1 entry"
	}
	for _, e := range entries {
		p.Preview = p.Preview || e.Event != nil && e.Event.Preview()
		day := past(e.at, h.now())
		if len(p.Days) == 0 || p.Days[len(p.Days)-1].Day != day {
			p.Days = append(p.Days, logDay{Day: day})
		}
		last := &p.Days[len(p.Days)-1]
		last.List = append(last.List, e)
	}
	for _, k := range logKinds {
		on := k.show == f.Show
		p.Kinds = append(p.Kinds, choice{Name: k.name, Path: logFilter{k.show, f.Find}.Path(), On: on})
		if on {
			p.None = k.none
		}
	}
	h.render(w, http.StatusOK, "logs", p)
}

// decided returns the decisions that have the words, and those about the same thing on one day together.
func (h *handler) decided(ctx context.Context, f logFilter) ([]entry, error) {
	limit := latestDecisions
	if f.Find != "" {
		limit = allDecisions
	}
	decisions, err := h.source.Decisions(ctx, limit)
	if err != nil {
		return nil, err
	}
	h.hideSecrets(decisions)
	days := newEvents(decisions, h.now())
	if len(days) > 0 {
		link(days, h.paths.get(ctx, h.source, h.now()))
	}
	var out []entry
	for _, day := range days {
		for _, e := range day.List {
			entry := entry{at: e.last, Tag: pill{"Decision", "tone-did"}, Event: &e}
			if e.Preview() {
				entry.Tag = pill{"Preview", ""}
			}
			if f.finds(entry.words()) {
				out = append(out, entry)
			}
		}
	}
	return out, nil
}

// hideSecrets redacts the reasons, as some are what an app or an indexer answered.
func (h *handler) hideSecrets(decisions []store.Decision) {
	for i, d := range decisions {
		decisions[i].Reason = h.source.Redact(d.Reason)
	}
}

// newEntry puts a line in the page's words, and says which kind it is.
func newEntry(line logs.Line, here *time.Location) (e entry, kind string) {
	e = entry{at: line.At.In(here), Text: sentence(cmp.Or(line.Text, "no message"))}
	switch {
	case line.Level >= slog.LevelError:
		kind, e.Tag = "error", pill{"Error", "tone-bad"}
	case line.Level >= slog.LevelWarn:
		kind, e.Tag = "warning", pill{"Warning", "tone-warn"}
	default:
		kind, e.Tag = "info", pill{"Info", ""}
	}
	for _, field := range line.Fields {
		e.Fields = append(e.Fields, newField(field))
	}
	if line.Times > 1 {
		e.Often = plural(line.Times, "time") + " since " + line.First.In(here).Format("3:04 pm")
	}
	return e, kind
}

// words is every text of an entry, to look in.
func (e entry) words() string {
	all := []string{e.Text}
	if e.Event != nil {
		all = append(all, e.Event.What())
		for _, w := range e.Event.Why {
			all = append(all, w.Text)
		}
	}
	for _, f := range e.Fields {
		all = append(all, f.Name, cmp.Or(f.All, f.Value))
	}
	return strings.Join(all, "\n")
}

// paths remembers which titles have a page.
type paths struct {
	mu    sync.Mutex
	at    time.Time
	pages []supervisor.Page
}

func (p *paths) get(ctx context.Context, source Source, now time.Time) []supervisor.Page {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.at.IsZero() || now.Sub(p.at) > pathsAge {
		// Whoever asked first may be gone before there is an answer, which is for the others too.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), linkTimeout)
		defer cancel()
		p.pages, p.at = source.Pages(ctx), now
	}
	return p.pages
}
