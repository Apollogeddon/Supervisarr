package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// previewPage is about a title that isn't supervisarr's yet. One of Pick and Offer is set.
type previewPage struct {
	notices
	Tab, Name, Initials, Poster string
	Back, BackTo                string
	About                       string // such as "Show from 2024, 3 seasons"
	Reason                      string // why it's suggested
	Info                        info
	Pill                        *pill
	Seasons                     []season
	Key                         []episodeState
	On                          string // where its episodes are asked about
	Missing                     bool   // whether it's a show whose episodes couldn't be read

	Pick    *pick
	Genre   string // of the page that the suggestion was on, as in the address
	Offer   *offer
	Filter  filter
	Add     string
	Streams bool
}

// info is what a title is about.
type info struct {
	Line     string // its genres and rating
	Overview string
}

func newInfo(genres []string, score float64, certification, overview string) info {
	var parts []string
	if len(genres) > 0 {
		var names []string
		for _, g := range genres {
			if g != "Sci-Fi" && g != "TV Movie" {
				g = strings.ToLower(g)
			}
			names = append(names, g)
		}
		parts = append(parts, sentence(and(names)))
	}
	if score > 0 {
		parts = append(parts, fmt.Sprintf("rated %.1f", score))
	}
	if certification != "" {
		parts = append(parts, certification)
	}
	line := strings.Join(parts, ", ")
	if len(genres) == 0 && score > 0 {
		line = sentence(line)
	}
	return info{line, overview}
}

func infoOf(d arr.Details) info {
	p := supervisor.PreviewOf(d)
	return newInfo(p.Genres, p.Score, p.Certification, p.Overview)
}

// take is what the buttons that add a title need. N tells the dialogs on a page apart.
type take struct {
	Offer   offer
	Query   string // of the search that it came from
	Add     string
	Streams bool
	N       int
}

func offered(o offer, query, add string, streams bool, n int) take {
	return take{o, query, add, streams, n}
}

// previewStates are the states that the episodes of a title that isn't there can be in.
var previewStates = []episodeState{{supervisor.Later, "Out"}, {supervisor.Unaired, "Not out yet"}}

func newPreview(p supervisor.Preview, now time.Time) previewPage {
	out := previewPage{On: url.PathEscape(p.On), Info: newInfo(p.Genres, p.Score, p.Certification, p.Overview)}
	seen := map[supervisor.State]bool{}
	for _, s := range p.Seasons {
		one := season{Number: s.Number}
		for _, e := range s.Episodes {
			square := newEpisode(e, previewStates, now)
			square.Open = newOpened(fmt.Sprintf("%d/%d", s.Number, e.Number), s.Number, e, now)
			one.Episodes = append(one.Episodes, square)
			seen[e.State] = true
		}
		out.Seasons = append(out.Seasons, one)
	}
	for _, s := range previewStates {
		if seen[s.State] {
			out.Key = append(out.Key, s)
		}
	}
	return out
}

// aboutTitle says what kind of title it is, how old, and how long.
func aboutTitle(kind string, year, seasons, runtime int) string {
	about := "Film"
	if kind != "movie" {
		about = "Show"
	}
	if year > 0 {
		about += " from " + strconv.Itoa(year)
	}
	length := ""
	if runtime > 0 {
		length = short(time.Duration(runtime) * time.Minute)
	}
	switch {
	case kind == "movie" && length != "":
		about += ", " + length
	case seasons > 0:
		about += ", " + plural(seasons, "season")
		if length != "" {
			about += ", " + length + " an episode"
		}
	}
	return about
}

// suggestion draws the page of a title on For You.
func (h *handler) suggestion(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	kind, id, genre := r.PathValue("kind"), r.PathValue("id"), r.URL.Query().Get("genre")
	back := forYouPath(genre, "")
	d, err := h.source.Suggestion(ctx, kind, id)
	switch {
	case errors.Is(err, supervisor.ErrUnknownTitle):
		h.fail(w, http.StatusNotFound, notSuggested.at("For You", back, "For You"))
		return
	case err != nil:
		h.log.Error("could not read about a suggestion", "err", err)
		h.fail(w, http.StatusBadGateway, noAnswer("Plex").at("For You", back, "For You"))
		return
	}
	p := newPreview(d.Preview, h.now())
	p.Tab, p.Name, p.Initials, p.Genre = "For You", d.Name, initials(d.Name), strings.ToLower(genre)
	p.Back, p.BackTo = back, "For You"
	p.Poster = "/for-you/poster/" + url.PathEscape(kind) + "/" + url.PathEscape(id)
	p.Reason, p.DryRun, p.Trial = d.Reason, d.DryRun, trial(d.Limits)
	p.About = aboutTitle(kind, d.Year, len(d.Seasons), d.Runtime)
	p.Missing = kind != "movie" && len(p.Seasons) == 0
	one := pick{Pick: d.Pick, NotLive: d.NotLive, Ready: d.Ready, ToCome: d.Released.After(h.now()), Add: addWord(d.Streams)}
	if one.ToCome {
		p.About, one.Add = p.About+". "+outOn(d.Released), addWord(false)
	}
	switch {
	case d.Mark == store.Added:
		p.Pill = &pill{"Added", "tone-wait"}
	case d.Mark == "" || d.Ready:
		p.Pick = &one
	}
	h.render(w, http.StatusOK, "preview", p)
}

// result draws the page of a title that a search turned up.
func (h *handler) result(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	kind, f := r.PathValue("kind"), readFilter(r.URL.RawQuery)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		h.fail(w, http.StatusNotFound, oldSearch.at("Titles", f.Path(), "your search"))
		return
	}
	d, err := h.source.Result(ctx, kind, id)
	switch {
	case errors.Is(err, supervisor.ErrUnknownTitle):
		h.fail(w, http.StatusNotFound, oldSearch.at("Titles", f.Path(), "your search"))
		return
	case err != nil:
		h.log.Error("could not read about a title that was found", "err", err)
		h.fail(w, http.StatusBadGateway, noAnswer(appOf(kind)).at("Titles", f.Path(), "your search"))
		return
	case d.Ours || d.There:
		http.Redirect(w, r, titlePath(kind, d.ID), http.StatusSeeOther)
		return
	}
	one := newOffer(d.Offer)
	p := newPreview(d.Preview, h.now())
	p.Tab, p.Name, p.Initials, p.Filter = "Titles", d.Title, one.Initials, f
	p.Back, p.BackTo = f.Path(), "Your search"
	p.Poster = "/new/poster/" + url.PathEscape(kind) + "/" + strconv.Itoa(id)
	p.DryRun, p.Trial = d.DryRun, trial(d.Limits)
	p.About, p.Pill = aboutTitle(kind, d.Year, max(one.Seasons, len(p.Seasons)), d.Offer.Runtime), one.Pill
	p.Missing = kind != "movie" && len(p.Seasons) == 0
	p.Offer, p.Add, p.Streams = &one, addWord(d.Streams), d.Streams
	h.render(w, http.StatusOK, "preview", p)
}
