package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

type forYou struct {
	notices
	Rows  []shelf
	Empty string // what to say when there are no rows
}

type shelf struct {
	Heading string
	Picks   []pick
}

type pick struct {
	feed.Pick
	Initials, About string
}

func (h *handler) forYou(w http.ResponseWriter, r *http.Request) {
	f, err := h.source.ForYou(r.Context())
	if err != nil {
		h.unreadable(w, err)
		return
	}
	v := forYou{
		notices: notices{DryRun: f.DryRun, Notice: answered(r.URL.Query().Get("done"))},
		Empty:   "Your first suggestions are being made. That takes a few minutes, and this page shows them once they're ready.",
	}
	if !f.At.IsZero() {
		v.Checked = "Updated " + ago(h.now().Sub(f.At)) + ", and once a day."
		v.Empty = "Nothing to suggest right now. Watch, rate or add a few titles in Plex, and there will be more to go on tomorrow."
	}
	if f.Err != nil {
		v.Warnings = append(v.Warnings, "The latest try at new suggestions didn't finish, and is tried again within an hour: "+f.Err.Error())
	}
	for _, row := range f.Rows {
		s := shelf{Heading: row.Heading}
		for _, p := range row.Picks {
			about := "Film"
			if p.Kind != "movie" {
				about = "Show"
			}
			if p.Year > 0 {
				about = strconv.Itoa(p.Year) + ", " + about
			}
			s.Picks = append(s.Picks, pick{Pick: p, Initials: initials(p.Name), About: about})
		}
		v.Rows = append(v.Rows, s)
	}
	h.render(w, http.StatusOK, "foryou", v)
}

// answered says what the button that was just pressed did.
func answered(done string) string {
	switch done {
	case "add":
		return "Added to your Plex watchlist. It's fetched in the next check."
	case "dry":
		return "This is a dry run, so it wasn't added to your watchlist."
	case "seen":
		return "Hidden, as you've seen it."
	case "no":
		return "Hidden for good. The next suggestions have less like it."
	}
	return ""
}

// answer does what a button on a suggestion says.
func (h *handler) answer(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	dismiss := func(why store.Mark) func(context.Context, string, string) error {
		return func(ctx context.Context, kind, id string) error { return h.source.Dismiss(ctx, kind, id, why) }
	}
	done := r.PostFormValue("answer")
	do := map[string]func(context.Context, string, string) error{
		"add": h.source.AddSuggested, "seen": dismiss(store.Seen), "no": dismiss(store.NotInterested),
	}[done]
	if do == nil {
		http.Error(w, "That isn't an answer supervisarr knows. Go back and reload the page.", http.StatusBadRequest)
		return
	}
	err := do(r.Context(), r.PostFormValue("kind"), r.PostFormValue("id"))
	switch {
	case errors.Is(err, supervisor.ErrDryRun):
		done = "dry"
	case errors.Is(err, supervisor.ErrUnknownTitle):
		http.Error(w, "That title is no longer suggested. Go back and reload the page.", http.StatusNotFound)
		return
	case err != nil:
		h.log.Error("could not answer a suggestion", "answer", done, "err", err)
		http.Error(w, "That didn't work. Go back and try again; the log has the details.", http.StatusBadGateway)
		return
	case done == "add":
		h.wake()
	}
	http.Redirect(w, r, "/for-you?done="+done, http.StatusSeeOther)
}

func (h *handler) suggestedPoster(w http.ResponseWriter, r *http.Request) {
	image, err := h.source.SuggestedPoster(r.Context(), r.PathValue("kind"), r.PathValue("id"))
	h.sendPoster(w, r, image, err)
}
