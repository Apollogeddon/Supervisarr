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

	"github.com/Apollogeddon/supervisarr/internal/arr"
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
	Copy     string // the quality and size of what is there, or ""
	Speaks   string // the languages of what is there, or "" when they aren't known or differ by season
	Note     string // what isn't plain from the steps, or ""
	Found    *found // the release it came from
	Seasons  []season
	Key      []episodeState // the states that its episodes are in
	Badges   []badge
	Journey  []step
	Percent  int
	Known    bool
	Streams  bool // there is a stream to go on watching
	// StreamMode is whether titles are streamed, and not downloaded.
	StreamMode bool
	Events     []events
	Swap       *swapping
	CanSwap    bool
	CanPick    bool       // it waits for something, which the user can pick a copy of
	Starts     []pickable // the episodes of a show that are out, newest first
	Marks      []pickable // the episodes that can be marked as watched, in order
	MarksIn    []int      // their seasons
	MarkAt     int        // the ID of the first that isn't watched, or 0
	Finished   bool       // all that is out was watched
	Latest     int        // the ID of the first of its latest few, or 0
	Rest       string     // the episodes that getting the whole show adds, or "" when there are none
	IsKept     bool       // it's its app's, so the buttons for a stream don't apply
	Waiting    []waiting
	Missing    string      // the label of the button that has its app look for what isn't there, or ""
	OtherCopy  bool        // a download can be replaced by another copy
	Followed   bool        // its app goes on with it for being on the watchlist
	Wants      *seasonPick // what Sonarr gets of a show that is kept, or nil when that can't be chosen here
	PreviewHow string      // how to turn on following, while that is only a preview
	Fix        string      // the page that deals with a download of it, or ""
	Main       []string    // the buttons that are most likely wanted, and Others the rest
	Others     []string
	Urgent     bool   // the first of them is what the title waits for
	Space      *space // what keeping it takes, or nil when that isn't known
	Erase      *erase // what removing it deletes, or nil when it can't be
	List       *bookmark
	CanSelect  bool     // several episodes can be picked at once
	Doing      string   // what is being done to the whole title, in place of buttons
	Off        *keepOff // what turning Keep off does, or nil when it can't be
	OffWhy     string   // why that didn't work, or why the copy that was there isn't kept
	Turning    bool     // whether it's going on
	Saves      bool     // whether keeping it can keep the copy that is there
	Saving     bool     // whether that is going on
}

// found is the release that was chosen last, and how that went.
type found struct{ Release, How string }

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

type season struct {
	Number   int
	Speaks   string // its languages, when those of the seasons differ
	Episodes []episode
	Rest     string // the episodes that getting all of it adds, or ""
}

type episode struct {
	Number int
	State  supervisor.State
	Ticked bool // a watched one that is shown as something else
	About  string
	Open   *opened     // what pressing it shows, or nil
	Pick   *selectable // for what is done with several at once, or nil
}

// opened is what the dialog about an episode has.
type opened struct {
	At          string // of the episode, in the address it loads from
	Name, About string
	Starts      bool   // whether it can be started from
	Swaps       bool   // whether there is a copy to swap
	Picks       bool   // whether a copy can be picked, as there is none
	Blank       string // why it might not play, or ""
	Marks       string // watch or unwatch, or "" when it can be marked as neither
}

type episodeState struct {
	State supervisor.State
	Name  string
}

// seen is how an episode is shown that was watched, unless something is going on with it, and empty how one is
// whose file has nothing to watch.
const (
	seen  supervisor.State = "seen"
	empty supervisor.State = "blank"
)

// mightNot is what there is to say about a title or an episode with such a file, and blanks why.
const mightNot = "Might not play"

var blanks = map[supervisor.Blank]string{
	supervisor.NoVideo:   "No picture or sound found in the file",
	supervisor.NoPicture: "No picture found in the file",
}

func shownAs(e supervisor.Episode) supervisor.State {
	if (e.Blank != "" || len(e.Lacks) > 0) && e.State == supervisor.Ready {
		return empty
	}
	if e.Seen && slices.Contains([]supervisor.State{supervisor.Ready, supervisor.Past, supervisor.Deleted, supervisor.Skipped, supervisor.Later}, e.State) {
		return seen
	}
	return e.State
}

// episodeStates is every state of an episode, in the order that the key lists them.
var episodeStates = []episodeState{
	{seen, "Watched"},
	{supervisor.Ready, "Ready"},
	{empty, "Has a warning"},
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
	case err != nil && wentAway(r):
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
		if d.Off != nil {
			d.Off.Why = h.source.Redact(d.Off.Why)
		}
		for i := range d.Waiting {
			h.redactWaiting(&d.Waiting[i])
		}
		h.render(w, http.StatusOK, "title", newTitlePage(d, r.URL.Query().Get("done"), h.now()))
	}
}

// episodeInfo is what the dialog about an episode says.
type episodeInfo struct{ Rating, Overview string }

// episode draws what the dialog about an episode loads once it's open.
func (h *handler) episode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	number, err2 := strconv.Atoi(r.PathValue("episode"))
	if err != nil || err2 != nil {
		h.drawEpisode(w, r, "Sonarr", supervisor.EpisodeInfo{}, supervisor.ErrUnknownTitle)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	e, err := h.source.EpisodeInfo(ctx, id, number)
	h.drawEpisode(w, r, "Sonarr", e, err)
}

// plexEpisode is episode for a show that isn't in Sonarr.
func (h *handler) plexEpisode(w http.ResponseWriter, r *http.Request) {
	season, err := strconv.Atoi(r.PathValue("season"))
	number, err2 := strconv.Atoi(r.PathValue("episode"))
	if err != nil || err2 != nil {
		h.drawEpisode(w, r, "Plex", supervisor.EpisodeInfo{}, supervisor.ErrUnknownTitle)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	e, err := h.source.PlexEpisodeInfo(ctx, r.PathValue("id"), season, number)
	h.drawEpisode(w, r, "Plex", e, err)
}

func (h *handler) drawEpisode(w http.ResponseWriter, r *http.Request, app string, e supervisor.EpisodeInfo, err error) {
	switch {
	case errors.Is(err, supervisor.ErrUnknownTitle):
		h.render(w, http.StatusNotFound, "episode-info", episodeInfo{Overview: "supervisarr doesn't know this episode."})
	case err != nil && wentAway(r):
	case err != nil:
		h.log.Error("could not load an episode", "path", r.URL.Path, "err", err)
		h.render(w, http.StatusOK, "episode-info", episodeInfo{Overview: app + " didn't answer. Close this and try again in a moment."})
	default:
		out := episodeInfo{Overview: or(e.Overview, "No description yet.")}
		if e.Score > 0 {
			out.Rating = fmt.Sprintf("Rated %.1f", e.Score)
		}
		h.render(w, http.StatusOK, "episode-info", out)
	}
}

func newTitlePage(d supervisor.Details, done string, now time.Time) titlePage {
	erases, trial := newErase(d), d.NotLive
	d.NotLive = d.NotLive || d.Removing // or its buttons would do things to it still
	p := titlePage{
		Erase: erases,
		row:   newRow(d.TitleStatus), notices: notices{DryRun: d.DryRun, Notice: doneNotice(done)},
		Initials: initials(d.Title), Info: infoOf(d.About), Badges: badges(d), Journey: journey(d, now),
	}
	if trial {
		p.Trial = &notLiveYet
	}
	p.StreamMode, p.Streams = d.Streams, d.Streams && d.Has(supervisor.Ready)
	p.Space = newSpace(d.Room)
	p.Percent, p.Known = percent(d.Download)
	p.IsKept, p.Followed = d.Kept, d.Kept && followed(d)
	if d.Previewed && !d.NotLive {
		p.PreviewHow = "To turn on following, set `watchlist.follow` to `on` in the configuration file."
	}
	if d.Removing {
		p.Doing = "Being removed. It's gone after the next check."
	}
	p.Wants = newWants(d)
	p.Swap = newSwapping(d, now)
	free := !d.NotLive && (p.Swap == nil || p.Swap.Over)
	// A download of a title that is kept has a button of its own for that.
	p.CanSwap = free && d.CanSwap() && (!d.Kept || d.Has(supervisor.Ready))
	p.CanPick = free && (d.Has(supervisor.Looking) || d.Kept && d.Missing > 0)
	for _, w := range d.Waiting {
		one := newWaiting(w, d.NotLive)
		if free && d.Kept && !w.Refused && !w.Working {
			one.Copies, p.OtherCopy = fixPath(w.Kind, w.Hash)+"/copies", true
		}
		if p.Fix == "" && !d.NotLive {
			p.Fix = one.Fix
		}
		p.Waiting = append(p.Waiting, one)
	}
	p.Finished = watchedAll(d.TitleStatus)
	if d.Kept && d.Missing > 0 && free {
		if p.Missing = "Search"; d.Kind != "movie" {
			p.Missing = "Get all"
		}
	}
	canStart := d.CanStart && !d.NotLive && !d.LetGo
	shares := sharing(d)
	total := 0
	for _, s := range d.Seasons {
		out := season{Number: s.Number}
		if n := rest(s); n > 0 && canStart && !d.Keeping {
			total += n
			out.Rest = several(n, "episode")
		}
		for _, e := range s.Episodes {
			square := newEpisode(e, episodeStates, now)
			this := pickable{e.ID, strings.TrimSuffix(fmt.Sprintf("S%02d E%02d: %s", s.Number, e.Number, e.Title), ": ")}
			square.Open = newOpened(strconv.Itoa(e.ID), s.Number, e, now)
			if canStart && e.State != supervisor.Unaired {
				p.Starts = append(p.Starts, this)
				square.Open.Starts = e.Blank == "" // that would get the next ones
				square.Open.Swaps = p.CanSwap && (e.State == supervisor.Ready || e.State == supervisor.Coming)
			}
			if !d.NotLive && e.State != supervisor.Unaired {
				if square.Open.Marks = "watch"; e.Seen {
					square.Open.Marks = "unwatch"
				}
				p.Marks = append(p.Marks, pickable{ID: e.ID, Name: fmt.Sprintf("S%02d E%02d", s.Number, e.Number)})
				if p.MarksIn = append(p.MarksIn, s.Number); len(p.MarksIn) > 1 && p.MarksIn[len(p.MarksIn)-2] == s.Number {
					p.MarksIn = p.MarksIn[:len(p.MarksIn)-1]
				}
				if p.MarkAt == 0 && !e.Seen && (d.Watched == nil || !d.Watched.Past(s.Number, e.Number)) {
					p.MarkAt = e.ID
				}
			}
			if !d.NotLive && (e.State != supervisor.Unaired || e.File != 0) {
				square.Pick = &selectable{e.ID, s.Number, e.File, e.Size, shares[e.From], e.Seen}
				p.CanSelect = true
			}
			square.Open.Picks = p.CanPick && (e.State == supervisor.Looking || d.Kept && e.State == supervisor.Deleted)
			if d.Kept && p.CanSwap && e.State == supervisor.Ready {
				square.Open.Swaps = true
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
		if slices.ContainsFunc(p.Seasons, func(in season) bool {
			return slices.ContainsFunc(in.Episodes, func(e episode) bool { return e.State == s.State })
		}) {
			p.Key = append(p.Key, s)
		}
	}
	p.about(d, now)
	p.speaks(d)
	if says := notAll(d); says != "" {
		p.Badges = append(p.Badges, badge{"triangle-alert", says, "warn"})
	}
	if d.Blank != "" {
		p.Badges = append(p.Badges, badge{"triangle-alert", mightNot, "warn"})
	}
	p.Events = newEvents(d.History, now)
	if d.Off != nil {
		p.OffWhy = d.Off.Why
	}
	if d.Saving != nil && d.Keeping != d.Saving.Stopped && p.OffWhy == "" {
		p.OffWhy = d.Saving.Why
	}
	p.Saves = d.Saves
	p.Off = newKeepOff(d)
	if p.turn(d.Off) || p.saving(d) {
		return p
	}
	p.List = newBookmark(d.TitleStatus, d.Kept, d.Following, "")
	if !d.NotLive {
		p.Main, p.Others, p.Urgent = p.arrange()
	}
	return p
}

// Marked is how many episodes marking all of a title takes in.
func (p titlePage) Marked() string { return several(len(p.Marks), "episode") }

// Says is which question the button to mark it asks.
func (p titlePage) Says() string {
	switch {
	case p.Finished:
		return "unwatched"
	case p.IsKept: // which has every episode, watched or not
		return "watched-kept"
	}
	return "watched"
}

// mostLikely is how many buttons a title has beside its menu.
const mostLikely = 2

// arrange picks which buttons there are, what matters most first. Those that few people need are in the
// menu, unless there is nothing else.
func (p titlePage) arrange() (first, others []string, urgent bool) {
	deleted, marks := p.State == supervisor.Deleted, p.Kind == "movie" && p.State != supervisor.Unaired || len(p.Marks) > 0
	for _, b := range []struct {
		do            string
		there, seldom bool
		waits         bool // whether the title waits for it
	}{
		{"fix", p.Fix != "", false, true},
		{"stop-swap", p.Swap != nil && p.Swap.Button != "", false, false},
		{"search", !p.IsKept && p.CanSearch(), false, true},
		{"again", !p.IsKept && !p.LetGo && p.Again != "", !deleted, deleted},
		{"missing", p.Missing != "", false, p.Kind == "movie"},
		{"pick", p.CanPick, p.State != supervisor.Looking, false},
		{"keep", p.KeepsIn != "" && !p.IsKept && !p.Keeping, false, false},
		{"unkeep", p.Off != nil, false, false},
		{"watched", marks && !p.IsKept, false, false},
		{"seasons", p.Wants != nil, false, false},
		{"all", p.Rest != "", false, false},
		{"start", len(p.Starts) > 0, true, false},
		{"swap", p.CanSwap, true, false},
		{"watched", marks && p.IsKept, true, false},
		{"unfollow", p.Followed, true, false},
	} {
		switch {
		case !b.there:
		case !b.seldom && len(first) < mostLikely:
			urgent = urgent || len(first) == 0 && b.waits
			first = append(first, b.do)
		default:
			others = append(others, b.do)
		}
	}
	if len(first) == 0 && len(others) > 0 {
		first, others = others[:1], others[1:]
	}
	return first, others, urgent
}

// titleButton is one of a title's buttons, with the dialog that it opens.
type titleButton struct {
	titlePage
	Do     string
	Colour string
}

// Button is for the template.
func (p titlePage) Button(do string) titleButton {
	b := titleButton{p, do, "btn-secondary"}
	if p.Urgent && do == p.Main[0] {
		b.Colour = "btn-primary"
	}
	return b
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

// followSays says what following a title does, and until when.
func newEpisode(e supervisor.Episode, states []episodeState, now time.Time) episode {
	i := slices.IndexFunc(states, func(s episodeState) bool { return s.State == shownAs(e) })
	parts := []string{fmt.Sprintf("Episode %d", e.Number)}
	if e.Title != "" {
		parts[0] += ": " + e.Title
	}
	if shownAs(e) == empty {
		parts = append(parts, wrong(e))
	} else {
		parts = append(parts, states[i].Name)
	}
	if e.Seen && e.State == supervisor.Ready {
		if shownAs(e) == empty {
			parts = append(parts, "watched")
		} else {
			parts = append(parts, "still here")
		}
	}
	return episode{Number: e.Number, State: shownAs(e), Ticked: e.Seen && shownAs(e) == empty, About: strings.Join(parts, ", ") + airs(e, now)}
}

// notAll is the warning that a title which is kept isn't all there, as its card has it.
func notAll(d supervisor.Details) string {
	switch ready := d.Has(supervisor.Ready); {
	case !d.Kept, d.Keeping, d.Has(supervisor.Coming), d.Has(supervisor.Stuck):
	case ready && d.Without > 0:
		return without(d.Without)
	case !ready && d.Idle && (d.Without > 0 || d.Has(supervisor.Looking)):
		return notLooking
	}
	return ""
}

// wrong is what there is to warn about an episode.
func wrong(e supervisor.Episode) string {
	if e.Blank != "" {
		return blanks[e.Blank]
	}
	names := make([]string, len(e.Lacks))
	for i, l := range e.Lacks {
		names[i] = languageName(l)
	}
	return "No " + strings.Join(names, " or ")
}

func newOpened(at string, season int, e supervisor.Episode, now time.Time) *opened {
	why := ""
	if shownAs(e) == empty {
		why = wrong(e) + "."
	}
	return &opened{At: at, Blank: why, Name: or(e.Title, fmt.Sprintf("Episode %d", e.Number)), About: fmt.Sprintf("S%02d E%02d%s", season, e.Number, airs(e, now))}
}

// airs is when an episode came out or will, to go on a sentence with.
func airs(e supervisor.Episode, now time.Time) string {
	if e.Aired == nil {
		return ""
	}
	verb := ", aired "
	if e.Aired.After(now) {
		verb = ", airs "
	}
	return verb + e.Aired.In(now.Location()).Format("2 January 2006")
}

// about puts what there is to know about a title beside what it's about.
func (p *titlePage) about(d supervisor.Details, now time.Time) {
	if d.Runtime > 0 {
		p.Info.Line = sentence(strings.TrimPrefix(p.Info.Line+", "+short(time.Duration(d.Runtime)*time.Minute), ", "))
	}
	quality := d.Quality
	if d.Grab != nil {
		quality = or(quality, arr.Called(d.Grab.Quality, d.Grab.Release))
		p.Found = &found{d.Grab.Release, "Chosen " + ago(now.Sub(d.Grab.At)) + ", shared by " + people(d.Grab.Seeders)}
		if d.Took > 0 {
			p.Found.How += ", took " + short(d.Took)
		}
	}
	what := sentence(qualityName(quality))
	if d.Kind == "movie" {
		what = or(blanks[d.Blank], what)
	}
	p.Copy = strings.TrimPrefix(strings.TrimSuffix(what+", "+sizeOf(d.Size), ", "), ", ")
	switch {
	case d.CanSearch() && !d.Kept && (d.Reason != "" || d.NoIndexer):
		p.Note = problem(d.TitleStatus)
		if d.Kind != "movie" { // the steps of a film say that
			p.Note += " " + looksAgain(d.TitleStatus, now)
		}
	case followed(d) && d.Follow.Finished:
		p.Note = "You've seen all of it, so it stays followed."
	}
	for i, k := range p.Key {
		if k.State == supervisor.Unaired && d.Upcoming != nil {
			p.Key[i].Name += ", next one " + strings.Replace(comesOut(d.Upcoming, now), "Out", "out", 1)
		}
	}
}
