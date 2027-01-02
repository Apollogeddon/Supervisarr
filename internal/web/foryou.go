package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

type forYou struct {
	notices
	Rows   []shelf
	Genres []genreChip // none when there is nothing to filter by
	onForYou
	Back string // from all of a row
	// Addable is whether any of them has that button.
	Addable bool
	Adds    string // what the buttons that put one on the watchlist say
	Empty   string // what to say when there are no rows
}

type genreChip struct {
	Name, Path string
	On         bool
}

// rowTitles is how many titles a row has on the page. A longer one has a page with all of it.
const rowTitles = 20

type shelf struct {
	Heading string
	Picks   []pick
	Titles  int    // that it has in all
	All     string // the page with every one, when they aren't all here
}

// onForYou is where somebody is: one genre, all of a row, or neither. The genre is as in the address.
type onForYou struct{ Genre, Row string }

func readOnForYou(get func(string) string) onForYou {
	return onForYou{strings.ToLower(get("genre")), get("row")}
}

func (o onForYou) query() url.Values {
	q := url.Values{}
	if o.Genre != "" {
		q.Set("genre", o.Genre)
	}
	if o.Row != "" {
		q.Set("row", o.Row)
	}
	return q
}

// path is its address, after an answer when done isn't "".
func (o onForYou) path(done string) string {
	q := o.query()
	if done != "" {
		q.Set("done", done)
	}
	return withQuery("/for-you", q)
}

// Of is the address of a title, or of what belongs to it, which leads back to where it was picked from.
func (o onForYou) Of(path string) string { return withQuery(path, o.query()) }

func withQuery(path string, q url.Values) string {
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

type pick struct {
	feed.Pick
	Initials, About string
	NotLive         bool // it can't be added yet
	Finished        bool // it's there to watch again
	ToCome          bool // it isn't out yet
	Add             string
	Path            string // of its own page
	Seen            string // what asks how much of a show was watched
}

func (h *handler) forYou(w http.ResponseWriter, r *http.Request) {
	at := readOnForYou(r.URL.Query().Get)
	f, err := h.source.ForYou(r.Context(), at.Genre)
	if err != nil {
		h.unreadable(w, r, "For You", err)
		return
	}
	v := forYou{
		Adds:    addWord(f.Streams),
		notices: notices{DryRun: f.DryRun, Trial: trial(f.Limits), Notice: answered(r.URL.Query().Get("done"))},
		Empty:   "Your first suggestions are being made. That takes a few minutes, and this page shows them once they're ready.",
	}
	if !f.At.IsZero() {
		v.Checked = "Updated " + ago(h.now().Sub(f.At)) + ", and once a day."
		v.Empty = "Nothing to suggest right now. Watch, rate or add a few titles in Plex, and there will be more to go on tomorrow."
	}
	at.Genre = strings.ToLower(f.Genre)
	if !slices.ContainsFunc(f.Rows, func(row feed.Row) bool { return row.Heading == at.Row }) {
		at.Row = "" // the latest suggestions don't have it
	}
	v.onForYou = at
	if at.Genre != "" {
		v.Empty = "Nothing more to suggest in " + v.Genre + " right now. It looks for more once a day."
	}
	if len(f.Genres) > 0 {
		v.Genres = []genreChip{{"All", "/for-you", f.Genre == ""}}
	}
	for _, g := range f.Genres {
		v.Genres = append(v.Genres, genreChip{g, onForYou{Genre: strings.ToLower(g)}.path(""), g == f.Genre})
	}
	if f.Err != nil {
		v.Warnings = append(v.Warnings, warning{"The latest try at new suggestions didn't finish. It's tried again within an hour.", f.Err.Error(), f.Err})
	}
	later := addWord(false) // there is nothing to stream yet
	for i, row := range f.Rows {
		s := shelf{Heading: row.Heading, Titles: len(row.Picks)}
		switch {
		case at.Row == row.Heading:
			v.Back = onForYou{Genre: at.Genre}.path("") + "#row-" + strconv.Itoa(i)
		case at.Row != "":
			continue
		case s.Titles > rowTitles:
			row.Picks, s.All = row.Picks[:rowTitles], onForYou{at.Genre, row.Heading}.path("")
		}
		for _, p := range row.Picks {
			about, add, toCome := "Film", addWord(f.Streams), p.Released.After(h.now())
			if p.Kind != "movie" {
				about = "Show"
			}
			if toCome {
				about, add = outOn(p.Released), later
				if v.Adds != later {
					v.Adds = addWord(f.Streams) + " or " + later
				}
			} else if p.Year > 0 {
				about += " from " + strconv.Itoa(p.Year)
			}
			s.Picks = append(s.Picks, pick{Pick: p, Initials: initials(p.Name), About: about, NotLive: f.NotLive[p.Key], Finished: row.Heading == feed.WatchAgain, ToCome: toCome, Add: add, Path: at.Of(suggestionPath(p.Kind, p.ID)), Seen: at.Of("/for-you/watched/" + url.PathEscape(p.Kind) + "/" + url.PathEscape(p.ID))})
			v.Addable = v.Addable || !p.Ready && !f.NotLive[p.Key]
		}
		v.Rows = append(v.Rows, s)
	}
	h.render(w, http.StatusOK, "foryou", v)
}

// outOn says when a suggested title comes out. The last day of a year stands for a date that isn't known.
func outOn(at time.Time) string {
	if at.Month() == time.December && at.Day() == 31 {
		return "Out in " + strconv.Itoa(at.Year())
	}
	return "Out " + at.Format("2 January 2006")
}

func suggestionPath(kind, id string) string {
	return "/for-you/" + url.PathEscape(kind) + "/" + url.PathEscape(id)
}

// answered says what the button that was just pressed did.
func answered(done string) string {
	switch done {
	case "add":
		return "Added to your Plex watchlist. It's fetched in the next check, or once it's out."
	case "dry":
		return "This is a dry run, so it wasn't added to your watchlist."
	case "seen":
		return "Watched in Plex. Your next suggestions take it into account."
	case "seen-dry":
		return "This is a dry run, so Plex isn't told that you watched it."
	case "unseen":
		return "No longer watched, in Plex as well."
	case "no":
		return "Hidden for good. The next suggestions have less like it."
	}
	return ""
}

// answer does what a button on a suggestion says.
func (h *handler) answer(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	done, at := r.PostFormValue("answer"), readOnForYou(r.PostFormValue)
	do := map[string]func(context.Context, string, string) error{
		"add": h.source.AddSuggested,
		"no": func(ctx context.Context, kind, id string) error {
			return h.source.Dismiss(ctx, kind, id, store.NotInterested)
		},
	}[done]
	refuse := func(status int, why failure) { h.fail(w, status, why.at("For You", at.path(""), "For You")) }
	if do == nil {
		refuse(http.StatusBadRequest, failure{What: "supervisarr didn't understand that button", Instead: oldPage})
		return
	}
	err := do(r.Context(), r.PostFormValue("kind"), r.PostFormValue("id"))
	switch {
	case errors.Is(err, supervisor.ErrDryRun):
		done = "dry"
	case errors.Is(err, supervisor.ErrNotLive):
		refuse(http.StatusConflict, notLive)
		return
	case errors.Is(err, supervisor.ErrUnknownTitle):
		refuse(http.StatusNotFound, notSuggested)
		return
	case err != nil:
		h.log.Error("could not answer a suggestion", "answer", done, "err", err)
		refuse(http.StatusBadGateway, failure{What: "That didn't work", Instead: "Try again in a moment. supervisarr's log has the details."})
		return
	case done == "add":
		h.wake()
	}
	http.Redirect(w, r, at.path(done), http.StatusSeeOther)
}

func (h *handler) suggestedPoster(w http.ResponseWriter, r *http.Request) {
	h.sendPoster(w, r, func() ([]byte, error) {
		return h.source.SuggestedPoster(r.Context(), r.PathValue("kind"), r.PathValue("id"))
	})
}
