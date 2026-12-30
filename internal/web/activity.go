package web

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// events is what happened on one day, newest first.
type events struct {
	Day  string
	List []event
}

// event is something supervisarr did, or the same thing that it did to several episodes.
type event struct {
	Before, Title, After string // the sentence, with the title apart
	Path                 string // of the title's page, or "" when there is none
	At                   string
	last                 time.Time // when it last did it
	Key                  string    // the same each time the page is drawn
	Why                  []why
	same                 same
	of                   *episodesOf
}

type why struct{ At, Text string }

// Preview reports whether it's only what supervisarr would do.
func (e event) Preview() bool { return e.same.dry }

// What is the whole sentence.
func (e event) What() string { return e.Before + e.Title + e.After }

// same is what decisions have in common to be one event.
type same struct {
	action, kind, title string
	dry                 bool
}

// link gives the events the paths of their titles. Nothing says which one is meant when two have the
// same name.
func link(days []events, pages []supervisor.Page) {
	type name struct{ kind, title string }
	paths := map[name]string{}
	for _, p := range pages {
		n := name{p.Kind, p.Title}
		if _, twice := paths[n]; twice {
			paths[n] = ""
			continue
		}
		paths[n] = titlePath(p.Kind, p.ID)
	}
	for _, day := range days {
		for i, e := range day.List {
			day.List[i].Path = paths[name{e.same.kind, e.same.title}]
		}
	}
}

// said is what each action did, and what it would do in a dry run. %s is the title, and {app} the one that has it.
var said = map[string][2]string{
	"add movie":           {"Added %s from your watchlist", "Would add %s from your watchlist"},
	"add show":            {"Added %s from your watchlist", "Would add %s from your watchlist"},
	"not add":             {"Didn't add %s again, as it was deleted in {app}", "Wouldn't add %s again, as it was deleted in {app}"},
	"unlist":              {"Took %s off your watchlist", "Would take %s off your watchlist"},
	"delete":              {"Removed %s and its files", "Would remove %s and its files"},
	"delete files":        {"Removed files of %s", "Would remove files of %s"},
	"undo":                {"Took %s off your watchlist again", "Would take %s off your watchlist"},
	"request":             {"Put %s on your watchlist", "Would put %s on your watchlist"},
	"remove movie":        {"Let go of %s, as it left your watchlist", "Would let go of %s, as it left your watchlist"},
	"remove show":         {"Let go of %s, as it left your watchlist", "Would let go of %s, as it left your watchlist"},
	"let go":              {"Let go of %s, as it left your watchlist", "Would let go of %s, as it left your watchlist"},
	"go on with":          {"Went on with %s, as it's on your watchlist again", "Would go on with %s, as it's on your watchlist again"},
	"label":               {"Told {app} which copy of %s you have", "Would tell {app} which copy of %s you have"},
	"grab":                {"Started getting %s", "Would get %s"},
	"wait":                {"Couldn't find %s yet", "Couldn't find %s yet"},
	"import":              {"Got %s from a download you already had", "Would get %s from a download you already have"},
	"download":            {"Started getting %s from a download you already had", "Would get %s from a download you already have"},
	"choose":              {"Picked which episodes of %s to get", "Would pick which episodes of %s to get"},
	"give up on":          {"Gave up on a collection that should have had %s", "Would give up on a collection that should have %s"},
	"clear":               {"Tidied up after %s", "Would tidy up after %s"},
	"match":               {"Added a download of %s, as you matched its files", "Would add a download of %s, as you matched its files"},
	"remove download":     {"Removed a download of %s", "Would remove a download of %s"},
	"keep":                {"Started keeping %s for good", "Would keep %s for good"},
	"save":                {"Started saving your copy of %s", "Would save your copy of %s"},
	"not save":            {"Couldn't keep your copy of %s, so another is downloading", "Would download another copy of %s"},
	"not keep":            {"Couldn't keep %s, as there isn't enough free space", "Wouldn't keep %s, as there isn't enough free space"},
	"stream again":        {"Made %s a stream again", "Would make %s a stream again"},
	"not stream again":    {"Went on keeping %s, as it couldn't be streamed", "Would go on keeping %s"},
	"get again":           {"Asked for what is missing of %s", "Would ask for what is missing of %s"},
	"choose seasons":      {"Changed what Sonarr gets of %s", "Would change what Sonarr gets of %s"},
	"follow":              {"Started following %s, as it's on your watchlist", "Would follow %s, as it's on your watchlist"},
	"go on following":     {"Kept following %s, though it left your watchlist", "Would keep following %s, though it left your watchlist"},
	"mark watched":        {"Marked %s as watched", "Would mark %s as watched"},
	"mark unwatched":      {"Marked %s as unwatched", "Would mark %s as unwatched"},
	"stop following":      {"Stopped following %s", "Would stop following %s"},
	"swap":                {"Dropped a copy of %s, to find another", "Would drop a copy of %s, to find another"},
	"replace":             {"Swapped %s for another copy", "Would swap %s for another copy"},
	"get picked":          {"Got the copy of %s that you picked", "Would get the copy of %s that you picked"},
	"not get picked":      {"Couldn't get the copy of %s that you picked", "Wouldn't get the copy of %s that you picked"},
	"stop picked":         {"Stopped getting the copy of %s that you picked", "Would stop getting the copy of %s that you picked"},
	"not swap":            {"Kept your copy of %s, as the new one didn't work", "Would keep your copy of %s"},
	"stop swap":           {"Stopped swapping %s", "Would stop swapping %s"},
	"lose":                {"Lost a copy of %s", "Would lose a copy of %s"},
	"remove stream":       {"Removed the old stream of %s", "Would remove the old stream of %s"},
	"remove old":          {"Removed an old download of %s", "Would remove an old download of %s"},
	"look for swap":       {"Started looking for another copy of %s", "Would look for another copy of %s"},
	"wait to swap":        {"Couldn't find another copy of %s yet", "Couldn't find another copy of %s yet"},
	"turn down":           {"Turned down a copy of %s, to find another", "Would turn down a copy of %s, to find another"},
	"unmonitor":           {"Stopped {app} fetching %s by itself", "Would stop {app} fetching %s by itself"},
	"stop fetching":       {"Stopped looking for %s, as you deleted it", "Would stop looking for %s, as you deleted it"},
	"use hard links":      {"Turned on hard links in %s", "Would turn on hard links in %s"},
	"keep offline titles": {"Stopped Plex emptying the trash on %s", "Would stop Plex emptying the trash on %s"},
	"stop scans":          {"Stopped Plex reading whole files for %s", "Would stop Plex reading whole files for %s"},
	"use ratings":         {"Changed whose ratings Plex uses in %s", "Would change whose ratings Plex uses in %s"},
	"use language":        {"Changed the language of %s in Plex", "Would change the language of %s in Plex"},
	"create library":      {"Created the library %s in Plex", "Would create the library %s in Plex"},
	"allow deleting":      {"Let you delete titles in Plex, on %s", "Would let you delete titles in Plex, on %s"},
	"show discover":       {"Turned on Discover and its search for %s", "Would turn on Discover and its search for %s"},
	"hide channels":       {"Hid Plex's own films, shows and channels for %s", "Would hide Plex's own films, shows and channels for %s"},
	// These are no longer done, but the log still has them for a while.
	"pick":            {"Added %s to your rows in Plex", "Would add %s to your rows in Plex"},
	"pass over":       {"Passed over %s for your rows in Plex", "Would pass over %s for your rows in Plex"},
	"take over":       {"Made %s one of your titles", "Would make %s one of your titles"},
	"drop pick":       {"Removed %s, as you didn't play it", "Would remove %s, as you didn't play it"},
	"stop suggesting": {"Stopped suggesting %s, as you deleted it", "Would stop suggesting %s, as you deleted it"},
	"create row":      {"Added the row %s to Plex", "Would add the row %s to Plex"},
	"remove row":      {"Removed the empty row %s from Plex", "Would remove the empty row %s from Plex"},
}

// newEvents puts decisions in the user's words. Those about episodes of one show on one day are one
// event, and so is looking for the same title time after time, until a copy of it is dropped: what comes
// after that is another try.
func newEvents(decisions []store.Decision, now time.Time) []events {
	var out []events
	for _, d := range decisions {
		at := d.At.In(now.Location())
		name := past(at, now)
		if len(out) == 0 || out[len(out)-1].Day != name {
			out = append(out, events{Day: name})
		}
		today := &out[len(out)-1]
		title, part := episodesIn(d)
		a := same{d.Action, d.Kind, title, d.DryRun}
		reason := why{at.Format("3:04 pm"), d.Reason}
		merges := slices.Contains([]string{"wait", "grab", "import", "download", "wait to swap"}, d.Action)
		i := -1
		if merges {
			i = sameTry(today.List, a)
		}
		if i < 0 {
			key := at.Format("2006-01-02 ") + strings.Join([]string{d.Action, d.Kind, title}, " ")
			if !merges {
				key += at.Format(" 15:04:05")
			}
			today.List = append(today.List, event{At: reason.At, last: at, same: a, Key: key, of: &episodesOf{seasons: map[int]map[int]bool{}}})
			i = len(today.List) - 1
		}
		e := &today.List[i]
		if reason.Text != "" {
			e.Why = append(e.Why, reason)
		}
		e.of.add(part)
		e.Before, e.After = around(a, e.of)
		e.Title = title
	}
	for _, day := range out {
		// Counted from the oldest, so that a key stays the same when something newer comes on top.
		times := map[string]int{}
		for i := len(day.List) - 1; i >= 0; i-- {
			key := day.List[i].Key
			if times[key]++; times[key] > 1 {
				day.List[i].Key += fmt.Sprintf(" (%d)", times[key])
			}
		}
	}
	return out
}

// sameTry returns the event that something older is part of, or -1 when there is none, or when a copy
// of the title was dropped in between. The list is newest first.
func sameTry(list []event, a same) int {
	for i := len(list) - 1; i >= 0; i-- {
		e := list[i].same
		if e == a {
			return i
		}
		if (e.action == "turn down" || e.action == "swap") && e == (same{e.action, a.kind, a.title, a.dry}) {
			return -1
		}
	}
	return -1
}

// around is what the sentence says before and after the title.
func around(a same, of *episodesOf) (before, after string) {
	form, ok := said[a.action]
	if !ok {
		form = [2]string{sentence(a.action) + ": %s", "Would " + a.action + ": %s"}
	}
	i := 0
	if a.dry {
		i = 1
	}
	before, after, _ = strings.Cut(strings.Replace(form[i], "{app}", appOf(a.kind), 1), "%s")
	return before + of.which(), after
}

// past names a day that is over.
func past(at, now time.Time) string {
	switch at.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
		return "Today"
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return "Yesterday"
	}
	if at.Year() != now.Year() {
		return at.Format("2 January 2006")
	}
	return at.Format("Monday 2 January")
}

var (
	oneEpisode = regexp.MustCompile(`^(.+) S(\d+)E(\d+)$`)
	// inRelease finds S02, S02E07, S02E07-E08 and S02E07E08 in the name of a release.
	inRelease = regexp.MustCompile(`(?i)\bS(\d{1,2})(?:E(\d{1,3})(?:(?:-E?|E)(\d{1,3}))?)?\b`)
	// moreSeasons is a release that holds several of them.
	moreSeasons = regexp.MustCompile(`(?i)\bS\d{1,2}-S?\d{1,2}\b`)
	onlySome    = regexp.MustCompile(`for (\d+) of its (\d+) episodes`)
)

// some is the part of a show that a decision is about. The zero value is all of it, or unknown.
type some struct {
	season      int
	first, last int // 0 for the whole season
	count       int // how many episodes of the season, when only that is known
}

// episodesIn returns the title without its episode, and which episodes a decision is about. That of a
// grab is only in the name of the release.
func episodesIn(d store.Decision) (string, some) {
	number := func(s string) int { n, _ := strconv.Atoi(s); return n }
	if m := oneEpisode.FindStringSubmatch(d.Title); m != nil && d.Kind != "movie" {
		return m[1], some{season: number(m[2]), first: number(m[3]), last: number(m[3])}
	}
	if d.Action != "grab" || d.Kind != "series" || moreSeasons.MatchString(d.Reason) {
		return d.Title, some{}
	}
	m := inRelease.FindStringSubmatch(d.Reason)
	if m == nil {
		return d.Title, some{}
	}
	out := some{season: number(m[1]), first: number(m[2]), last: number(m[2])}
	if to := number(m[3]); to > out.first {
		out.last = to
	}
	if of := onlySome.FindStringSubmatch(d.Reason); of != nil && (out.first == 0 || number(of[1]) != out.last-out.first+1) {
		out = some{season: out.season, count: number(of[1])}
	}
	return d.Title, out
}

// episodesOf gathers the episodes of a show that an event is about.
type episodesOf struct {
	seasons map[int]map[int]bool // an empty one is a whole season
	counts  map[int]int
	whole   bool
}

func (e *episodesOf) add(p some) {
	switch {
	case p.season == 0:
		e.whole = true
		return
	case p.count > 0:
		if e.counts == nil {
			e.counts = map[int]int{}
		}
		if e.counts[p.season] != 0 {
			p.count = -1 // some may be the same ones
		}
		e.counts[p.season] = p.count
		return
	}
	in, ok := e.seasons[p.season]
	if p.first == 0 || ok && len(in) == 0 {
		e.seasons[p.season] = map[int]bool{}
		return
	}
	if !ok {
		in = map[int]bool{}
		e.seasons[p.season] = in
	}
	for n := p.first; n <= p.last; n++ {
		in[n] = true
	}
}

// which names the episodes, for the show to come after.
func (e *episodesOf) which() string {
	if e.whole {
		return ""
	}
	var parts []string
	numbers := map[int]bool{}
	for n := range e.seasons {
		numbers[n] = true
	}
	for n := range e.counts {
		numbers[n] = true
	}
	var order []int
	for n := range numbers {
		order = append(order, n)
	}
	slices.Sort(order)
	for _, n := range order {
		in, named := e.seasons[n]
		switch {
		case named && len(in) == 0:
			parts = append(parts, fmt.Sprintf("season %d", n))
		case e.counts[n] < 0 || e.counts[n] > 0 && named:
			parts = append(parts, fmt.Sprintf("episodes from season %d", n))
		case e.counts[n] > 0:
			parts = append(parts, fmt.Sprintf("%s from season %d", several(e.counts[n], "episode"), n))
		default:
			parts = append(parts, fmt.Sprintf("season %d, %s", n, episodeNumbers(in)))
		}
	}
	return and(parts) + " of "
}

func episodeNumbers(in map[int]bool) string {
	var list []int
	for n := range in {
		list = append(list, n)
	}
	slices.Sort(list)
	if len(list) == 1 {
		return fmt.Sprintf("episode %d", list[0])
	}
	if n := len(list); n > 2 && list[n-1]-list[0] == n-1 {
		return fmt.Sprintf("episodes %d to %d", list[0], list[n-1])
	}
	var names []string
	for _, n := range list {
		names = append(names, strconv.Itoa(n))
	}
	return "episodes " + and(names)
}
