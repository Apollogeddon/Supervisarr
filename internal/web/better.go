package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// betterPage lists what there is a better copy of. Swapping one is up to the user.
type betterPage struct {
	Progress string
	Total    string
	Warning  string
	Partly   string
	Shelves  []betterShelf
	Looking  bool // not everything was looked at yet
}

type betterShelf struct {
	Name, About string
	Copies      []betterCopy
}

type betterCopy struct {
	Kind, Title, Initials string
	ID, Season            int
	Better, Have          string // what each copy is
	Release               string
	Swapping              bool
}

// Part is the season, or "" for a film.
func (c betterCopy) Part() string {
	if c.Season == 0 {
		return ""
	}
	return fmt.Sprintf("Season %d", c.Season)
}

func (h *handler) better(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	found, err := h.source.BetterCopies(ctx)
	if err != nil {
		h.log.Error("could not list the better copies", "err", err)
		h.fail(w, http.StatusBadGateway, noAnswer(appOf("")).at("Titles", "/titles", "Titles"))
		return
	}
	h.render(w, http.StatusOK, "better", newBetterPage(found))
}

func newBetterPage(found supervisor.BetterCopies) betterPage {
	p := betterPage{Looking: found.Looked < found.Of}
	switch {
	case found.Of == 0:
		p.Progress = "There is nothing to compare yet."
	case p.Looking:
		p.Progress = fmt.Sprintf("Compared %d of %d seasons and films so far. The rest takes about %s.", found.Looked, found.Of, span(found.Left))
	default:
		p.Progress = fmt.Sprintf("Compared all %d seasons and films. Each is compared again after a month, or when its files change.", found.Of)
	}
	if found.Failed > 0 {
		p.Warning = plural(found.Failed, "search") + " didn't work, and will be tried again."
		if found.Failed > 1 {
			p.Warning = fmt.Sprintf("%d searches didn't work, and will be tried again.", found.Failed)
		}
	}
	switch {
	case found.Partly == 1:
		p.Partly = "1 was compared while an indexer was down, and is compared again once it's back."
	case found.Partly > 1:
		p.Partly = fmt.Sprintf("%d were compared while an indexer was down, and are compared again once it's back.", found.Partly)
	}
	sure := betterShelf{Name: "Downloads", About: "Biggest improvement first."}
	guess := betterShelf{Name: "Can't be sure", About: "Nothing says which release these files are, so yours may be better than its score."}
	streams := betterShelf{Name: "Streaming", About: "Swapping these takes almost no space."}
	var more int64
	for _, c := range found.Copies {
		b := betterCopy{
			Kind: c.Kind, ID: c.ID, Title: c.Title, Initials: initials(c.Title), Season: c.Season, Swapping: c.Swapping, Release: c.Better.Title,
			Better: copyLine(c.Quality, c.Score, c.NewSize), Have: copyLine(c.HadQuality, c.HadScore, c.OldSize),
		}
		if c.Parts > 1 {
			b.Release = plural(c.Parts, "release") + ", the first being " + b.Release
		}
		if c.Stream {
			streams.Copies = append(streams.Copies, b)
			continue
		}
		if c.Guess {
			guess.Copies = append(guess.Copies, b)
			continue
		}
		sure.Copies = append(sure.Copies, b)
		more += c.NewSize - c.OldSize
	}
	if n := len(sure.Copies); n > 0 {
		p.Total = fmt.Sprintf("Swapping all %d downloads would take %s.", n, moreOrLess(more))
		if n == 1 {
			p.Total = "Swapping your download would take " + moreOrLess(more) + "."
		}
	}
	for _, s := range []betterShelf{sure, streams, guess} {
		if len(s.Copies) > 0 {
			p.Shelves = append(p.Shelves, s)
		}
	}
	return p
}

func moreOrLess(n int64) string {
	switch {
	case n >= 1e8:
		return "about " + sizeOf(n) + " more space"
	case n <= -1e8:
		return "about " + sizeOf(-n) + " less space"
	}
	return "about the same space"
}

func copyLine(quality string, score int, size int64) string {
	parts := []string{or(qualityName(quality), "unknown quality"), fmt.Sprintf("score %d", score)}
	if s := sizeOf(size); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}
