package web

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// betterPage lists what there is a better copy of. Swapping one is up to the user.
type betterPage struct {
	Looked, Of int
	Left       string   // how long the rest takes, or ""
	Notes      []string // for who wants to know more
	Shelves    []betterShelf
	None       string // what an empty list says
}

type betterShelf struct {
	Name, About string
	Note        string // for who wants to know more
	Copies      []betterCopy
}

type betterCopy struct {
	Kind, Title, Initials string
	Part, Scope           string // the season or seasons, or "" for a film
	ID                    int
	versus
	Marks    []mark // of the languages
	Gain     string // how many more points it has, or fewer; "" for as many
	Fewer    bool
	Release  string
	Swapping bool
}

// partOf names what a copy is for, and returns that as the scope of a swap.
func partOf(c supervisor.BetterCopy) (name string, scope supervisor.Scope) {
	switch {
	case c.Whole:
		return "Whole show, " + numbered("season", c.Seasons), supervisor.ScopeSeasons(c.Seasons)
	case len(c.Seasons) > 0:
		return sentence(numbered("season", c.Seasons)), supervisor.ScopeSeasons(c.Seasons)
	case c.Season > 0:
		return fmt.Sprintf("Season %02d", c.Season), supervisor.ScopeSeason(c.Season)
	}
	return "", ""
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
	p := betterPage{Looked: found.Looked, Of: found.Of}
	switch {
	case found.Of == 0:
		p.None = "There is nothing to compare yet."
	case found.Looked < found.Of:
		p.Left = "about " + span(found.Left) + " left"
		p.None = "Nothing better so far."
	default:
		p.None = "Nothing better was found."
	}
	p.Notes = []string{
		"A Blu-ray is usually the best source, then a web copy from a streaming service, then a TV recording. A better version is one that your rules give more points.",
		"Each season and film is compared again after a month, or when its files change.",
	}
	if n := found.Failed; n > 0 {
		p.Notes = append(p.Notes, fmt.Sprintf("Searches that didn't work: %d. They are tried again.", n))
	}
	if n := found.Partly; n > 0 {
		p.Notes = append(p.Notes, fmt.Sprintf("Compared while an indexer was down: %d. They are compared again once it's back.", n))
	}
	sure := betterShelf{Name: "Downloads"}
	streams := betterShelf{Name: "Streaming", About: "Swapping takes almost no space"}
	speaks := betterShelf{Name: "Adds a language", About: "Not always a better copy otherwise"}
	guess := betterShelf{Name: "Can't be sure", About: "Your copy may be just as good"}
	var more int64
	for _, c := range found.Copies {
		b := betterCopy{
			Kind: c.Kind, ID: c.ID, Title: c.Title, Initials: initials(c.Title), Swapping: c.Swapping, Release: c.Better.Title,
			versus: compare(arr.Called(c.Quality, c.Better.Title), c.HadQuality, c.NewSize, c.OldSize),
			Marks:  languageMarks(c.Languages),
		}
		part, scope := partOf(c)
		b.Part, b.Scope = part, string(scope)
		if c.Gain != 0 {
			b.Gain, b.Fewer = points(c.Gain)+" points", c.Gain < 0
		}
		if c.Parts > 1 {
			b.Release = plural(c.Parts, "release") + ", the first being " + b.Release
		}
		if c.Stream {
			b.More = "" // as only what is played is stored
		}
		switch {
		case c.Speaks:
			speaks.Copies = append(speaks.Copies, b)
		case c.Stream:
			streams.Copies = append(streams.Copies, b)
		case c.Guess:
			guess.Note = "supervisarr can't tell which copies these are, so it may rate yours too low."
			guess.Copies = append(guess.Copies, b)
		default:
			sure.Copies = append(sure.Copies, b)
			more += c.NewSize - c.OldSize
		}
	}
	if d := difference(more); d != "" && len(sure.Copies) > 1 {
		sure.About = "All of them: " + d
	}
	for _, s := range []betterShelf{sure, streams, speaks, guess} {
		if len(s.Copies) > 0 {
			p.Shelves = append(p.Shelves, s)
		}
	}
	return p
}
