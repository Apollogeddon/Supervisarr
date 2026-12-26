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
	Facts    []fact
	Seasons  []season
	Key      []episodeState // the states that its episodes are in
	Percent  int
	Known    bool
	Streams  bool // there is a stream to go on watching
	Events   []event
	Swaps    []pickable // of a show
	Starts   []pickable // the episodes of a show that are out, newest first
	Latest   int        // the ID of the first of its latest few, or 0
	Space    *space     // what keeping it takes, or nil when that isn't known
}

// latestFew is how many episodes the latest few are.
const latestFew = 3

// pickable is an episode that can be picked from a list.
type pickable struct {
	ID   int
	Name string
}

type fact struct{ Name, Value string }

type season struct {
	Number   int
	Episodes []episode
}

type episode struct {
	Number int
	State  supervisor.State
	About  string
}

type episodeState struct {
	State supervisor.State
	Name  string
}

// episodeStates is every state of an episode, in the order that the key lists them.
var episodeStates = []episodeState{
	{supervisor.Ready, "Ready"},
	{supervisor.Coming, "On its way"},
	{supervisor.Looking, "Still looking"},
	{supervisor.Later, "For later"},
	{supervisor.Deleted, "Deleted"},
	{supervisor.Past, "Before where you're up to"},
	{supervisor.Unaired, "Not out yet"},
}

func (h *handler) title(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	d, err := h.source.Details(ctx, r.PathValue("kind"), id)
	switch {
	case errors.Is(err, supervisor.ErrUnknownTitle):
		h.render(w, http.StatusNotFound, "gone", nil)
	case err != nil:
		h.log.Error("could not load a title", "path", r.URL.Path, "err", err)
		http.Error(w, "supervisarr couldn't read this title from Radarr or Sonarr. Reload to try again; the log has the details.", http.StatusBadGateway)
	default:
		h.render(w, http.StatusOK, "title", newTitlePage(d, r.URL.Query().Get("done"), h.now()))
	}
}

func newTitlePage(d supervisor.Details, done string, now time.Time) titlePage {
	p := titlePage{
		row: newRow(d.TitleStatus, now), notices: notices{DryRun: d.DryRun, Notice: doneNotice(done)},
		Initials: initials(d.Title), Facts: newFacts(d, now),
	}
	p.Streams = d.Streams && d.Has(supervisor.Ready)
	p.Space = newSpace(d.Room)
	p.Percent, p.Known = percent(d.Download)
	if p.Summary == "" {
		p.Summary = map[supervisor.State]string{
			supervisor.Ready: "Ready to watch.", supervisor.Coming: "On its way.", supervisor.Looking: "Still looking for it.",
			supervisor.Unaired: "Not out yet.", supervisor.Deleted: "You deleted it, so it isn't fetched again unless you ask.",
		}[d.State]
	}
	for _, s := range d.Seasons {
		out := season{Number: s.Number}
		for _, e := range s.Episodes {
			out.Episodes = append(out.Episodes, newEpisode(e, now))
			this := pickable{e.ID, strings.TrimSuffix(fmt.Sprintf("Season %d, episode %d: %s", s.Number, e.Number, e.Title), ": ")}
			if e.State == supervisor.Ready || e.State == supervisor.Coming {
				p.Swaps = append(p.Swaps, this)
			}
			if d.CanStart && e.State != supervisor.Unaired {
				p.Starts = append(p.Starts, this)
			}
		}
		p.Seasons = append(p.Seasons, out)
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
	for _, e := range d.History {
		p.Events = append(p.Events, newEvent(e, now))
	}
	return p
}

func newEpisode(e supervisor.Episode, now time.Time) episode {
	i := slices.IndexFunc(episodeStates, func(s episodeState) bool { return s.State == e.State })
	parts := []string{fmt.Sprintf("Episode %d", e.Number)}
	if e.Title != "" {
		parts[0] += ": " + e.Title
	}
	parts = append(parts, episodeStates[i].Name)
	if e.Aired != nil {
		verb := "aired"
		if e.Aired.After(now) {
			verb = "airs"
		}
		parts = append(parts, verb+" "+e.Aired.In(now.Location()).Format("2 January 2006"))
	}
	return episode{Number: e.Number, State: e.State, About: strings.Join(parts, ", ")}
}

func newFacts(d supervisor.Details, now time.Time) []fact {
	var out []fact
	add := func(name, value string) {
		if value != "" {
			out = append(out, fact{name, value})
		}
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
	if d.Grab != nil {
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
