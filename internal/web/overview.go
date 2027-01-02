package web

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const (
	// comingUp is how far ahead the overview looks.
	comingUp = 14 * 24 * time.Hour
	// shownReady is how many posters the overview has room for.
	shownReady = 12
	// shownWay is how many titles on their way it lists.
	shownWay = 3
	// shownStuck is how many titles that can't be found it goes into.
	shownStuck = 2
)

type overview struct {
	notices
	Any     bool
	Ready   []poster
	More    int // how many are ready, when that is more than fit
	Needs   []need
	Stuck   int // how many more can't be found
	Way     []arrival
	MoreWay int    // how many are on their way, when that is more than fit
	Usual   string // how long titles take to arrive, or "" when nobody knows
	Soon    []soon
	// Troubles is what is wrong and needs the user, and Checks how everything but the services and
	// the indexers is doing.
	Troubles           []trouble
	Services, Indexers []indicator
	Storage            []indicator
	Unlooked           bool // nothing was checked yet
}

// poster is a title that can be watched.
type poster struct {
	listed
	Watch string
}

// need is a title that can't be found.
type need struct {
	supervisor.TitleStatus
	What, Why string
}

// arrival is a title on its way. Percent is only known when Known is set.
type arrival struct {
	supervisor.TitleStatus
	Initials, When string
	Percent        int
	Known          bool
}

type soon struct {
	Path, Day, Title, Part string
}

func (h *handler) overview(w http.ResponseWriter, r *http.Request) {
	h.withStatus(w, r, "overview", func(st supervisor.Status, top notices) any {
		o := newOverview(st, h.source.SeenFilms(r.Context()), top, h.now())
		o.redact(h.source.Redact)
		return o
	})
}

// redact hides the secrets in what other apps said.
func (o *overview) redact(hide func(string) string) {
	for i := range o.Indexers {
		o.Indexers[i].Name = hide(o.Indexers[i].Name)
	}
	for i := range o.Warnings {
		o.Warnings[i].Detail = hide(o.Warnings[i].Detail)
	}
	for i := range o.Troubles {
		t := &o.Troubles[i]
		t.Says, t.Stops, t.Title = hide(t.Says), hide(t.Stops), hide(t.Title)
		for j := range t.Fixes {
			t.Fixes[j].Name = hide(t.Fixes[j].Name)
		}
		for j := range t.Details {
			t.Details[j] = hide(t.Details[j])
		}
	}
}

func newOverview(st supervisor.Status, seen map[int]time.Time, top notices, now time.Time) overview {
	o := overview{notices: top, Any: len(st.Titles) > 0}
	var ready, next, stuck []supervisor.TitleStatus
	for _, t := range st.Titles {
		if t.Has(supervisor.Ready) {
			ready = append(ready, t)
		}
		if t.Has(supervisor.Coming) {
			o.Way = append(o.Way, newArrival(t))
		}
		if t.Stuck(now) && !t.NoIndexer { // or one cause would be there once for every title
			stuck = append(stuck, t)
		}
		if t.Upcoming != nil && t.Upcoming.At.Sub(now) <= comingUp {
			next = append(next, t)
		}
	}
	slices.SortStableFunc(ready, func(a, b supervisor.TitleStatus) int {
		// What there is nothing to watch of comes last.
		return cmp.Or(cmp.Compare(rank(a), rank(b)), b.Arrived.Compare(a.Arrived))
	})
	if len(ready) > shownReady {
		o.More, ready = len(ready), ready[:shownReady]
	}
	for _, t := range ready {
		o.Ready = append(o.Ready, newPoster(t, st, seen[t.About.TMDB], now))
	}
	if len(stuck) > shownStuck {
		o.Stuck, stuck = len(stuck)-shownStuck, stuck[:shownStuck]
	}
	for _, t := range stuck {
		o.Needs = append(o.Needs, newNeed(t, now))
	}
	if len(o.Way) > shownWay {
		o.MoreWay, o.Way = len(o.Way), o.Way[:shownWay]
	}
	if st.Usual > 0 {
		o.Usual = span(st.Usual)
	}
	o.Soon = newSoon(next, now)
	o.Troubles, o.Services = newRows(st, now)
	o.Storage = newStorage(st.Health)
	o.Indexers = newIndexers(st.Health)
	o.Unlooked = st.Health.At.IsZero()
	o.Warnings = unsaid(o.Warnings, st)
	return o
}

func rank(t supervisor.TitleStatus) int {
	if len(t.Seasons) > 0 && toWatch(t) == "" {
		return 1
	}
	return 0
}

func newPoster(t supervisor.TitleStatus, st supervisor.Status, seen, now time.Time) poster {
	p := poster{listed{TitleStatus: t, placed: placeOf(t, seen, now), Initials: initials(t.Title)}, "Film"}
	p.Home, _ = homes(st.Streams)
	if p.List = newBookmark(t, false, st.Follow, ""); p.List != nil {
		p.List.From = "overview"
	}
	p.Warns = warnings(t.Lacks, t.Blank, p.placed)
	switch {
	case len(t.Seasons) > 0:
		p.Watch = or(toWatch(t), "Nothing new yet")
	case t.Runtime > 0:
		p.Watch += ", " + short(time.Duration(t.Runtime)*time.Minute)
	}
	return p
}

func newNeed(t supervisor.TitleStatus, now time.Time) need {
	n := need{TitleStatus: t, What: "Can't find", Why: problem(t) + " " + looksAgain(t, now)}
	if part := missing(t); part != "" {
		n.What += " " + part + " of"
	}
	return n
}

// initials stand in for a poster that isn't there.
func initials(title string) string {
	var out []rune
	for _, word := range strings.Fields(title) {
		if strings.EqualFold(word, "the") && len(out) == 0 {
			continue
		}
		if r := []rune(word)[0]; unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToUpper(r))
		}
		if len(out) == 2 {
			break
		}
	}
	return string(out)
}

func newArrival(t supervisor.TitleStatus) arrival {
	a := arrival{TitleStatus: t, Initials: initials(t.Title), When: onItsWay(t)}
	a.Percent, a.Known = percent(t.Download)
	return a
}

func percent(d arr.Download) (done int, known bool) {
	if d.Size <= 0 {
		return 0, false
	}
	return min(max(int(100*(d.Size-d.Left)/d.Size), 0), 100), true
}

// newSoon lists what comes out next, soonest first.
func newSoon(titles []supervisor.TitleStatus, now time.Time) []soon {
	var out []soon
	slices.SortStableFunc(titles, func(a, b supervisor.TitleStatus) int { return a.Upcoming.At.Compare(b.Upcoming.At) })
	for _, t := range titles {
		s := soon{Path: titlePath(t.Kind, t.ID), Day: day(t.Upcoming.At, now), Title: t.Title, Part: "Film, to watch at home"}
		if u := t.Upcoming; u.Episode > 0 {
			s.Part = fmt.Sprintf("S%02d E%02d", u.Season, u.Episode)
		}
		out = append(out, s)
	}
	return out
}

// blank is a transparent pixel.
var blank = []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\x00\x00\x00!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")

func (h *handler) poster(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h.sendPoster(w, r, func() ([]byte, error) { return h.source.Poster(r.Context(), r.PathValue("kind"), id) })
}

const (
	// postersAtOnce is how many posters are held at a time. A page asks for dozens together, and each can be megabytes.
	postersAtOnce = 4
	// posterFor is how long a browser may take over one while others wait.
	posterFor = 30 * time.Second
)

func (h *handler) sendPoster(w http.ResponseWriter, r *http.Request, read func() ([]byte, error)) {
	select {
	case h.posters <- struct{}{}:
		defer func() { <-h.posters }()
	case <-r.Context().Done():
		return
	}
	image, err := read()
	// It can't be set for every kind of connection, and is taken off again as the next page may use this one.
	c := http.NewResponseController(w)
	_ = c.SetWriteDeadline(time.Now().Add(posterFor))
	defer func() { _ = c.SetWriteDeadline(time.Time{}) }()
	kind := http.DetectContentType(image)
	if err == nil && !strings.HasPrefix(kind, "image/") {
		err = errors.New("the poster is not an image")
	}
	if err != nil {
		h.log.Debug("no poster", "path", r.URL.Path, "err", err)
		// A browser would draw a broken image over the initials.
		w.Header().Set("Content-Type", "image/gif")
		_, _ = w.Write(blank)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(image)
}

// day names a day in the server's time zone, close to how people say it.
func day(at, now time.Time) string {
	at = at.In(now.Location())
	midnight := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()) }
	switch {
	case at.Before(midnight(now).AddDate(0, 0, 1)):
		return "Today"
	case at.Before(midnight(now).AddDate(0, 0, 2)):
		return "Tomorrow"
	case at.Before(midnight(now).AddDate(0, 0, 7)):
		return at.Format("Monday")
	}
	return at.Format("2 January")
}

// short is a length of time that fits in a small space.
func short(d time.Duration) string {
	minutes := max(int(d.Round(time.Minute)/time.Minute), 1)
	switch {
	case minutes < 60:
		return fmt.Sprintf("%d min", minutes)
	case d >= 48*time.Hour:
		return span(d)
	case minutes%60 == 0:
		return fmt.Sprintf("%d h", minutes/60)
	}
	return fmt.Sprintf("%d h %d min", minutes/60, minutes%60)
}
