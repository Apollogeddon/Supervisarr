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
	Starts     []pickable // the episodes of a show that are out, newest first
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
	Urgent     bool     // the first of them is what the title waits for
	Space      *space   // what keeping it takes, or nil when that isn't known
	Erase      *erase   // what removing it deletes, or nil when it can't be
	Doing      string   // what is being done to the whole title, in place of buttons
	Off        *keepOff // what turning Keep off does, or nil when it can't be
	OffWhy     string   // why that didn't work
	Turning    bool     // whether it's going on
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
	Open   *opened // what pressing it shows, or nil
}

// opened is what the dialog about an episode has.
type opened struct {
	At          string // of the episode, in the address it loads from
	Name, About string
	Starts      bool // whether it can be started from
	Swaps       bool // whether there is a copy to swap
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
		Initials: initials(d.Title), Info: infoOf(d.About), Facts: newFacts(d, now), Badges: badges(d), Journey: journey(d, now),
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
	if d.Kept && d.Missing > 0 && free {
		if p.Missing = "Search now"; d.Kind != "movie" {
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
			square.Open = newOpened(strconv.Itoa(e.ID), s.Number, e, now)
			if canStart && e.State != supervisor.Unaired {
				p.Starts = append(p.Starts, this)
				square.Open.Starts = true
				square.Open.Swaps = p.CanSwap && (e.State == supervisor.Ready || e.State == supervisor.Coming)
			}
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
		if d.Count(s.State) > 0 {
			p.Key = append(p.Key, s)
		}
	}
	p.Events = newEvents(d.History, now)
	if d.Off != nil {
		p.OffWhy = d.Off.Why
	}
	p.Off = newKeepOff(d)
	if p.turn(d.Off) {
		return p
	}
	if !d.NotLive {
		p.Main, p.Others, p.Urgent = p.arrange()
	}
	return p
}

// mostLikely is how many buttons a title has beside its menu.
const mostLikely = 2

// arrange picks which buttons there are, what matters most first. Those that few people need are in the
// menu, unless there is nothing else.
func (p titlePage) arrange() (first, others []string, urgent bool) {
	deleted := p.State == supervisor.Deleted
	for _, b := range []struct {
		do            string
		there, seldom bool
		waits         bool // whether the title waits for it
	}{
		{"fix", p.Fix != "", false, true},
		{"stop-swap", p.Swap != nil && p.Swap.Button != "", false, false},
		{"search", !p.IsKept && p.CanSearch(), false, true},
		{"again", !p.IsKept && p.Again != "", !deleted, deleted},
		{"missing", p.Missing != "", false, p.Kind == "movie"},
		{"keep", p.KeepsIn != "" && !p.IsKept && !p.Keeping, false, false},
		{"unkeep", p.Off != nil, false, false},
		{"seasons", p.Wants != nil, false, false},
		{"all", p.Rest != "", false, false},
		{"start", len(p.Starts) > 0, true, false},
		{"swap", p.CanSwap, true, false},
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
func followSays(d supervisor.Details) string {
	gets := "Sonarr gets new episodes"
	if d.Kind == "movie" {
		gets = "Radarr can get a better copy"
	}
	switch {
	case d.Follow == nil:
		return gets + ", once it's turned on"
	case d.Follow.Finished:
		return gets + ". You'd seen all of it when it left your watchlist, so that goes on"
	}
	return gets + " while it's on your watchlist"
}

func newEpisode(e supervisor.Episode, states []episodeState, now time.Time) episode {
	i := slices.IndexFunc(states, func(s episodeState) bool { return s.State == e.State })
	parts := []string{fmt.Sprintf("Episode %d", e.Number)}
	if e.Title != "" {
		parts[0] += ": " + e.Title
	}
	parts = append(parts, states[i].Name)
	return episode{Number: e.Number, State: e.State, About: strings.Join(parts, ", ") + airs(e, now)}
}

func newOpened(at string, season int, e supervisor.Episode, now time.Time) *opened {
	return &opened{At: at, Name: or(e.Title, fmt.Sprintf("Episode %d", e.Number)), About: fmt.Sprintf("Season %d, episode %d%s", season, e.Number, airs(e, now))}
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
	if followed(d) || d.Previewed && !d.NotLive {
		add("Following", followSays(d))
	}
	if d.Keeping {
		add("Keeping", "Downloads for good, starting with the next check")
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
		if d.Reason != "" || d.NoIndexer {
			add("Not found yet", problem(d.TitleStatus)+" "+looksAgain(d.TitleStatus, now))
		}
		if d.Reason != "" {
			add("Last search", sentence(strings.TrimPrefix(lastSearch(d.TitleStatus), "Last search: ")))
		}
	}
	if d.Grab != nil {
		add("Chosen", ago(now.Sub(d.Grab.At)))
		add("Shared by, when chosen", people(d.Grab.Seeders))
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
