package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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

	Looking  bool
	Done, Of int
	Wait     string

	Have       string // what there is of a film
	Does, Says string // what the first choice replaces, and what becomes of that
	Warning    string
	Copies     []copyChoice
	NoneGood   bool // the rules turn down all of them

	Seasons, Episodes   []pickable // of a show, that there is something of
	InSeason, InEpisode int        // the one that the user asked for
	Suggested           string     // what is replaced without asking
	Everything          string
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
	Season            int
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
	kind, q := r.PathValue("kind"), r.URL.Query()
	id, err := strconv.Atoi(r.PathValue("id"))
	around, err2 := strconv.Atoi(or(q.Get("episode"), "0"))
	if err != nil || err2 != nil {
		h.render(w, http.StatusBadRequest, "swap", offerPage{Problem: "supervisarr didn't understand that. " + oldPage})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	o, err := h.source.OfferSwap(ctx, kind, id, scopeOf(q.Get("scope"), q.Get("season"), q.Get("one")), around)
	h.drawOffer(w, kind, "", o, err)
}

func (h *handler) drawOffer(w http.ResponseWriter, kind, fix string, o supervisor.Offered, err error) {
	switch {
	case errors.Is(err, supervisor.ErrNoDownload), errors.Is(err, supervisor.ErrFixing):
		h.render(w, http.StatusOK, "swap", offerPage{Problem: noDownload.What + ". " + noDownload.Instead})
	case errors.Is(err, supervisor.ErrNothingToSwap), errors.Is(err, supervisor.ErrUnknownTitle):
		h.render(w, http.StatusOK, "swap", offerPage{Problem: "There is nothing to swap any more. Its file or download has gone since you opened the page."})
	case errors.Is(err, supervisor.ErrNotLive):
		h.render(w, http.StatusOK, "swap", offerPage{Problem: notLive.What + "."})
	case err != nil:
		h.log.Error("could not offer other copies", "kind", kind, "id", o.ID, "err", err)
		h.render(w, http.StatusOK, "swap", offerPage{Problem: appOf(kind) + " didn't answer. Close this and try again in a moment."})
	default:
		p := newOfferPage(o)
		if fix != "" {
			p.forFix(fix)
		}
		h.render(w, http.StatusOK, "swap", p)
	}
}

func newOfferPage(o supervisor.Offered) offerPage {
	p := offerPage{
		Title: "Swap " + or(o.Title, "this download") + "?", Kind: o.Kind, ID: strconv.Itoa(o.ID), Scope: string(o.Scope), Around: o.Around, DryRun: o.DryRun,
		Looking: o.Searching, Done: o.Done, Of: o.Of,
	}
	film := o.Kind == "movie"
	if film {
		p.Have = haveNow(o.Current)
	} else {
		p.Everything = sentence(placeNames(o.Have, o.Have))
		if o.Scope == "" {
			p.Suggested = sentence(placeNames(o.About, o.Have))
		}
		for _, h := range o.Have {
			if n := len(p.Seasons); n == 0 || p.Seasons[n-1].ID != h.Season {
				p.Seasons = append(p.Seasons, pickable{h.Season, fmt.Sprintf("Season %d", h.Season)})
			}
			p.Episodes = append(p.Episodes, pickable{h.ID, fmt.Sprintf("S%d, episode %d", h.Season, h.Number)})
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
		add(c).Best = i == 0
	}
	for i, c := range o.TurnedDown {
		add(c).Heading = i == 0
	}
	p.NoneGood = len(o.Choices) == 0
	p.Does, p.Says = "Replaces "+placeNames(o.About, o.Have), "Your copy stays until the new one is ready."
	if !film && len(o.Choices) > 0 {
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
		return "Searching, up to a minute."
	}
	noun := "times"
	if len(o.About) > 1 {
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
	out := copyChoice{ID: c.ID, Size: sizeOf(c.Size()), Against: plainly(c.Against)}
	replaces := c.Replaces()
	if o.Kind != "movie" {
		out.Does, out.Says = "Replaces "+placeNames(replaces, o.Have), becomes(o, c)
	}
	if c.Single() {
		r := c.Parts[0]
		out.Name, out.About, out.Release, out.People = or(qualityName(r.Quality.Quality.Name), "Unknown quality"), aboutCopy(r), r.Title, r.Seeders
		out.Marks = marksOf(r.Quality.Quality.Name, hadQuality(o, replaces))
		out.Marks = append(out.Marks, languageMarks(c.Changes())...)
		if o.Kind != "movie" {
			out.Name = sentence(inside(r)) + ", " + out.Name
		}
		return out
	}
	seeders := c.Parts[0].Seeders
	kinds := map[string]int{}
	most := ""
	for _, r := range c.Parts {
		seeders = min(seeders, r.Seeders)
		name := qualityName(r.Quality.Quality.Name)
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
		n := r.Replaces[0].Season
		one := part{Season: n, Name: sentence(placeNames(r.Replaces, o.Have)), Size: sizeOf(r.Size), Bytes: r.Size}
		one.About, one.People = named(r), r.Seeders
		if c.Each() && len(c.Others[n]) > 1 {
			for _, x := range c.Others[n] {
				one.Others = append(one.Others, other{x.ID, named(x) + ", " + strconv.Itoa(x.Seeders) + " sharing, " + sizeOf(x.Size), x.Size})
			}
		}
		out.Parts = append(out.Parts, one)
	}
	return out
}

// becomes says what happens to the copies that the user has.
func becomes(o supervisor.Offered, c supervisor.Choice) string {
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
	return or(qualityName(r.Quality.Quality.Name), "Unknown quality") + ", " + group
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

var markedDown = regexp.MustCompile(`^Custom Formats (.+) have score `)

// plainly puts the rules that a release breaks in words, or as the apps say it.
func plainly(against []string) string {
	var out []string
	for _, why := range against {
		lower := strings.ToLower(why)
		has := func(any ...string) bool {
			return slices.ContainsFunc(any, func(s string) bool { return strings.Contains(lower, s) })
		}
		say := strings.TrimSuffix(why, ".")
		switch m := markedDown.FindStringSubmatch(why); {
		case m != nil && m[1] != "[]":
			say = "Marked down by your profile: " + strings.Trim(m[1], "[]")
		case has("custom format", "minimum score"):
			say = "Your profile scores it too low"
		case has("too big", "larger than maximum", "maximum size", "maximum allowed"):
			say = "Bigger than your settings allow"
		case has("smaller than minimum", "too small", "minimum allowed", "minimum size"):
			say = "Smaller than your settings allow"
		case has("seeder"):
			say = "Too few people share it"
		case has("not wanted in profile", "is not wanted", "not wanted"):
			say = "Not one of the qualities you use"
		case has("language", "is wanted, but found"):
			say = "Not in the language you use"
		case has("blocklist", "blacklist"):
			say = "On the blocklist, as it failed before or was turned down"
		case has("too recently", "minimum age", "waiting"):
			say = "Very new, and your settings wait for others"
		case has("must contain", "should not contain", "contains one or more", "does not contain"):
			say = "Your release filters leave it out"
		case has("disk space", "free space"):
			say = "Not enough free space for it"
		}
		if !slices.Contains(out, say) {
			out = append(out, say)
		}
	}
	return strings.Join(out[:min(len(out), 2)], ". ")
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
	switch {
	case s.Looking:
		out.Text = "Looking for another copy"
		if wait := s.Next.Sub(now); wait > 0 {
			out.Text += ", again in " + span(wait)
		}
		out.Tone, out.Button, out.Asks = "tone-wait", "Stop it", "stop-looking"
		return out
	case s.Over:
		out.Button, out.Asks = "Hide it", "hide"
	case s.Stopping:
		out.Text, out.Button = "Stopping the swap", ""
	}
	if film && len(s.Rows) > 0 {
		if !s.Stopping {
			out.Text, out.Tone = filmSwap(s.Release, s.Rows[0])
			out.Percent, out.Known = s.Rows[0].Percent, s.Rows[0].Known && !s.Over
		}
		return out
	}
	var have []supervisor.Held
	for _, season := range d.Seasons {
		for _, e := range season.Episodes {
			if e.State == supervisor.Ready || e.State == supervisor.Coming {
				have = append(have, supervisor.Held{ID: e.ID, Season: season.Number, Number: e.Number})
			}
		}
	}
	// Seasons that are up to the same are one line.
	var groups [][]supervisor.Held
	for _, r := range s.Rows {
		text, tone := rowSwap(r)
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

func filmSwap(r arr.Release, row supervisor.SwapRow) (text, tone string) {
	switch row.State {
	case store.Kept:
		text = "The swap didn't work"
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
	text = or(qualityName(r.Quality.Quality.Name), "Another copy") + " on its way"
	if row.Known {
		text += ", " + strconv.Itoa(row.Percent) + "%"
	}
	return text, "tone-data"
}

func rowSwap(r supervisor.SwapRow) (text, tone string) {
	switch r.State {
	case store.Moved:
		return "Swapped", "tone-ok"
	case store.Kept:
		if r.Had {
			return "Didn't work, you still have yours", "tone-warn"
		}
		return "Didn't work, looking again", "tone-warn"
	case store.Lost:
		return "Couldn't be put in place, looking again", "tone-warn"
	case store.Gone:
		return "Not swapped, as " + or(r.Why, "you stopped it"), "tone-wait"
	case store.Importing, store.Restoring:
		return "Moving now", "tone-data"
	}
	switch {
	case r.Known && r.Percent == 100:
		return "Nearly there", "tone-data"
	case r.Known:
		return "On its way, " + strconv.Itoa(r.Percent) + "%", "tone-data"
	case r.Going:
		return "On its way", "tone-data"
	}
	return "Waiting", "tone-wait"
}
