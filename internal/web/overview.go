package web

import (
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
	// stuckAfter is how long a title may go without a release before it needs the user.
	stuckAfter = 48 * time.Hour
	// comingUp is how far ahead the overview looks.
	comingUp = 14 * 24 * time.Hour
	// shownReady is how many posters the overview has room for.
	shownReady = 12
)

type overview struct {
	notices
	Any        bool
	ReadyCount int
	ReadyNote  string
	WayNote    string
	NeedsNote  string
	Usual      string
	Needs      []row
	Ready      []poster
	Way        []arrival
	Soon       []soon
}

// ReadyTitles is how many titles are ready, in words.
func (o overview) ReadyTitles() string { return plural(o.ReadyCount, "title") }

// WayTitles is how many titles are on their way, in words.
func (o overview) WayTitles() string { return plural(len(o.Way), "title") }

// NeedsTitles is how many titles need the user, in words.
func (o overview) NeedsTitles() string { return plural(len(o.Needs), "title") }

// poster is a title that can be watched. Of is 0 for a movie.
type poster struct {
	supervisor.TitleStatus
	Initials    string
	About, More string
	Have, Of    int
}

// arrival is a title on its way. Percent is only known when Known is set.
type arrival struct {
	Path                string
	Title, Part, Detail string
	Percent             int
	Known               bool
}

type soon struct {
	Path, Day, Title, Part string
}

func (h *handler) overview(w http.ResponseWriter, r *http.Request) {
	h.withStatus(w, r, "overview", func(st supervisor.Status, top notices) any { return newOverview(st, top, h.now()) })
}

// stuck reports whether a title has gone without a release for so long that it needs the user.
func stuck(t supervisor.TitleStatus, now time.Time) bool {
	return t.CanSearch() && t.Reason != "" && now.Sub(t.Since) >= stuckAfter
}

func newOverview(st supervisor.Status, top notices, now time.Time) overview {
	o := overview{notices: top, Any: len(st.Titles) > 0, Usual: "–"}
	shows, films := 0, 0
	var newest, longest time.Duration
	var next []supervisor.TitleStatus
	for _, t := range st.Titles {
		if ready := t.Count(supervisor.Ready); t.State == supervisor.Ready || ready > 0 {
			if len(t.Seasons) > 0 {
				shows++
			} else {
				films++
			}
			if len(o.Ready) < shownReady {
				o.Ready = append(o.Ready, newPoster(t, ready))
			}
		}
		if t.State == supervisor.Coming || t.Count(supervisor.Coming) > 0 {
			o.Way = append(o.Way, newArrival(t, now))
			if t.Grab != nil {
				if age := now.Sub(t.Grab.At); newest == 0 || age < newest {
					newest = age
				}
			}
		}
		if waited := now.Sub(t.Since); stuck(t, now) {
			r := newRow(t, now)
			r.Pill = "Not found in " + span(waited)
			o.Needs = append(o.Needs, r)
			longest = max(longest, waited)
		}
		if t.Upcoming != nil && t.Upcoming.At.Sub(now) <= comingUp {
			next = append(next, t)
		}
	}
	o.ReadyCount = shows + films
	o.ReadyNote = plural(shows, "show") + ", " + plural(films, "film")
	if o.ReadyCount == 0 {
		o.ReadyNote = "Nothing yet"
	}
	o.WayNote = "Nothing right now"
	if len(o.Way) > 0 {
		o.WayNote = "Downloading or being added"
	}
	if newest > 0 {
		o.WayNote = "Sent " + ago(newest)
	}
	o.NeedsNote = "All found or still new"
	if longest > 0 {
		o.NeedsNote = "Longest wait is " + span(longest)
	}
	if st.Usual > 0 {
		o.Usual = short(st.Usual)
	}
	o.Soon = newSoon(next, now)
	return o
}

func newPoster(t supervisor.TitleStatus, ready int) poster {
	p := poster{TitleStatus: t, Initials: initials(t.Title), About: "Film"}
	if len(t.Seasons) == 0 {
		if t.Runtime > 0 {
			p.About += ", " + short(time.Duration(t.Runtime)*time.Minute)
		}
		p.More = t.Quality
		return p
	}
	aired := t.Aired()
	p.About, p.Have = "Show, "+plural(len(aired), "season"), ready
	for _, s := range aired {
		p.Of += len(s.Episodes)
	}
	// Deleted episodes are the ones the user has finished with.
	p.Of -= t.Count(supervisor.Deleted)
	p.More = fmt.Sprintf("%d of %s ready", p.Have, plural(p.Of, "episode"))
	return p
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

func newArrival(t supervisor.TitleStatus, now time.Time) arrival {
	a := arrival{Path: titlePath(t.Kind, t.ID), Title: t.Title, Part: "Film"}
	if n := t.Count(supervisor.Coming); n > 0 {
		a.Part = plural(n, "episode")
	}
	if g := t.Grab; g != nil {
		parts := []string{"Sent " + ago(now.Sub(g.At))}
		if g.Quality != "" {
			parts = append(parts, g.Quality)
		}
		a.Detail = strings.Join(append(parts, plural(g.Seeders, "seeder")), " · ")
	}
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
		s := soon{Path: titlePath(t.Kind, t.ID), Day: day(t.Upcoming.At, now), Title: t.Title, Part: "Film, home release"}
		if u := t.Upcoming; u.Episode > 0 {
			s.Part = fmt.Sprintf("Season %d, episode %d", u.Season, u.Episode)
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
	image, err := h.source.Poster(r.Context(), r.PathValue("kind"), id)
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
