package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// offerPage is what the swap dialog shows.
type offerPage struct {
	Title    string // of the dialog
	Problem  string
	Kind, ID string
	Scope    string
	Around   int
	DryRun   bool
	Fix      string // the download that another copy is for, or ""
	Fresh    bool   // there is nothing yet

	Looking  bool
	Done, Of int
	Wait     string

	Have       string // what there is of a film
	Does, Says string // what the first choice replaces, and what becomes of that
	Warning    string
	Paused     *pausedNotice
	Copies     []copyChoice
	NoneGood   bool // the rules turn down all of them
	NoneBetter bool // what the user has is as good

	Seasons, Episodes   []pickable // of a show, that there is something of
	InSeason, InEpisode int        // the one that the user asked for
	Suggested           string     // what is replaced without asking
	Everything          string
	Several             string // the seasons that the user asked for, when it's some of them
}

type copyChoice struct {
	ID, Name, Size string
	About, Release string
	People         int // that share it
	Marks          []mark
	Against        string
	Does, Says     string
	Best, Heading  bool
	Parts          []part
}

// part is one release of several that make a choice.
type part struct {
	Key               int // that the others go by
	Name, About, Size string
	People            int
	Bytes             int64
	Others            []other
}

type other struct {
	ID, Name string
	Bytes    int64
}

func scopeOf(scope, season, episode string) supervisor.Scope {
	switch scope {
	case "season":
		n, _ := strconv.Atoi(season)
		return supervisor.ScopeSeason(n)
	case "episode":
		id, _ := strconv.Atoi(episode)
		return supervisor.ScopeEpisode(id)
	}
	return supervisor.Scope(scope)
}

// picked is an action on what was chosen in the swap dialog.
func picked(do func(context.Context, string, int, supervisor.Picked) error) action {
	return func(r *http.Request, kind string, id, episode int) error {
		return do(r.Context(), kind, id, readPick(r, episode))
	}
}

// readPick reads what was chosen, once the form was parsed.
func readPick(r *http.Request, episode int) supervisor.Picked {
	pick := supervisor.Picked{
		Scope: supervisor.Scope(r.PostFormValue("scope")), Episode: episode, Choice: r.PostFormValue("choice"),
		Seasons: map[int]string{}, Never: r.PostFormValue("never") != "",
	}
	for name := range r.PostForm {
		if n, ok := strings.CutPrefix(name, "season-"); ok {
			if n, err := strconv.Atoi(n); err == nil {
				pick.Seasons[n] = r.PostFormValue(name)
			}
		}
	}
	return pick
}

// offerSwap draws the inside of the swap dialog, which asks for it again while the searches go on.
func (h *handler) offerSwap(w http.ResponseWriter, r *http.Request) {
	h.offerCopies(w, r, h.source.OfferSwap)
}

// offerPick is offerSwap for what a title waits for.
func (h *handler) offerPick(w http.ResponseWriter, r *http.Request) {
	h.offerCopies(w, r, h.source.OfferPick)
}

func (h *handler) offerCopies(w http.ResponseWriter, r *http.Request, offer func(context.Context, string, int, supervisor.Scope, int) (supervisor.Offered, error)) {
	kind, q := r.PathValue("kind"), r.URL.Query()
	id, err := strconv.Atoi(r.PathValue("id"))
	around, err2 := strconv.Atoi(or(q.Get("episode"), "0"))
	if err != nil || err2 != nil {
		h.render(w, http.StatusBadRequest, "swap", offerPage{Problem: "supervisarr didn't understand that. " + oldPage})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	o, err := offer(ctx, kind, id, scopeOf(q.Get("scope"), q.Get("season"), q.Get("one")), around)
	h.drawOffer(w, kind, "", o, err)
}

func (h *handler) drawOffer(w http.ResponseWriter, kind, fix string, o supervisor.Offered, err error) {
	switch {
	case errors.Is(err, supervisor.ErrNoDownload), errors.Is(err, supervisor.ErrFixing):
		h.render(w, http.StatusOK, "swap", offerPage{Problem: noDownload.What + ". " + noDownload.Instead})
	case o.Fresh && errors.Is(err, supervisor.ErrNothingToSwap):
		h.render(w, http.StatusOK, "swap", offerPage{Problem: "It isn't waiting for anything any more. Load the page again to see what there is."})
	case errors.Is(err, supervisor.ErrNothingToSwap), errors.Is(err, supervisor.ErrUnknownTitle):
		h.render(w, http.StatusOK, "swap", offerPage{Problem: "There is nothing to swap any more. Its file or download has gone since you opened the page."})
	case errors.Is(err, supervisor.ErrNotLive):
		h.render(w, http.StatusOK, "swap", offerPage{Problem: notLive.What + "."})
	case err != nil:
		h.log.Error("could not offer other copies", "kind", kind, "id", o.ID, "err", err)
		h.render(w, http.StatusOK, "swap", offerPage{Problem: appOf(kind) + " didn't answer. Close this and try again in a moment."})
	default:
		p := newOfferPage(o)
		if o.Paused != nil && !o.Searching && p.Problem == "" {
			p.Paused = h.newPaused(kind, *o.Paused)
		}
		if fix != "" {
			p.forFix(fix)
		}
		h.render(w, http.StatusOK, "swap", p)
	}
}

// pausedNotice says that a search went without some indexers.
type pausedNotice struct {
	Back       bool
	Name, Says string
	From       string // where to ask how it is now
}

func (h *handler) newPaused(kind string, p supervisor.Paused) *pausedNotice {
	out := pausedNotice{Back: p.Back, From: "/paused/" + url.PathEscape(kind) + "?" + url.Values{"without": p.Without}.Encode()}
	name, is, it, its := plural(len(p.Names), "indexer"), "are", "They", "their"
	if len(p.Names) == 1 {
		name, is, it, its = h.source.Redact(p.Names[0]), "is", "It", "its"
	}
	if p.Back {
		out.Name, out.Says = name+" "+is+" back", "Refresh to see "+its+" copies."
		return &out
	}
	out.Name, out.Says = name+" "+is+" paused", it+" may have better copies. Try again "+h.after(p.Until)+"."
	return &out
}

// after says when to try something again, to the next whole minute.
func (h *handler) after(at time.Time) string {
	if at.IsZero() {
		return "later"
	}
	now := h.now()
	at = at.In(now.Location()).Add(time.Minute - time.Nanosecond).Truncate(time.Minute)
	text := "after " + at.Format("3:04 pm")
	if at.YearDay() != now.YearDay() {
		text += " " + at.Format("on Monday")
	}
	return text
}

// paused draws how it is now with the indexers that a search went without, for a dialog that is still open.
func (h *handler) paused(w http.ResponseWriter, r *http.Request) {
	kind, without := r.PathValue("kind"), r.URL.Query()["without"]
	if len(without) == 0 || kind != "movie" && kind != "series" {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	h.render(w, http.StatusOK, "paused", h.newPaused(kind, h.source.PausedStill(ctx, kind, without)))
}

func newOfferPage(o supervisor.Offered) offerPage {
	p := offerPage{
		Title: "Swap " + or(o.Title, "this download") + "?", Kind: o.Kind, ID: strconv.Itoa(o.ID), Scope: string(o.Scope), Around: o.Around, DryRun: o.DryRun,
		Looking: o.Searching, Done: o.Done, Of: o.Of,
	}
	film := o.Kind == "movie"
	if o.Fresh {
		p.Title, p.Fresh = "Pick a copy of "+or(o.Title, "this")+"?", true
	}
	switch {
	case film && o.Fresh:
		p.Have = "There is no copy yet. Pick one to get it now."
	case film:
		p.Have = haveNow(o.Current)
	default:
		p.Everything = sentence(placeNames(o.Have, o.Have))
		if o.Scope == "" {
			p.Suggested = sentence(placeNames(o.About, o.Have))
		}
		if o.Scope.Seasons() != nil {
			if p.Several = sentence(placeNames(o.About, o.Have)); len(o.About) == len(o.Have) {
				p.Scope, p.Several = string(supervisor.ScopeShow), ""
			}
		}
		for _, h := range o.Have {
			if n := len(p.Seasons); n == 0 || p.Seasons[n-1].ID != h.Season {
				p.Seasons = append(p.Seasons, pickable{h.Season, fmt.Sprintf("Season %02d", h.Season)})
			}
			p.Episodes = append(p.Episodes, pickable{h.ID, fmt.Sprintf("S%02d E%02d", h.Season, h.Number)})
			if o.Scope == supervisor.ScopeSeason(h.Season) {
				p.InSeason = h.Season
			}
			if o.Scope == supervisor.ScopeEpisode(h.ID) {
				p.InEpisode = h.ID
			}
		}
	}
	if o.Searching {
		p.Wait = searching(o)
		return p
	}
	if o.Err != nil {
		p.Warning = "Some searches failed, so there may be more."
		if len(o.Choices)+len(o.TurnedDown) == 0 {
			p = offerPage{Title: p.Title, Problem: "The search didn't work. Try again in a few minutes."}
			return p
		}
	}
	add := func(c supervisor.Choice) *copyChoice {
		p.Copies = append(p.Copies, newChoice(o, c))
		return &p.Copies[len(p.Copies)-1]
	}
	for i, c := range o.Choices {
		add(c).Best = i == 0 && o.Beats
	}
	for i, c := range o.TurnedDown {
		add(c).Heading = i == 0
	}
	p.NoneGood = len(o.Choices) == 0
	p.NoneBetter = len(o.Choices) > 0 && !o.Beats
	p.Does, p.Says = "Replaces "+placeNames(o.About, o.Have), "Your copy stays until the new one is ready."
	if o.Fresh {
		p.Does, p.Says = "Gets "+placeNames(o.About, o.Have), "There is no copy yet."
	}
	if !film && o.Beats {
		p.Does, p.Says = p.Copies[0].Does, p.Copies[0].Says
		if o.Scope == "" && len(o.Choices[0].Parts) > 0 {
			p.Suggested = sentence(placeNames(o.Choices[0].Replaces(), o.Have))
		}
	}
	return p
}

// forFix has the dialog ask for a copy in place of a download, which is all that it's about.
func (p *offerPage) forFix(hash string) {
	p.Fix, p.Scope, p.Seasons, p.Episodes = hash, "", nil, nil
	p.Have = "Pick a copy. This download stays until you do."
}

// searching says how the searches are going.
func searching(o supervisor.Offered) string {
	if o.Of < 2 {
		return "Searching. This can take a few minutes."
	}
	noun := "times"
	if len(o.About) > 1 && !o.Fresh {
		noun = "seasons"
	}
	return fmt.Sprintf("Searched %d of %d %s, about %s left.", o.Done, o.Of, noun, span(max(o.Left, time.Minute)))
}

func haveNow(h supervisor.Held) string {
	kind := qualityName(h.Quality)
	if h.Download {
		return "Pick a copy. It replaces the download on its way."
	}
	if h.Size > 0 {
		kind = strings.TrimPrefix(kind+", "+bytesOf(rounded(h.Size)), ", ")
	}
	if kind == "" {
		return "Pick a copy. Yours stays until the new one is ready."
	}
	return "Pick a copy. Yours (" + kind + ") stays until the new one is ready."
}

func newChoice(o supervisor.Offered, c supervisor.Choice) copyChoice {
	out := copyChoice{ID: c.ID, Size: sizeOf(c.Size()), Against: supervisor.Plainly(c.Against)}
	replaces := c.Replaces()
	if o.Kind != "movie" {
		out.Does, out.Says = "Replaces "+placeNames(replaces, o.Have), becomes(o, c)
		if o.Fresh {
			out.Does = "Gets " + placeNames(replaces, o.Have)
		}
	}
	if c.Single() {
		r := c.Parts[0]
		out.Name, out.About, out.Release, out.People = or(qualityName(r.Called()), "unknown quality"), aboutCopy(r), r.Title, r.Seeders
		out.Marks = marksOf(r.Called(), hadQuality(o, replaces))
		out.Marks = append(out.Marks, languageMarks(c.Changes())...)
		if o.Kind != "movie" {
			out.Name = inside(r) + ", " + out.Name
		}
		out.Name = sentence(out.Name)
		return out
	}
	seeders := c.Parts[0].Seeders
	kinds := map[string]int{}
	most := ""
	for _, r := range c.Parts {
		seeders = min(seeders, r.Seeders)
		name := qualityName(r.Called())
		if kinds[name]++; kinds[name] > kinds[most] {
			most = name
		}
	}
	out.About = sentence(most)
	if len(kinds) > 1 {
		out.About = "Mostly " + most
	}
	out.People = seeders
	out.Marks = languageMarks(c.Changes())
	switch {
	case c.Each():
		out.Name = "A pack for each season"
		out.Release = fmt.Sprintf("The best pack for each of %d seasons", len(c.Parts))
	case c.Episodes():
		out.Name = "Separate episodes"
		out.Release = fmt.Sprintf("The best copy of each of %s", several(len(replaces), "episode"))
	default:
		out.Name = "Several releases together"
		out.Release = "No single one has all of it"
	}
	for _, r := range c.Parts {
		one := part{Key: c.Key(r), Name: sentence(placeNames(r.Replaces, o.Have)), Size: sizeOf(r.Size), Bytes: r.Size}
		one.About, one.People = named(r), r.Seeders
		if all := c.Others[one.Key]; len(all) > 1 {
			for _, x := range all {
				text := named(x) + ", " + strconv.Itoa(x.Seeders) + " sharing, " + sizeOf(x.Size)
				if len(x.Against()) > 0 {
					text += ", against your rules"
				}
				one.Others = append(one.Others, other{x.ID, text, x.Size})
			}
		}
		out.Parts = append(out.Parts, one)
	}
	return out
}

// becomes says what happens to the copies that the user has.
func becomes(o supervisor.Offered, c supervisor.Choice) string {
	if o.Fresh {
		if len(c.Missing) > 0 {
			return "This doesn't have " + placeNames(c.Missing, o.Have) + "."
		}
		return "It has everything you're waiting for."
	}
	var out []string
	if o.UpTo && o.Scope == "" {
		out = append(out, fmt.Sprintf("From season %d, episode %d, where you're up to.", o.Current.Season, o.Current.Number))
	}
	if len(c.Missing) > 0 {
		out = append(out, "Your "+placeNames(c.Missing, o.Have)+" stays, as this doesn't have it.")
	}
	if len(c.Stays) > 0 && o.Scope == "" {
		out = append(out, "Your "+placeNames(c.Stays, o.Have)+" stays, as it's as good.")
	}
	replaces := c.Replaces()
	seasons := map[int]bool{}
	for _, h := range replaces {
		seasons[h.Season] = true
	}
	torrents, goes := o.Old(c)
	switch {
	case !goes && len(replaces) == 1:
		out = append(out, "Your copy stays until the new one is ready.")
	case !goes:
		out = append(out, "Your copies stay until the new ones are ready.")
	case len(replaces) == 1:
		out = append(out, "Your copy is removed once the new one is ready.")
	case torrents == 1 && len(seasons) > 1:
		out = append(out, "Your pack is removed once the last season has moved.")
	case torrents == 1:
		out = append(out, "Your pack is removed once the last episode has moved.")
	case torrents == len(seasons):
		out = append(out, "Your packs are removed once their episodes have moved.")
	default:
		out = append(out, fmt.Sprintf("Your %d downloads are removed once their episodes have moved.", torrents))
	}
	return strings.Join(out, " ")
}

func sizeOf(n int64) string {
	if n <= 0 {
		return ""
	}
	return bytesOf(rounded(n))
}

// inside is which part of a show a release has.
func inside(c supervisor.Copy) string {
	var in []supervisor.Held
	for _, e := range c.Has {
		in = append(in, supervisor.Held{ID: e.ID, Season: e.Season, Number: e.Number})
	}
	if len(in) == 0 {
		in = c.Replaces
	}
	if c.FullSeason {
		return placeNames(in, in)
	}
	return placeNames(in, nil)
}

func aboutCopy(c supervisor.Copy) string {
	parts := []string{}
	for _, s := range []string{c.Group, languagesOf(c), sound(c.Title)} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if n := len(c.Episodes); n > 1 && c.Size > 0 {
		parts = append(parts, bytesOf(rounded(c.Size/int64(n)))+" an episode")
	}
	return sentence(strings.Join(parts, ", "))
}

func people(n int) string {
	if n == 1 {
		return "1 person"
	}
	return strconv.Itoa(n) + " people"
}

// hadQuality is the quality of what a copy takes the place of, or "" when that differs.
func hadQuality(o supervisor.Offered, replaces []supervisor.Held) string {
	if o.Kind == "movie" {
		return o.Current.Quality
	}
	had := ""
	for i, h := range replaces {
		if i > 0 && h.Quality != had {
			return ""
		}
		had = h.Quality
	}
	return had
}

// named is copyName with what is worse about its languages.
func named(c supervisor.Copy) string {
	return strings.TrimSuffix(copyName(c.Release)+", "+worseLanguages(c), ", ")
}

func copyName(r arr.Release) string {
	group := r.Group
	if group == "" {
		group = "no group named"
	}
	return or(qualityName(r.Called()), "Unknown quality") + ", " + group
}

// qualityName is what the apps call a quality, in plain words, or "" when they don't know it.
func qualityName(name string) string {
	lower := strings.ToLower(name)
	var kind string
	switch {
	case lower == "" || lower == "unknown":
		return ""
	case strings.Contains(lower, "remux"):
		kind = "Blu-ray remux"
	case strings.Contains(lower, "bluray"):
		kind = "Blu-ray"
	case strings.Contains(lower, "web"):
		kind = "web copy" // a "streaming" one would sound like a title that is streamed
	case strings.Contains(lower, "hdtv"):
		kind = "TV recording"
	default:
		return name
	}
	return strings.TrimSpace(resolution.FindString(lower) + " " + kind)
}

var (
	resolution = regexp.MustCompile(`\d{3,4}p`)
	channels   = regexp.MustCompile(`(?:^|[^0-9.])(7[ .]1|5[ .]1|2[ .]0|1[ .]0)(?:[^0-9]|$)`)
	atmos      = regexp.MustCompile(`(?i)\batmos\b`)
)

// sound is what the name of a release says about it.
func sound(title string) string {
	if atmos.MatchString(title) {
		return "Atmos sound"
	}
	m := channels.FindStringSubmatch(title)
	if m == nil {
		return ""
	}
	switch n := strings.ReplaceAll(m[1], " ", "."); n {
	case "2.0":
		return "stereo"
	case "1.0":
		return "mono"
	default:
		return n + " sound"
	}
}

func languages(raw json.RawMessage) string {
	var all []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &all) != nil {
		return ""
	}
	var names []string
	for _, l := range all {
		if l.Name != "" && l.Name != "Unknown" && l.Name != "Original" && !slices.Contains(names, l.Name) {
			names = append(names, l.Name)
		}
	}
	if len(names) > 3 {
		return fmt.Sprintf("%s and %d other languages", names[0], len(names)-1)
	}
	return and(names)
}

// runs lists numbers with those in a row together, such as "1 to 3 and 5".
func runs(numbers []int) string {
	var out []string
	for i := 0; i < len(numbers); {
		j := i
		for j+1 < len(numbers) && numbers[j+1] == numbers[j]+1 {
			j++
		}
		switch j - i {
		case 0:
			out = append(out, strconv.Itoa(numbers[i]))
		case 1:
			out = append(out, strconv.Itoa(numbers[i]), strconv.Itoa(numbers[j]))
		default:
			out = append(out, fmt.Sprintf("%d to %d", numbers[i], numbers[j]))
		}
		i = j + 1
	}
	return and(out)
}

func numbered(noun string, numbers []int) string {
	if len(numbers) != 1 {
		noun += "s"
	}
	return noun + " " + runs(numbers)
}

// placeNames says which seasons and episodes these are, out of all that there are.
func placeNames(some, all []supervisor.Held) string {
	bySeason := func(in []supervisor.Held) (seasons []int, numbers map[int][]int) {
		numbers = map[int][]int{}
		for _, h := range in {
			if numbers[h.Season] == nil {
				seasons = append(seasons, h.Season)
			}
			numbers[h.Season] = append(numbers[h.Season], h.Number)
		}
		for _, n := range numbers {
			slices.Sort(n)
		}
		slices.Sort(seasons)
		return seasons, numbers
	}
	seasons, numbers := bySeason(some)
	_, there := bySeason(all)
	var whole []int
	var parts []string
	for _, n := range seasons {
		if len(numbers[n]) == len(there[n]) {
			whole = append(whole, n)
		} else {
			parts = append(parts, fmt.Sprintf("season %d, %s", n, numbered("episode", numbers[n])))
		}
	}
	if len(parts) > 2 {
		return several(len(some), "episode")
	}
	if len(whole) > 0 {
		parts = append([]string{numbered("season", whole)}, parts...)
	}
	return strings.Join(parts, ", and ")
}

// swapping is how a swap is going, on the page of a title.
type swapping struct {
	Over       bool
	Percent    int // of a film
	Known      bool
	Text, Tone string
	Rows       []moving
	Button     string
	Asks       string // which question that asks
}

type moving struct{ Name, Text, Tone string }

func newSwapping(d supervisor.Details, now time.Time) *swapping {
	s := d.Swap
	if s == nil {
		return nil
	}
	film := d.Kind == "movie"
	out := &swapping{Over: s.Over, Tone: "tone-data", Button: "Stop it", Asks: "stop"}
	if s.Fresh {
		out.Asks = "stop-pick"
	}
	switch {
	case s.Looking:
		out.Text = "Looking for another copy"
		if wait := s.Next.Sub(now); wait > 0 {
			out.Text += ", again in " + span(wait)
		}
		out.Tone, out.Button, out.Asks = "tone-wait", "Stop it", "stop-looking"
		return out
	case s.Over:
		if out.Button, out.Asks = "Hide it", "hide"; s.Fresh {
			out.Asks = "hide-pick"
		}
	case s.Stopping:
		if out.Text, out.Button = "Stopping the swap", ""; s.Fresh {
			out.Text = "Stopping it"
		}
	}
	if film && len(s.Rows) > 0 {
		if !s.Stopping {
			out.Text, out.Tone = filmSwap(s.Release, s.Rows[0], s.Fresh)
			out.Percent, out.Known = s.Rows[0].Percent, s.Rows[0].Known && !s.Over
		}
		return out
	}
	var have []supervisor.Held
	for _, season := range d.Seasons {
		for _, e := range season.Episodes {
			if s.Fresh || e.State == supervisor.Ready || e.State == supervisor.Coming {
				have = append(have, supervisor.Held{ID: e.ID, Season: season.Number, Number: e.Number})
			}
		}
	}
	// Seasons that are up to the same are one line.
	var groups [][]supervisor.Held
	for _, r := range s.Rows {
		text, tone := rowSwap(r, s.Fresh)
		if n := len(out.Rows); n == 0 || out.Rows[n-1].Text != text {
			out.Rows, groups = append(out.Rows, moving{"", text, tone}), append(groups, nil)
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], r.Held)
	}
	for i, g := range groups {
		out.Rows[i].Name = sentence(placeNames(g, have))
	}
	return out
}

func filmSwap(r arr.Release, row supervisor.SwapRow, fresh bool) (text, tone string) {
	switch row.State {
	case store.Kept:
		if text = "The swap didn't work"; fresh {
			text = "The copy you picked didn't work"
		}
		if row.Why != "" {
			text += ", as " + row.Why
		}
		if row.Had {
			return text + ". You still have yours.", "tone-warn"
		}
		return text + ". Looking again.", "tone-warn"
	case store.Lost:
		return "Neither copy could be put in place. Looking again.", "tone-warn"
	}
	text = or(qualityName(r.Called()), "Another copy")
	if row.Known && row.Queued && row.Percent < 100 {
		return text + " " + waitingAt(row.Percent), "tone-wait"
	}
	text += " on its way"
	if row.Known {
		text += ", " + strconv.Itoa(row.Percent) + "%"
	}
	return text, "tone-data"
}

func rowSwap(r supervisor.SwapRow, fresh bool) (text, tone string) {
	switch r.State {
	case store.Moved:
		if fresh {
			return "Ready", "tone-ok"
		}
		return "Swapped", "tone-ok"
	case store.Kept:
		if r.Had {
			return "Didn't work, you still have yours", "tone-warn"
		}
		return "Didn't work, looking again", "tone-warn"
	case store.Lost:
		return "Couldn't be put in place, looking again", "tone-warn"
	case store.Gone:
		if fresh {
			return "Not used, as " + or(r.Why, "you stopped it"), "tone-wait"
		}
		return "Not swapped, as " + or(r.Why, "you stopped it"), "tone-wait"
	case store.Importing, store.Restoring:
		return "Moving now", "tone-data"
	}
	switch {
	case r.Known && r.Percent == 100:
		return "Nearly there", "tone-data"
	case r.Known && r.Queued:
		return sentence(waitingAt(r.Percent)), "tone-wait"
	case r.Known:
		return "On its way, " + strconv.Itoa(r.Percent) + "%", "tone-data"
	case r.Going:
		return "On its way", "tone-data"
	}
	return "Waiting", "tone-wait"
}
