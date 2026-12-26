package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

type offersPage struct {
	Filter  filter
	Titles  []offer
	Add     string // what the button for a title that isn't kept says
	Streams bool
	Problem string
}

// Count is how many titles were found, in words, or "" when that isn't known.
func (p offersPage) Count() string {
	if p.Problem != "" && len(p.Titles) == 0 {
		return ""
	}
	return plural(len(p.Titles), "title")
}

type offer struct {
	supervisor.Offer
	Initials, About string
	Seasons         int
	Space           *space
}

// space is what keeping a title takes, in words and in percent of what is free.
type space struct {
	Needs, Free, Left string
	Percent           int
	Short             bool // it doesn't fit
}

func newSpace(r supervisor.Room) *space {
	if r.Free == nil && r.Needs == 0 {
		return nil
	}
	var s space
	// Rounded first, so that the figures on the page add up.
	needs := rounded(r.Needs)
	if needs > 0 {
		s.Needs = bytesOf(needs)
	}
	if r.Free != nil {
		free := rounded(*r.Free)
		s.Free = bytesOf(free)
		if needs > 0 {
			s.Short = r.Needs >= *r.Free
			s.Left = bytesOf(max(free-needs, 0))
			s.Percent = 100
			if !s.Short {
				s.Percent = int(needs * 100 / free)
			}
		}
	}
	return &s
}

// rounded is a size as a page shows it: anything finer looks like more than an estimate.
func rounded(n int64) int64 {
	step := int64(1e8)
	switch {
	case n >= 1e12:
		step = 1e11
	case n >= 1e10:
		step = 1e9
	}
	return (n + step/2) / step * step
}

func bytesOf(n int64) string {
	size, unit := float64(n)/1e9, "GB"
	if size >= 1000 {
		size, unit = size/1000, "TB"
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", size), ".0") + " " + unit
}

// offers draws what a search for something new turned up. The Titles page loads it after itself, as
// Radarr and Sonarr look online and that takes a few seconds.
func (h *handler) offers(w http.ResponseWriter, r *http.Request) {
	f := readFilter(r.URL.RawQuery)
	p := offersPage{Filter: f}
	if f.Find == "" {
		http.Redirect(w, r, "/titles", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	found, err := h.source.Offer(ctx, f.Find)
	if err != nil {
		h.log.Error("could not search for something new", "err", err)
		p.Problem = "Radarr or Sonarr didn't answer, so some titles may be missing. Search again in a moment."
	}
	p.Streams, p.Add = found.Streams, "Add"
	if p.Streams {
		p.Add = "Stream"
	}
	for _, o := range found.Titles {
		if f.Kind == "" || o.Kind == f.Kind {
			p.Titles = append(p.Titles, newOffer(o))
		}
	}
	h.render(w, http.StatusOK, "new", p)
}

func newOffer(o supervisor.Offer) offer {
	out := offer{Offer: o, Initials: initials(o.Title), Space: newSpace(o.Room)}
	parts := []string{"Film"}
	if o.Kind != "movie" {
		parts[0] = "Show"
		for _, s := range o.Seasons {
			if s.Number > 0 {
				out.Seasons++
			}
		}
	}
	if o.Year > 0 {
		parts[0] += " from " + strconv.Itoa(o.Year)
	}
	switch {
	case out.Seasons > 0:
		parts = append(parts, plural(out.Seasons, "season"))
	case o.Kind == "movie" && o.Runtime > 0:
		parts = append(parts, plural(o.Runtime, "minute"))
	}
	out.About = strings.Join(parts, ", ")
	return out
}

func (h *handler) foundPoster(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	image, err := h.source.FoundPoster(r.Context(), r.PathValue("kind"), id)
	h.sendPoster(w, r, image, err)
}

// pickOffer does what a button on a title that was found says.
func (h *handler) pickOffer(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<13) // the filter holds what was typed
	done, kind := r.PostFormValue("do"), r.PostFormValue("kind")
	do := map[string]func(context.Context, string, int) error{
		"stream": h.source.Stream, "keep": h.source.KeepNew, "undo": h.source.Undo,
	}[done]
	id, err := strconv.Atoi(r.PostFormValue("id"))
	if do == nil || err != nil {
		http.Error(w, "That isn't something supervisarr can do. Go back and reload the page.", http.StatusBadRequest)
		return
	}
	err = do(r.Context(), kind, id)
	switch {
	case errors.Is(err, supervisor.ErrDryRun):
		done = "dry"
	case errors.Is(err, supervisor.ErrHaveIt):
		done = "there"
	case errors.Is(err, supervisor.ErrUnknownTitle):
		http.Error(w, "That search is too old. Go back and search again.", http.StatusNotFound)
		return
	case errors.Is(err, supervisor.ErrNotOnPlex):
		http.Error(w, "Plex doesn't know this title, so it can't go on your watchlist. You can still keep it for good.", http.StatusConflict)
		return
	case errors.Is(err, supervisor.ErrNowhereToKeep):
		http.Error(w, "There is no permanent library to keep it in yet. Check libraries.permanent in the settings, or try again after the first check.", http.StatusConflict)
		return
	case err != nil:
		h.log.Error("could not do what the page asked", "action", done, "err", err)
		http.Error(w, "Plex, Radarr or Sonarr didn't answer. Go back and try again; the log has the details.", http.StatusBadGateway)
		return
	default:
		h.wake()
	}
	query := readFilter(r.PostFormValue("filter")).query()
	query.Set("new", done)
	if done == "stream" {
		query.Set("on", kind+" "+strconv.Itoa(id))
	}
	http.Redirect(w, r, "/titles?"+query.Encode(), http.StatusSeeOther)
}

// undo is the title that was just added.
type undo struct {
	Kind   string
	ID     int
	Filter filter
}

// offerNotice says what the button that was just pressed did. on is the title that can be undone.
func offerNotice(done, on string, f filter) (string, *undo) {
	switch done {
	case "stream":
		kind, id, _ := strings.Cut(on, " ")
		tmdb, err := strconv.Atoi(id)
		if err != nil || !slices.Contains([]string{"movie", "series"}, kind) {
			return "Added to your Plex watchlist.", nil
		}
		return "Added to your Plex watchlist. It's looked for in the next check.", &undo{kind, tmdb, f}
	case "keep":
		return "Keeping it. It's downloaded for good, starting in the next check.", nil
	case "undo":
		return "Taken off your watchlist again.", nil
	case "there":
		return "Radarr or Sonarr has that one already.", nil
	case "dry":
		return "This is a dry run, so nothing was changed.", nil
	}
	return "", nil
}
