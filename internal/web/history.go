package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const historyHome = "/for-you/history"

// historySorts are those of the library that say something here.
var historySorts = []sorting{{"", "Last watched"}, {byName, "Name"}, {byGenre, "Genre"}, {byScore, "Score"}}

// historyView is what of the watch history is shown.
type historyView struct {
	Kind, Find, Sort string
	Page             int
}

func readHistoryView(raw string) historyView {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return historyView{}
	}
	v := historyView{Kind: q.Get("kind"), Find: strings.TrimSpace(q.Get("find")), Sort: q.Get("sort")}
	if v.Kind != "movie" && v.Kind != "series" {
		v.Kind = ""
	}
	if !slices.ContainsFunc(historySorts, func(s sorting) bool { return s.sort == v.Sort }) {
		v.Sort = ""
	}
	if page, err := strconv.Atoi(q.Get("page")); err == nil && page > 1 && page < 1000 {
		v.Page = page
	}
	return v
}

func (v historyView) values() url.Values {
	q := url.Values{}
	for name, value := range map[string]string{"kind": v.Kind, "find": v.Find, "sort": v.Sort} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if v.Page > 1 {
		q.Set("page", strconv.Itoa(v.Page))
	}
	return q
}

// Query is the view as the forms of the page carry it.
func (v historyView) Query() string { return v.values().Encode() }

// Path is the address of the view, which says what was done when that isn't "".
func (v historyView) Path(done string) string {
	q := v.values()
	if done != "" {
		q.Set("done", done)
	}
	return withQuery(historyHome, q)
}

// historyPage lists what was watched, which is what the suggestions learn from.
type historyPage struct {
	View   historyView
	Notice string
	Kinds  []historyKind
	Sorts  []choice
	Count  int
	Grid   []historyRow
	More   string
	None   string // what an empty list says
}

type historyKind struct {
	Name, Path string
	Titles     int
	On         bool
}

type historyRow struct {
	Kind, ID, Title, Initials string
	Group                     string // what starts with it: a month or a genre
	When                      string
	Part                      string // how much of it, when that isn't all
	Home                      *badge
	CanUndo, Gone             bool
	Path                      string // or "" when it has no page
	Rated                     string
	View                      string
}

func (h *handler) history(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	seen, err := h.source.History(ctx)
	if err != nil {
		h.log.Error("could not read the watch history", "err", err)
		h.fail(w, http.StatusBadGateway, noAnswer("Plex").at("For You", "/for-you", "For You"))
		return
	}
	p := newHistoryPage(seen, readHistoryView(r.URL.RawQuery), h.source.Settings().Watchlist.Mode == config.Stream, h.now())
	switch r.URL.Query().Get("done") {
	case "unwatched":
		p.Notice = "No longer watched. Plex hears of it in the next check."
	case "dry":
		p.Notice = "This is a dry run, so nothing was changed."
	}
	h.render(w, http.StatusOK, "history", p)
}

// historyOrder is that of the library, and by when a title was watched otherwise.
func historyOrder(by string) func(a, b supervisor.Viewed) int {
	return func(a, b supervisor.Viewed) int {
		first := 0
		switch by {
		case "":
			first = b.At.Compare(a.At)
		case byGenre:
			first = cmp.Or(cmp.Compare(btoi(a.Genre == ""), btoi(b.Genre == "")), cmp.Compare(a.Genre, b.Genre))
		case byScore:
			first = cmp.Compare(b.Score, a.Score)
		}
		return cmp.Or(first, cmp.Compare(plainName(a.Title), plainName(b.Title)))
	}
}

func newHistoryPage(seen []supervisor.Viewed, view historyView, streams bool, now time.Time) historyPage {
	p := historyPage{View: view, None: "Nothing watched yet."}
	if view.Find != "" || view.Kind != "" {
		p.None = "No titles match."
	}
	count := map[string]int{}
	var on []supervisor.Viewed
	for _, v := range seen {
		if !strings.Contains(strings.ToLower(v.Title), strings.ToLower(view.Find)) {
			continue
		}
		count[""]++
		count[v.Kind]++
		if view.Kind == "" || v.Kind == view.Kind {
			on = append(on, v)
		}
	}
	slices.SortStableFunc(on, historyOrder(view.Sort))
	p.Count = len(on)
	if n := max(view.Page, 1) * gridTitles; n < len(on) {
		next := view
		next.Page = max(view.Page, 1) + 1
		on, p.More = on[:n], next.Path("")
	}
	group := ""
	for _, v := range on {
		row := newHistoryRow(v, view, streams, now)
		in := ""
		switch view.Sort {
		case "":
			if in = "No date"; !v.At.IsZero() {
				in = v.At.In(now.Location()).Format("January 2006")
			}
		case byGenre:
			in = or(v.Genre, "No genre")
		}
		if in != group {
			row.Group, group = in, in
		}
		p.Grid = append(p.Grid, row)
	}
	kinds := map[string]string{"": "All", "series": "Shows", "movie": "Films"}
	first := view
	first.Page = 0
	for _, kind := range []string{"", "series", "movie"} {
		to := first
		to.Kind = kind
		p.Kinds = append(p.Kinds, historyKind{Name: kinds[kind], Path: to.Path(""), Titles: count[kind], On: kind == view.Kind})
	}
	for _, s := range historySorts {
		to := first
		to.Sort = s.sort
		p.Sorts = append(p.Sorts, choice{Name: s.name, Path: to.Path(""), On: s.sort == view.Sort})
	}
	return p
}

func newHistoryRow(v supervisor.Viewed, view historyView, streams bool, now time.Time) historyRow {
	row := historyRow{Kind: v.Kind, ID: v.ID, Title: v.Title, Initials: initials(v.Title), CanUndo: v.CanUndo, Gone: v.Gone, View: view.Query()}
	if v.App > 0 {
		row.Path = titlePath(v.Kind, v.App)
	}
	watchlist, kept := homes(streams)
	switch {
	case v.Kept:
		row.Home = &kept
	case v.Streamed:
		row.Home = &watchlist
	}
	switch {
	case v.Kind == "movie" || v.Of > 0 && v.Seen >= v.Of:
	case v.Of > 0:
		row.Part = fmt.Sprintf("%d of %d episodes", v.Seen, v.Of)
	default:
		row.Part = plural(v.Seen, "episode")
	}
	if view.Sort == byScore && v.Score > 0 {
		row.Rated = strconv.FormatFloat(v.Score, 'f', 1, 64)
	}
	if row.When = "Played"; v.Ticked {
		row.When = "Marked"
	}
	if !v.At.IsZero() {
		as := " 2 Jan 2006"
		if view.Sort == "" {
			as = " 2 Jan" // as the heading says the year
		}
		row.When += v.At.In(now.Location()).Format(as)
	}
	return row
}

// Asks is the address of what the dialog asks about a show.
func (r historyRow) Asks() string {
	return withQuery(historyHome+"/parts/"+url.PathEscape(r.ID), url.Values{"view": {r.View}})
}

// historyAsk is which part of a show to take back.
type historyAsk struct {
	sees
	View string
}

func (h *handler) historyPart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	v, episodes, err := h.source.HistoryEpisodes(ctx, r.PathValue("id"))
	if err != nil {
		h.log.Error("could not read the episodes of a title in the watch history", "err", err)
		http.Error(w, "The episodes couldn't be read.", http.StatusBadGateway)
		return
	}
	out := historyAsk{sees{Kind: v.Kind, ID: v.ID, Name: v.Title, Count: plural(v.Seen, "episode")}, readHistoryView(r.URL.Query().Get("view")).Query()}
	for _, e := range episodes {
		out.add(e.Season, e.Episode)
	}
	h.render(w, http.StatusOK, "unwatch-part", out)
}

func (h *handler) historyPoster(w http.ResponseWriter, r *http.Request) {
	h.sendPoster(w, r, func() ([]byte, error) {
		return h.source.HistoryPoster(r.Context(), r.PathValue("kind"), r.PathValue("id"))
	})
}

// unwatch takes back that a title in the watch history was watched.
func (h *handler) unwatch(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<13) // the view holds what was typed
	view := readHistoryView(r.PostFormValue("view"))
	refuse := func(status int, why failure) { h.fail(w, status, why.at("For You", view.Path(""), "Watch history")) }
	part, err := partIn(r)
	if err != nil {
		refuse(http.StatusBadRequest, failure{What: "supervisarr didn't understand that button", Instead: oldPage})
		return
	}
	done := "unwatched"
	err = h.source.Unwatch(r.Context(), r.PostFormValue("kind"), r.PostFormValue("id"), part)
	switch {
	case errors.Is(err, supervisor.ErrDryRun):
		done = "dry"
	case errors.Is(err, supervisor.ErrNotLive):
		refuse(http.StatusConflict, notLive)
		return
	case errors.Is(err, supervisor.ErrUnknownTitle):
		refuse(http.StatusNotFound, failure{What: "That title isn't in your watch history any more", Instead: "Nothing was changed."})
		return
	case errors.Is(err, supervisor.ErrNoSeason):
		refuse(http.StatusConflict, failure{What: "There are no episodes of that", Instead: "Pick another season or episode."})
		return
	case err != nil:
		h.log.Error("could not mark a title as unwatched", "err", err)
		refuse(http.StatusBadGateway, noAnswer("Plex"))
		return
	default:
		h.wake()
	}
	http.Redirect(w, r, view.Path(done), http.StatusSeeOther)
}
