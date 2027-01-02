package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// A title is supervisarr's, for the watchlist, or one that is kept.
const (
	inStreaming = "streaming"
	inDownloads = "downloads"
)

// needsFixing is what a title with a download that couldn't be imported says.
const needsFixing = "Needs fixing"

// needsFix is the filter for those titles.
const needsFix = supervisor.Stuck

// hasWarning is the filter for titles with a warning on their card.
const hasWarning supervisor.State = "warning"

// The shelves of the page, in order. The first has every title with a warning, which is on the first
// other one that fits too. The last has every title.
const (
	onNeeds    = "needs"
	onNext     = "next"
	onWay      = "way"
	onFinished = "finished"
	onRest     = "library"
)

var shelfNames = []struct{ view, name string }{
	{onNeeds, "Needs you"}, {onNext, "Up next"}, {onWay, "On its way"}, {onFinished, "Finished"}, {onRest, "Library"},
}

const (
	// shelfTitles is how many titles a shelf has.
	shelfTitles = 6
	// gridTitles is how many the grid has, and gets more of at a time.
	gridTitles = 60
)

// notLooking is the warning for a title that isn't there, and that its app won't get.
const notLooking = "Not looking for it"

func without(episodes int) string { return "Without " + several(episodes, "episode") }

// needing is a title with a warning as it is on the first shelf, where its line says what is wrong.
func (l listed) needing() listed {
	if l.Fix != "" {
		return l
	}
	if l.Says, l.Tone = l.Warns[0], "tone-warn"; l.Blank != "" {
		l.Says = mightNot
	}
	l.Fix = "/title/" + l.Kind + "/" + strconv.Itoa(l.ID)
	return l
}

// byUrgency is the order of that shelf.
func byUrgency(a, b listed) int {
	rank := func(l listed) int {
		switch {
		case l.Shelf == onNeeds:
			return 0
		case l.Blank != "":
			return 1
		case l.Mark != nil && l.Mark.Tone == "warn":
			return 2
		}
		return 3
	}
	return cmp.Compare(rank(a), rank(b))
}

type pill struct{ Text, Tone string }

// A title that the user keeps is one of these, and only the second once something was downloaded.
var (
	keepingPill = pill{"Keeping", "tone-wait"}
	keptPill    = pill{"In Plex", "tone-ok"}
)

type listed struct {
	supervisor.TitleStatus
	placed
	Initials string
	Fix      string // the page that deals with its download, or ""
	NoPage   bool   // it has no page of its own
	Key      string // of its poster on the Plex server, when only that has it
	Home     badge  // where its files are
	Warns    []string
	List     *bookmark
	Genres   []string
	Score    float64
	Size     int64
	in       string
	has      func(supervisor.State) bool
}

// Warning is what its card warns of, or "".
func (l listed) Warning() string { return strings.Join(l.Warns, ", ") }

// Genre is the one that it's grouped under.
func (l listed) Genre() string {
	if len(l.Genres) == 0 {
		return ""
	}
	return l.Genres[0]
}

// titlesShelf is one row of the page.
type titlesShelf struct {
	Name, View string
	Titles     int // that are on it
	List       []listed
	All        string // the page with every one, when they aren't all here
}

// cell is a title on the grid, after the heading of its genre when it's the first of that.
type cell struct {
	listed
	Heading string
	Told    bool   // what it says goes under its name
	Rated   string // its score, when they go by that
}

// choice is a link that changes the filter.
type choice struct {
	Name, Path string
	On         bool
	Titles     int
}

// option is one of a list in the filter sheet.
type option struct {
	Value, Name string
	On          bool
}

// field is a list of the filter sheet, with the name that the address has it by.
type field struct {
	Name    string
	Options []option
}

func newOptions(name string, options []option) field { return field{name, options} }

type titlesPage struct {
	notices
	Filter    filter
	Any       bool
	Libraries []choice // and all of them, or none when there is nothing to tell apart
	Shelves   []titlesShelf
	Rest      *titlesShelf // what is settled, behind one link
	Grid      []cell
	Heading   string // of the grid, or "" when there is none
	Back      string // from the grid to the shelves
	Count     int    // of the titles on the grid
	More      string // the grid with more of them
	Sorts     []choice
	States    []option
	Genres    []option
	Homes     []option
	Kinds     []option
	Chips     []choice // the filters that are on, each with the page without it
}

// New is where what was typed is looked for among titles that aren't here, or "" when it isn't.
func (p titlesPage) New() string {
	if p.Filter.Find == "" {
		return ""
	}
	return "/new?" + filter{Kind: p.Filter.Kind, Find: p.Filter.Find}.Query()
}

func (h *handler) titles(w http.ResponseWriter, r *http.Request) {
	f := readFilter(r.URL.RawQuery)
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	type answer struct {
		titles []supervisor.KeptTitle
		seen   map[int]time.Time
		err    error
	}
	asked := make(chan answer, 1)
	go func() {
		titles, err := h.source.KeptTitles(ctx)
		asked <- answer{titles, h.source.SeenFilms(ctx), err} // which goes by what that read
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
		return newTitlesPage(st, kept.titles, kept.seen, top, f, h.now())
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

func newTitlesPage(st supervisor.Status, kept []supervisor.KeptTitle, seen map[int]time.Time, top notices, f filter, now time.Time) titlesPage {
	p := titlesPage{notices: top, Filter: f}
	all := everyTitle(st, kept, seen, f, now)
	p.Any = len(st.Titles)+len(kept)+len(st.Health.Refused) > 0
	p.Libraries = p.libraries(st.Libraries, all)
	p.choices(all, st)
	var on []listed
	byShelf := map[string][]listed{}
	for _, l := range all {
		if f.library(l) && f.shows(l) {
			on = append(on, l)
			if l.Shelf != onNeeds {
				byShelf[l.Shelf] = append(byShelf[l.Shelf], l)
			}
			if len(l.Warns) > 0 {
				byShelf[onNeeds] = append(byShelf[onNeeds], l.needing())
			}
		}
	}
	slices.SortStableFunc(byShelf[onNeeds], byUrgency)
	byShelf[onRest] = on
	name := "Results"
	if !f.narrows() {
		for _, s := range shelfNames {
			one := titlesShelf{Name: s.name, View: s.view, List: byShelf[s.view], Titles: len(byShelf[s.view])}
			if f.View == s.view {
				name, on = s.name, one.List
			}
			to := f.at(s.view).Path()
			switch {
			case one.Titles == 0:
			case s.view == onRest:
				one.All = to
				p.Rest = &one
			default:
				if one.Titles > shelfTitles {
					one.List, one.All = one.List[:shelfTitles], to
				}
				p.Shelves = append(p.Shelves, one)
			}
		}
		if f.View == "" && len(p.Shelves) > 0 {
			return p
		}
		if f.View == "" { // everything is settled
			name, p.Filter.View = shelfNames[len(shelfNames)-1].name, onRest
		} else {
			p.Back = f.at("").Path()
		}
	}
	p.Shelves, p.Rest = nil, nil
	if p.Any {
		p.grid(name, on)
	}
	return p
}

// libraries are the links to each library that has titles.
func (p titlesPage) libraries(names []string, all []listed) []choice {
	count := map[string]int{}
	total := 0
	for _, l := range all {
		if p.Filter.shows(l) {
			total++
			count[l.Library]++
		}
	}
	to := p.Filter
	to.Page = 0
	if !to.narrows() {
		to = to.at("") // another library starts from its shelves
	}
	out := []choice{{Name: "All", Path: to.in("").Path(), On: p.Filter.Library == "", Titles: total}}
	for _, name := range names {
		if on := name == p.Filter.Library; on || count[name] > 0 {
			out = append(out, choice{name, to.in(name).Path(), on, count[name]})
		}
	}
	if len(out) == 1 {
		return nil
	}
	return out
}

// choices are what the filter sheet and the chips have.
func (p *titlesPage) choices(all []listed, st supervisor.Status) {
	f := p.Filter
	pick := func(any, now string, options ...option) []option {
		out := []option{{"", any, now == ""}}
		for _, o := range options {
			o.On = o.Value == now
			out = append(out, o)
		}
		return out
	}
	p.States = pick("Any", string(f.Show),
		option{Value: string(needsFix), Name: needsFixing}, option{Value: string(hasWarning), Name: "Has a warning"}, option{Value: string(supervisor.Ready), Name: "Ready to watch"},
		option{Value: string(supervisor.Coming), Name: "On its way"}, option{Value: string(supervisor.Looking), Name: "Still looking"},
		option{Value: string(supervisor.Unaired), Name: "Not out yet"}, option{Value: string(supervisor.Deleted), Name: "Deleted"})
	streams, kept := homes(st.Streams)
	p.Homes = pick("Either", f.In, option{Value: inStreaming, Name: streams.Name}, option{Value: inDownloads, Name: kept.Name})
	// The libraries tell films from shows, when there are any.
	if len(st.Libraries) == 0 || f.Kind != "" {
		p.Kinds = pick("Both", f.Kind, option{Value: "movie", Name: "Films"}, option{Value: "series", Name: "Shows"})
	}
	var genres []option
	for _, l := range all {
		for _, g := range l.Genres {
			if !slices.ContainsFunc(genres, func(o option) bool { return o.Value == g }) {
				genres = append(genres, option{Value: g, Name: g})
			}
		}
	}
	slices.SortFunc(genres, func(a, b option) int { return cmp.Compare(a.Name, b.Name) })
	if len(genres) > 0 || f.Genre != "" {
		p.Genres = pick("Any", f.Genre, genres...)
	}
	named := func(options []option, value string) string {
		if i := slices.IndexFunc(options, func(o option) bool { return o.Value == value }); i >= 0 {
			return options[i].Name
		}
		return value
	}
	without := func(name string, change func(*filter)) {
		to := f
		change(&to)
		to.Page = 0
		p.Chips = append(p.Chips, choice{Name: name, Path: to.Path()})
	}
	if f.Kind != "" {
		without(named(p.Kinds, f.Kind), func(f *filter) { f.Kind = "" })
	}
	if f.Genre != "" {
		without(f.Genre, func(f *filter) { f.Genre = "" })
	}
	if f.Show != "" {
		without(named(p.States, string(f.Show)), func(f *filter) { f.Show = "" })
	}
	if f.In != "" {
		without(named(p.Homes, f.In), func(f *filter) { f.In = "" })
	}
}

// grid lays out titles in the order that was asked for, as many as the page goes.
func (p *titlesPage) grid(name string, on []listed) {
	f := p.Filter
	p.Heading, p.Count = name, len(on)
	by, needs := sorts, f.View == onNeeds
	if needs {
		by = append([]sorting{{"", "Urgency"}, {byName, "Name"}}, sorts[1:]...)
	}
	for _, s := range by {
		to := f
		to.Sort, to.Page = s.sort, 0
		p.Sorts = append(p.Sorts, choice{Name: s.name, Path: to.Path(), On: s.sort == f.Sort})
	}
	slices.SortStableFunc(on, order(f.Sort))
	if needs && f.Sort == "" {
		slices.SortStableFunc(on, byUrgency)
	}
	if n := max(f.Page, 1) * gridTitles; n < len(on) {
		to := f
		to.Page = max(f.Page, 1) + 1
		on, p.More = on[:n], to.Path()
	}
	for i, l := range on {
		c := cell{listed: l, Told: needs}
		if f.Sort == byGenre && (i == 0 || on[i-1].Genre() != l.Genre()) {
			c.Heading = or(l.Genre(), "No genre")
		}
		if f.Sort == byScore && l.Score > 0 {
			c.Rated = strconv.FormatFloat(l.Score, 'f', 1, 64)
		}
		p.Grid = append(p.Grid, c)
	}
}

// homes are where the files of a title for the watchlist are, and of one that is kept.
func homes(streams bool) (watchlist, kept badge) {
	if streams {
		return badge{"tv", "Streamed", ""}, badge{"hard-drive", "On disk", ""}
	}
	return badge{"bookmark", "From the watchlist", ""}, badge{"hard-drive", "Kept", ""}
}

// everyTitle lists each title that has the right name and kind once, newest first, with those that are only in Plex last.
func everyTitle(st supervisor.Status, kept []supervisor.KeptTitle, seen map[int]time.Time, f filter, now time.Time) []listed {
	type key struct {
		kind string
		id   int
	}
	fixes := map[key]string{}
	watchlist, home := homes(st.Streams)
	var out []listed
	for _, r := range st.Health.Refused {
		if r.ID != 0 {
			fixes[key{r.Kind, r.ID}] = fixPath(r.Kind, r.Hash)
			continue
		}
		out = append(out, listed{
			TitleStatus: supervisor.TitleStatus{Kind: r.Kind, Title: r.Name}, placed: marked(onNeeds, "wrench", "Which title is it?", "tone-warn"),
			Initials: initials(r.Name), Fix: fixPath(r.Kind, r.Hash), NoPage: true, Home: home, in: inDownloads,
			Warns: []string{"Which title is it?"},
			has:   func(s supervisor.State) bool { return s == needsFix || s == hasWarning },
		})
	}
	add := func(l listed, has func(supervisor.State) bool) {
		if l.ID != 0 {
			l.Fix = fixes[key{l.Kind, l.ID}]
		}
		if l.Fix != "" {
			l.placed = marked(onNeeds, "wrench", needsFixing, "tone-warn")
		}
		l.Warns = warnings(l.Lacks, l.Blank, l.placed)
		l.has = func(s supervisor.State) bool {
			switch s {
			case needsFix:
				return l.Fix != ""
			case hasWarning:
				return len(l.Warns) > 0
			}
			return has(s)
		}
		out = append(out, l)
	}
	for _, t := range st.Titles {
		l := listed{
			TitleStatus: t, placed: placeOf(t, seen[t.About.TMDB], now), Initials: initials(t.Title), Home: watchlist, in: inStreaming,
			Genres: supervisor.PreviewOf(t.About).Genres, Score: float64(t.About.Score),
			List: newBookmark(t, false, st.Follow, f.Query()),
		}
		if t.Keeping {
			l.in = inDownloads
		}
		add(l, t.Has)
	}
	for _, t := range kept {
		status := supervisor.TitleStatus{Kind: t.Kind, ID: t.ID, Title: t.Title, Added: t.Added, Library: t.Library, State: t.State, Listing: t.Listing, Lacks: t.Lacks, Blank: t.Blank}
		if t.Files > 0 {
			status.State = supervisor.Ready // some of it is here
		}
		add(listed{
			TitleStatus: status, placed: placeOfKept(t, now), List: newBookmark(status, true, st.Follow, f.Query()),
			Initials: initials(t.Title), NoPage: t.OnlyPlex, Key: t.Key, Home: home, Genres: t.Genres, Score: t.Score, Size: t.Size, in: inDownloads,
		}, t.Has)
	}
	out = slices.DeleteFunc(out, func(l listed) bool { return !f.named(l) })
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

// placed is where a title goes on the page.
type placed struct {
	Shelf      string
	Says, Tone string // in a few words
	Mark       *badge // what is unusual about it, for the grid
}

// marked is one whose mark says the same as its line.
func marked(shelf, icon, says, tone string) placed {
	return placed{shelf, says, tone, &badge{icon, says, strings.TrimPrefix(tone, "tone-")}}
}

// placeOf is for a title from the watchlist. seen is when a film was watched.
func placeOf(t supervisor.TitleStatus, seen, now time.Time) placed {
	film := len(t.Seasons) == 0
	next, ready := upNext(t)
	switch {
	case t.Keeping:
		return marked(onWay, "heart", keepingPill.Text, keepingPill.Tone)
	case film && t.State == supervisor.Ready && seen.After(t.Arrived), next == nil && t.Watched != nil && t.Count(supervisor.Ready) > 0,
		finished(t) && t.Has(supervisor.Ready):
		return marked(onFinished, "eye", "Watched", "tone-ok")
	case t.LetGo && !t.Has(supervisor.Coming):
		return placed{Shelf: onRest}
	case film && t.State == supervisor.Ready:
		return placed{onNext, "Ready", "tone-ok", nil}
	case ready != nil && t.Watched == nil && !t.CanStart: // nobody follows how far the user is
		return placed{onNext, plural(t.Count(supervisor.Ready), "episode"), "tone-ok", nil}
	case ready != nil:
		return placed{onNext, fmt.Sprintf("S%02d E%02d", ready.season, ready.Number), "tone-ok", nil}
	case t.Has(supervisor.Coming), t.Has(supervisor.Looking):
		s := getting(supervisor.Details{TitleStatus: t}, now)
		says, tone := s.Name, "tone-data"
		if s.Says != "" && t.Has(supervisor.Coming) { // the shelf says the rest
			says = sentence(s.Says)
		} else if s.Says != "" {
			says += ", " + s.Says
		}
		if s.Mark == "warn" {
			tone = "tone-warn"
		}
		return marked(onWay, s.Icon, says, tone)
	case finished(t) && (film || t.Upcoming == nil):
		return marked(onRest, "eye", "Watched", "tone-ok")
	case t.State == supervisor.Deleted:
		return marked(onRest, "trash-2", "Deleted", "tone-wait")
	case t.State == supervisor.Unaired:
		return marked(onRest, "calendar", comesOut(t.Upcoming, now), "tone-wait")
	}
	return placed{Shelf: onRest}
}

// lately is how long ago a show can have been watched for the user to be in the middle of it.
const lately = 30 * 24 * time.Hour

// placeOfKept is for a title that its app looks after.
func placeOfKept(t supervisor.KeptTitle, now time.Time) placed {
	switch {
	case t.OnlyPlex:
		return marked(onRest, "info", "Only in Plex", "tone-wait")
	case t.Keeping:
		return marked(onWay, "heart", keepingPill.Text, keepingPill.Tone)
	case t.State == supervisor.Coming:
		return marked(onWay, "download", "On its way", "tone-data")
	case t.State == supervisor.Looking && !t.Idle:
		return marked(onWay, "search", "Finding a copy", "tone-data")
	case t.State == supervisor.Looking:
		return marked(onRest, "search", notLooking, "tone-warn")
	case t.State == supervisor.Ready && t.Finished:
		p := marked(onFinished, "eye", "Watched", "tone-ok")
		if t.Missing > 0 {
			p.Mark = &badge{"triangle-alert", without(t.Missing), "warn"}
		}
		return p
	case t.State == supervisor.Ready && now.Sub(t.Watching) < lately:
		p := placed{onNext, "Part-way through", "tone-ok", nil}
		if t.Missing > 0 {
			p.Mark = &badge{"triangle-alert", without(t.Missing), "warn"}
		}
		return p
	case t.State == supervisor.Ready && t.Missing > 0:
		return marked(onRest, "triangle-alert", without(t.Missing), "tone-warn")
	case t.State == supervisor.Unaired:
		var u *supervisor.Upcoming
		if t.Next != nil {
			u = &supervisor.Upcoming{At: *t.Next}
		}
		return marked(onRest, "calendar", comesOut(u, now), "tone-wait")
	}
	return placed{Shelf: onRest}
}
