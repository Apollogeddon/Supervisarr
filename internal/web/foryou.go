package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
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
	Genre  string      // as in the address, or ""
	// Addable is whether any of them has that button.
	Addable bool
	Adds    string // what the buttons that put one on the watchlist say
	Empty   string // what to say when there are no rows
}

type genreChip struct {
	Name, Path string
	On         bool
}

type shelf struct {
	Heading string
	Picks   []pick
}

type pick struct {
	feed.Pick
	Initials, About string
	NotLive         bool // it can't be added yet
	Finished        bool // it's there to watch again
	ToCome          bool // it isn't out yet
	Add             string
	Path            string // of its own page
}

func (h *handler) forYou(w http.ResponseWriter, r *http.Request) {
	f, err := h.source.ForYou(r.Context(), r.URL.Query().Get("genre"))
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
	if f.Genre != "" {
		v.Genre = strings.ToLower(f.Genre)
		v.Empty = "Nothing more to suggest in " + v.Genre + " right now. It looks for more once a day."
	}
	if len(f.Genres) > 0 {
		v.Genres = []genreChip{{"All", forYouPath("", ""), f.Genre == ""}}
	}
	for _, g := range f.Genres {
		v.Genres = append(v.Genres, genreChip{g, forYouPath(g, ""), g == f.Genre})
	}
	if f.Err != nil {
		v.Warnings = append(v.Warnings, warning{"The latest try at new suggestions didn't finish. It's tried again within an hour.", f.Err.Error(), f.Err})
	}
	later := addWord(false) // there is nothing to stream yet
	for _, row := range f.Rows {
		s := shelf{Heading: row.Heading}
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
			s.Picks = append(s.Picks, pick{Pick: p, Initials: initials(p.Name), About: about, NotLive: f.NotLive[p.Key], Finished: row.Heading == feed.WatchAgain, ToCome: toCome, Add: add, Path: suggestionPath(p.Kind, p.ID, f.Genre)})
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

// forYouPath is the address of the page with only one genre, after an answer. Either can be "".
func forYouPath(genre, done string) string {
	q := url.Values{}
	if genre != "" {
		q.Set("genre", strings.ToLower(genre))
	}
	if done != "" {
		q.Set("done", done)
	}
	if len(q) == 0 {
		return "/for-you"
	}
	return "/for-you?" + q.Encode()
}

// suggestionPath is the page of a suggestion, which leads back to the genre it was picked from.
func suggestionPath(kind, id, genre string) string {
	path := "/for-you/" + url.PathEscape(kind) + "/" + url.PathEscape(id)
	if genre != "" {
		path += "?" + url.Values{"genre": {strings.ToLower(genre)}}.Encode()
	}
	return path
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
	done, genre := r.PostFormValue("answer"), r.PostFormValue("genre")
	do := map[string]func(context.Context, string, string) error{
		"add": h.source.AddSuggested,
		"no": func(ctx context.Context, kind, id string) error {
			return h.source.Dismiss(ctx, kind, id, store.NotInterested)
		},
	}[done]
	refuse := func(status int, why failure) { h.fail(w, status, why.at("For You", forYouPath(genre, ""), "For You")) }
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
	http.Redirect(w, r, forYouPath(genre, done), http.StatusSeeOther)
}

func (h *handler) suggestedPoster(w http.ResponseWriter, r *http.Request) {
	image, err := h.source.SuggestedPoster(r.Context(), r.PathValue("kind"), r.PathValue("id"))
	h.sendPoster(w, r, image, err)
}
