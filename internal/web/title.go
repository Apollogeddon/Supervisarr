package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// titlePath is the page of a title.
func titlePath(kind string, id int) string {
	return "/title/" + url.PathEscape(kind) + "/" + strconv.Itoa(id)
}

type titlePage struct {
	row
	notices
	Initials string
	Info     info
	Facts    []fact
	Seasons  []season
	Key      []episodeState // the states that its episodes are in
	Lead     string         // where the user is up to, or where a film is
	More     []string       // what else there is to say, a sentence each
	Percent  int
	Known    bool
	Streams  bool // there is a stream to go on watching
	// StreamMode is whether titles are streamed, and not downloaded.
	StreamMode bool
	Events     []events
	Swap       *swapping
	CanSwap    bool
	Starts     []pickable // the episodes of a show that are out, newest first
	Latest     int        // the ID of the first of its latest few, or 0
	Rest       string     // the episodes that getting the whole show adds, or "" when there are none
	Keep       *pill      // when the user keeps it
	KeepSays   string
	IsKept     bool // it's its app's, so the buttons for a stream don't apply
	Waiting    []waiting
	Missing    string      // the label of the button that has its app look for what isn't there, or ""
	OtherCopy  bool        // a download can be replaced by another copy
	Followed   bool        // its app goes on with it for being on the watchlist
	Wants      *seasonPick // what Sonarr gets of a show that is kept, or nil when that can't be chosen here
	Erase      *erase      // what removing it deletes, or nil when it can't be
	Space      *space      // what keeping it takes, or nil when that isn't known
}

// seasonPick is the choice of what Sonarr gets of a show.
type seasonPick struct {
	Seasons []wantedSeason
	New     bool
}

type wantedSeason struct {
	Number int
	Has    string
	On     bool
}

func newWants(d supervisor.Details) *seasonPick {
	if d.Wants == nil || d.NotLive {
		return nil
	}
	out := &seasonPick{New: d.Wants.New}
	for _, s := range d.Wants.Seasons {
		has := fmt.Sprintf("You have %d of %s", s.Here, plural(s.Out, "episode"))
		switch s.Here {
		case s.Out:
			has = "You have all " + strconv.Itoa(s.Out)
			if s.Out == 1 {
				has = "You have it"
			}
		case 0:
			has = plural(s.Out, "episode") + ", none here"
		}
		out.Seasons = append(out.Seasons, wantedSeason{s.Number, has, s.On})
	}
	return out
}

// latestFew is how many episodes the latest few are.
const latestFew = 3

// pickable is an episode that can be picked from a list.
type pickable struct {
	ID   int
	Name string
}

// erase is what goes when a title is removed.
type erase struct {
	Kind, Title string
	ID          int
	Files       string
}

func newErase(d supervisor.Details) *erase {
	if d.NotLive || d.Removing {
		return nil
	}
	files := "Its files"
	if d.Streams && !d.Kept {
		files = "Its streams, which take little space"
	} else if d.OnDisk > 0 {
		files += ", " + sizeOf(d.OnDisk)
	}
	return &erase{d.Kind, d.Title, d.ID, files}
}

type fact struct{ Name, Value string }

type season struct {
	Number   int
	Episodes []episode
	Rest     string // the episodes that getting all of it adds, or ""
}

type episode struct {
	Number int
	State  supervisor.State
	About  string
	Start  *start // when it can be started from
}

// start is the episode that the dialog asks about.
type start struct {
	ID    int
	Name  string
	Swaps bool // whether there is a copy to swap
	Only  bool // whether that is all there is to do with it
}

type episodeState struct {
	State supervisor.State
	Name  string
}

// episodeStates is every state of an episode, in the order that the key lists them.
var episodeStates = []episodeState{
	{supervisor.Ready, "Ready"},
	{supervisor.Stuck, "Needs fixing"},
	{supervisor.Coming, "On its way"},
	{supervisor.Looking, "Still looking"},
	{supervisor.Later, "For later"},
	{supervisor.Deleted, "Deleted"},
	{supervisor.Past, "Before where you're up to"},
	{supervisor.Unaired, "Not out yet"},
	{supervisor.Skipped, "Not being fetched"},
}

func (h *handler) title(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		h.fail(w, http.StatusNotFound, gone("Titles"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	d, err := h.source.Details(ctx, r.PathValue("kind"), id)
	if errors.Is(err, supervisor.ErrUnknownTitle) {
		d, err = h.source.Kept(ctx, r.PathValue("kind"), id)
	}
	switch {
	case errors.Is(err, supervisor.ErrUnknownTitle):
		h.fail(w, http.StatusNotFound, gone("Titles"))
	case err != nil:
		h.log.Error("could not load a title", "path", r.URL.Path, "err", err)
		why := noAnswer(appOf(r.PathValue("kind")))
		why.Tab, why.Path, why.Link = "Titles", r.URL.Path, "Try again"
		h.fail(w, http.StatusBadGateway, why)
	default:
		h.hideSecrets(d.History)
		if d.Swap != nil {
			for i := range d.Swap.Rows {
				d.Swap.Rows[i].Why = h.source.Redact(d.Swap.Rows[i].Why) // it can have what the app answered
			}
		}
		for i := range d.Waiting {
			h.redactWaiting(&d.Waiting[i])
		}
		h.render(w, http.StatusOK, "title", newTitlePage(d, r.URL.Query().Get("done"), h.now()))
	}
}

func newTitlePage(d supervisor.Details, done string, now time.Time) titlePage {
	erases, trial := newErase(d), d.NotLive
	d.NotLive = d.NotLive || d.Removing // or its buttons would do things to it still
	p := titlePage{
		Erase: erases,
		row:   newRow(d.TitleStatus, "", now), notices: notices{DryRun: d.DryRun, Notice: doneNotice(done)},
		Initials: initials(d.Title), Info: infoOf(d.About), Facts: newFacts(d, now),
	}
	if trial {
		p.Trial = &notLiveYet
	}
	p.StreamMode, p.Streams = d.Streams, d.Streams && d.Has(supervisor.Ready)
	p.Keep, p.KeepSays = newKeep(d)
	p.Space = newSpace(d.Room)
	p.Percent, p.Known = percent(d.Download)
	if !d.Kept {
		p.Lead, p.More = newLead(d.TitleStatus, now)
	} else {
		p.IsKept = true
		p.Lead, p.More = keptLead(d, now)
		p.Followed = d.Follow != nil && !d.Idle && !d.NotLive
		if p.Followed {
			p.More = append(p.More, followSays(d))
		}
	}
	if d.Removing {
		p.Lead, p.More, p.Keep = "Being removed. It's gone after the next check.", nil, nil
	}
	p.Wants = newWants(d)
	p.Swap = newSwapping(d, now)
	free := !d.NotLive && (p.Swap == nil || p.Swap.Over)
	// A download of a title that is kept has a button of its own for that.
	p.CanSwap = free && d.CanSwap() && (!d.Kept || d.Has(supervisor.Ready))
	for _, w := range d.Waiting {
		one := newWaiting(w, d.NotLive)
		if free && d.Kept && !w.Refused && !w.Working {
			one.Copies, p.OtherCopy = fixPath(w.Kind, w.Hash)+"/copies", true
		}
		p.Waiting = append(p.Waiting, one)
	}
	if d.Kept && d.Missing > 0 && free {
		if p.Missing = "Look for it now"; d.Kind != "movie" {
			p.Missing = "Get missing episodes"
		}
	}
	canStart := d.CanStart && !d.NotLive
	total := 0
	for _, s := range d.Seasons {
		out := season{Number: s.Number}
		if n := rest(s); n > 0 && canStart && !d.Keeping {
			total += n
			out.Rest = several(n, "episode")
		}
		for _, e := range s.Episodes {
			square := newEpisode(e, episodeStates, now)
			this := pickable{e.ID, strings.TrimSuffix(fmt.Sprintf("Season %d, episode %d: %s", s.Number, e.Number, e.Title), ": ")}
			if canStart && e.State != supervisor.Unaired {
				p.Starts = append(p.Starts, this)
				square.Start = &start{ID: e.ID, Name: fmt.Sprintf("season %d, episode %d", s.Number, e.Number), Swaps: p.CanSwap && (e.State == supervisor.Ready || e.State == supervisor.Coming)}
			}
			if d.Kept && p.CanSwap && e.State == supervisor.Ready {
				square.Start = &start{ID: e.ID, Only: true}
			}
			out.Episodes = append(out.Episodes, square)
		}
		p.Seasons = append(p.Seasons, out)
	}
	if total > 0 {
		p.Rest = several(total, "episode")
	}
	slices.Reverse(p.Starts)
	if len(p.Starts) > latestFew {
		p.Latest = p.Starts[latestFew-1].ID
	}
	for _, s := range episodeStates {
		if d.Count(s.State) > 0 {
			p.Key = append(p.Key, s)
		}
	}
	p.Events = newEvents(d.History, now)
	return p
}

// rest is how many episodes of a season are out, but neither here nor being fetched.
func rest(s supervisor.Season) int {
	n := 0
	for _, e := range s.Episodes {
		if slices.Contains([]supervisor.State{supervisor.Later, supervisor.Past, supervisor.Deleted}, e.State) {
			n++
		}
	}
	return n
}

// newLead says where a title is up to, with what matters most first.
func newLead(t supervisor.TitleStatus, now time.Time) (lead string, more []string) {
	if len(t.Seasons) == 0 {
		lead = where(t, "", now) + "."
		if t.Runtime > 0 {
			more = append(more, "Film, "+short(time.Duration(t.Runtime)*time.Minute))
		}
		if t.State == supervisor.Deleted {
			more = append(more, "It isn't fetched again unless you ask.")
		}
	} else {
		lead = upTo(t, now)
		if n := t.Count(supervisor.Coming); n > 0 && !strings.Contains(lead, "way") {
			more = append(more, onItsWay(t)+".")
		}
		if u := t.Upcoming; u != nil && u.Episode > 0 && !strings.Contains(lead, "comes") {
			more = append(more, sentence(place{u.Season, supervisor.Episode{Number: u.Episode}}.String())+" comes out "+strings.TrimPrefix(comesOut(u, now), "Out ")+".")
		}
	}
	if t.CanSearch() && (t.Reason != "" || t.NoIndexer) {
		if part := missing(t); part != "" && !t.NoIndexer {
			more = append(more, "Can't find "+part+" yet.")
		}
		more = append(more, problem(t)+" "+looksAgain(t, now))
	}
	return lead, more
}

// upTo says which episode of a show is next, and whether it can be watched.
func upTo(t supervisor.TitleStatus, now time.Time) string {
	next, ready := upNext(t)
	switch {
	case next == nil && t.Count(supervisor.Deleted) > 0 && t.Watched == nil:
		return "You deleted what there was. It isn't fetched again unless you ask."
	case next == nil:
		return "You're up to date."
	case ready != nil && (next != ready || t.Watched == nil):
		return toWatch(t) + "."
	case ready != nil:
		return toWatch(t) + ", and it's ready."
	}
	name := sentence(next.String())
	switch next.State {
	case supervisor.Coming:
		if how := progress(t.Download, ""); how != "" {
			return name + " is next. It's on its way, " + how + "."
		}
		return name + " is next. It's on its way."
	case supervisor.Looking:
		return name + " is next, but isn't here yet."
	case supervisor.Unaired:
		if t.Watched != nil && next.Aired != nil {
			return "You're up to date. The next one comes out " + strings.TrimPrefix(comesOut(&supervisor.Upcoming{At: *next.Aired}, now), "Out ") + "."
		}
		return comesOut(t.Upcoming, now) + "."
	}
	return name + " is next. It's fetched closer to when you need it."
}

// keptLead says what there is of a title that is kept.
func keptLead(d supervisor.Details, now time.Time) (lead string, more []string) {
	app := appOf(d.Kind)
	if d.Kind == "movie" {
		switch d.State {
		case supervisor.Ready:
			lead = "Ready to watch."
		case supervisor.Coming:
			lead = "On its way."
		case supervisor.Unaired:
			lead = comesOut(d.Upcoming, now) + "."
		default:
			if lead = app + " is looking for it."; d.Idle {
				lead = app + " isn't looking for it."
			}
		}
		if d.Runtime > 0 {
			more = append(more, "Film, "+short(time.Duration(d.Runtime)*time.Minute))
		}
		return lead, more
	}
	ready, out := d.Count(supervisor.Ready), 0
	for _, s := range d.Aired() {
		out += len(s.Episodes)
	}
	switch {
	case out == 0:
		lead = "Nothing is out yet."
	case ready == out:
		lead = "You have every episode that is out."
	default:
		lead = fmt.Sprintf("You have %d of the %s that are out.", ready, plural(out, "episode"))
	}
	if n := d.Count(supervisor.Looking); n > 0 {
		more = append(more, app+" is looking for "+several(n, "episode")+".")
	}
	if u := d.Upcoming; u != nil {
		more = append(more, sentence(place{u.Season, supervisor.Episode{Number: u.Episode}}.String())+" comes out "+strings.TrimPrefix(comesOut(u, now), "Out ")+".")
	}
	return lead, more
}

// followSays says why an app goes on with a title.
func followSays(d supervisor.Details) string {
	if d.Follow.Finished {
		return "It left your watchlist, but you'd seen all of it, so it's still followed."
	}
	return "It's followed while it's on your watchlist."
}

// newKeep says how keeping a title is going, or nothing when the user doesn't keep it.
func newKeep(d supervisor.Details) (*pill, string) {
	switch {
	case d.Kept && !d.Keeping:
		return &keptPill, appOf(d.Kind) + " looks after it from here."
	case d.Kept && len(d.Waiting) > 0:
		return &keepingPill, "It's being downloaded for good."
	case d.Kept && d.Kind == "movie":
		return &keepingPill, "Radarr downloads it for good as soon as it finds it."
	case d.Kept:
		return &keepingPill, "Sonarr downloads its episodes for good as it finds them."
	case d.Keeping:
		return &keepingPill, "It's downloaded for good, starting in the next check."
	}
	return nil, ""
}

func newEpisode(e supervisor.Episode, states []episodeState, now time.Time) episode {
	i := slices.IndexFunc(states, func(s episodeState) bool { return s.State == e.State })
	parts := []string{fmt.Sprintf("Episode %d", e.Number)}
	if e.Title != "" {
		parts[0] += ": " + e.Title
	}
	parts = append(parts, states[i].Name)
	if e.Aired != nil {
		verb := "aired"
		if e.Aired.After(now) {
			verb = "airs"
		}
		parts = append(parts, verb+" "+e.Aired.In(now.Location()).Format("2 January 2006"))
	}
	return episode{Number: e.Number, State: e.State, About: strings.Join(parts, ", ")}
}

// counts says how many episodes are in each state.
func counts(t supervisor.TitleStatus) string {
	var parts []string
	for _, c := range []struct {
		state supervisor.State
		words string
	}{
		{supervisor.Ready, "ready"},
		{supervisor.Stuck, "to fix"},
		{supervisor.Coming, "on the way"},
		{supervisor.Looking, "to find"},
		{supervisor.Later, "for later"},
		{supervisor.Deleted, "deleted"},
		{supervisor.Past, "before where you are"},
	} {
		if n := t.Count(c.state); n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, c.words))
		}
	}
	return strings.Join(parts, ", ")
}

func newFacts(d supervisor.Details, now time.Time) []fact {
	var out []fact
	add := func(name, value string) {
		if value != "" {
			out = append(out, fact{name, value})
		}
	}
	if words := counts(d.TitleStatus); words != "" {
		add("Episodes", words)
	}
	if d.Runtime > 0 {
		add("Length", short(time.Duration(d.Runtime)*time.Minute))
	}
	if w := d.Watched; w != nil {
		add("Last watched", fmt.Sprintf("Season %d, episode %d", w.Season, w.Episode))
	}
	quality := d.Quality
	if d.Grab != nil && quality == "" {
		quality = d.Grab.Quality
	}
	add("Quality", quality)
	add("Size", sizeOf(d.Size))
	if d.CanSearch() && !d.Kept {
		add("Looking for", span(now.Sub(d.Since)))
		if d.Reason != "" {
			add("Last search", sentence(strings.TrimPrefix(lastSearch(d.TitleStatus), "Last search: ")))
		}
	}
	if d.Grab != nil {
		add("Chosen", ago(now.Sub(d.Grab.At)))
		add("Seeders when chosen", strconv.Itoa(d.Grab.Seeders))
	}
	if d.Took > 0 {
		add("Took to arrive", short(d.Took))
	}
	if u := d.Upcoming; u != nil {
		when := day(u.At, now)
		if u.At.Sub(now) > 300*24*time.Hour {
			when = u.At.In(now.Location()).Format("2 January 2006")
		}
		if u.Episode > 0 {
			when += fmt.Sprintf(", season %d episode %d", u.Season, u.Episode)
		}
		add("Next out", when)
	}
	if d.Grab != nil {
		add("Latest release", d.Grab.Release)
	}
	return out
}
