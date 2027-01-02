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

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// fixPath is the page that deals with a download.
func fixPath(kind, hash string) string {
	return "/fix/" + url.PathEscape(kind) + "/" + url.PathEscape(hash)
}

// waiting is a download on the page of a title.
type waiting struct {
	supervisor.Waiting
	Of, Text, Tone string // which episodes it's for, and how it's going
	Fix            string // the page that deals with it, or ""
	Copies         string // where other copies to have instead are listed, or ""
	CanCancel      bool
}

func newWaiting(w supervisor.Waiting, notLive bool) waiting {
	out := waiting{Waiting: w, Of: episodesNamed(w.Episodes), Tone: "tone-data", CanCancel: !w.Working && !notLive}
	switch {
	case w.Working:
		out.Text = "Adding the files as you matched them"
	case w.Refused:
		out.Text, out.Tone, out.Fix = needsFixing, "tone-warn", fixPath(w.Kind, w.Hash)
	case w.Known && w.Percent == 100:
		out.Text = "Nearly there"
	case w.Known && w.Queued:
		out.Text, out.Tone = sentence(waitingAt(w.Percent)), "tone-wait"
	case w.Known:
		out.Text = "On its way, " + strconv.Itoa(w.Percent) + "%"
	default:
		out.Text = "On its way"
	}
	out.Known = w.Known && !w.Refused && !w.Working
	return out
}

func episodesNamed(episodes []arr.Episode) string {
	var in []supervisor.Held
	seasons := map[int]bool{}
	for _, e := range episodes {
		in = append(in, supervisor.Held{ID: e.ID, Season: e.Season, Number: e.Number})
		seasons[e.Season] = true
	}
	if len(seasons) > 2 {
		return sentence(several(len(in), "episode"))
	}
	return sentence(placeNames(in, nil))
}

func (h *handler) redactWaiting(w *supervisor.Waiting) {
	w.Name, w.Failed = h.source.Redact(w.Name), h.source.Redact(w.Failed)
	w.Reasons = slices.Clone(w.Reasons)
	for i := range w.Reasons {
		w.Reasons[i] = h.source.Redact(w.Reasons[i])
	}
}

type fixPage struct {
	notices
	waiting
	App, Heading    string
	ID              int
	Title           string
	Back, BackTo    string
	Titles          []supervisor.Page
	Chosen          bool
	CanReplace      bool
	Looking         bool
	Says            string // what the app has against it
	Files           []fixFile
	Problem         string // why the files can't be matched
	Film            bool
	Choices         []pickable
	Matched, Unsure int    // how many files are matched, and aren't
	Replaces        string // the episodes that are there already, and that the matched files take the place of
}

// Loose is the files to look at: those that nothing was suggested for, or all of a film's.
func (p fixPage) Loose() []fileRow {
	return p.rows(func(f fixFile) bool { return p.Film || f.For == "" })
}

// Sure is the rest.
func (p fixPage) Sure() []fileRow {
	return p.rows(func(f fixFile) bool { return !p.Film && f.For != "" })
}

func (p fixPage) rows(in func(fixFile) bool) (out []fileRow) {
	for _, f := range p.Files {
		if in(f) {
			out = append(out, fileRow{f, p.Choices, p.Film})
		}
	}
	return out
}

// fileRow is a file with what it can be.
type fileRow struct {
	fixFile
	Choices []pickable
	Film    bool
}

type fixFile struct {
	Name, Size, Field string
	For               string // the value of the choice that is suggested
	Pair              *other // a choice of several episodes
}

func (h *handler) fix(w http.ResponseWriter, r *http.Request) {
	kind, hash := r.PathValue("kind"), r.PathValue("hash")
	title, err := strconv.Atoi(or(r.URL.Query().Get("title"), "0"))
	if err != nil {
		h.fail(w, http.StatusBadRequest, failure{"Titles", "supervisarr didn't understand that", oldPage, "/titles", "See all titles"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	f, err := h.source.Fix(ctx, kind, hash, title)
	if err != nil {
		h.refuseFix(w, kind, "/titles", "Titles", err)
		return
	}
	h.redactWaiting(&f.Waiting)
	h.render(w, http.StatusOK, "fix", newFixPage(f))
}

func newFixPage(f supervisor.Fix) fixPage {
	p := fixPage{
		notices: notices{DryRun: f.DryRun}, waiting: newWaiting(f.Waiting, false), App: appOf(f.Kind), Heading: "Fix a download", ID: f.ID, Title: f.Title,
		Back: "/titles", BackTo: "Titles", Titles: f.Titles, Chosen: f.Chosen, CanReplace: f.CanReplace, Looking: f.Looking, Film: f.Kind == "movie",
	}
	if f.ID != 0 {
		p.Heading, p.Back, p.BackTo = "Fix "+f.Title, titlePath(f.Kind, f.ID), f.Title
	}
	if f.Refused {
		p.Says = reasons(supervisor.Refused{Reasons: f.Reasons})
	}
	for _, e := range f.Choices {
		name := fmt.Sprintf("S%02d E%02d", e.Season, e.Number)
		if e.Season == 0 {
			name = fmt.Sprintf("Special %d", e.Number)
		}
		if e.Title != "" {
			name += ": " + e.Title
		}
		if e.HasFile {
			name += " (you have it)"
		}
		p.Choices = append(p.Choices, pickable{e.ID, name})
	}
	var had []arr.Episode
	for _, x := range f.Files {
		one := fixFile{Name: x.Name, Size: sizeOf(x.Size), Field: "file-" + x.ID, For: joined(x.For)}
		if len(x.For) > 1 {
			var in []supervisor.Held
			for _, e := range f.Choices {
				if slices.Contains(x.For, e.ID) {
					in = append(in, supervisor.Held{ID: e.ID, Season: e.Season, Number: e.Number})
				}
			}
			one.Pair = &other{ID: one.For, Name: sentence(placeNames(in, nil))}
		}
		for _, e := range f.Choices {
			if e.HasFile && slices.Contains(x.For, e.ID) {
				had = append(had, e)
			}
		}
		if len(x.For) > 0 {
			p.Matched++
		} else {
			p.Unsure++
		}
		p.Files = append(p.Files, one)
	}
	if len(had) > 0 {
		p.Replaces = episodesNamed(had)
	}
	switch {
	case f.FilesErr != nil:
		p.Problem = p.App + " couldn't read the files, so they can't be matched now."
	case len(f.Files) == 0:
		p.Problem = "There is no video in it."
	}
	return p
}

// joined is a choice of episodes as a form has it.
func joined(ids []int) string {
	var out []string
	for _, id := range ids {
		out = append(out, strconv.Itoa(id))
	}
	return strings.Join(out, ",")
}

// offerFix draws the inside of the dialog with other copies.
func (h *handler) offerFix(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	kind, hash := r.PathValue("kind"), r.PathValue("hash")
	o, err := h.source.OfferFix(ctx, kind, hash)
	h.drawOffer(w, kind, hash, o, err)
}

// doFix does what the user decided about a download.
func (h *handler) doFix(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<18) // a pack can have hundreds of files
	what := r.PathValue("do")
	kind, hash := r.PostFormValue("kind"), r.PostFormValue("hash")
	id, err := strconv.Atoi(or(r.PostFormValue("id"), "0"))
	ctx := r.Context()
	path, name := fixPath(kind, hash), "the download"
	if r.PostFormValue("from") == "title" {
		path, name = titlePath(kind, id), "the title"
	}
	odd := func() {
		h.fail(w, http.StatusBadRequest, failure{What: "supervisarr didn't understand that button", Instead: oldPage}.at("Titles", path, name))
	}
	if err != nil {
		odd()
		return
	}
	switch what {
	case "match":
		var picks map[string][]int
		if picks, err = readMatches(r.PostForm); err != nil {
			odd()
			return
		}
		err = h.source.MatchFiles(ctx, kind, hash, id, picks)
	case "copy":
		err = h.source.FixWith(ctx, kind, hash, readPick(r, 0))
	case "looking":
		err = h.source.KeepFixing(ctx, kind, hash, readPick(r, 0))
	case "remove":
		err = h.source.RemoveDownload(ctx, kind, hash, r.PostFormValue("never") != "")
	default:
		odd()
		return
	}
	if err != nil {
		h.refuseFix(w, kind, path, name, err)
		return
	}
	h.wake()
	to := "/titles"
	if id != 0 {
		to = titlePath(kind, id)
	}
	http.Redirect(w, r, to+"?done="+what, http.StatusSeeOther)
}

func readMatches(form url.Values) (map[string][]int, error) {
	picks := map[string][]int{}
	for name, values := range form {
		file, ok := strings.CutPrefix(name, "file-")
		if !ok || values[0] == "" {
			continue
		}
		for id := range strings.SplitSeq(values[0], ",") {
			n, err := strconv.Atoi(id)
			if err != nil {
				return nil, err
			}
			picks[file] = append(picks[file], n)
		}
	}
	return picks, nil
}

var noDownload = failure{What: "This download isn't waiting any more", Instead: "It was added, replaced or removed since you opened the page."}

// refuseFix says why nothing was done about a download.
func (h *handler) refuseFix(w http.ResponseWriter, kind, path, name string, err error) {
	status := http.StatusConflict
	var why failure
	switch {
	case errors.Is(err, supervisor.ErrNoDownload), errors.Is(err, supervisor.ErrUnknownTitle):
		status, why, path, name = http.StatusNotFound, noDownload, "/titles", "Titles"
	case errors.Is(err, supervisor.ErrFixing):
		why = failure{What: "Its files are being added already", Instead: "Give it a few minutes."}
	case errors.Is(err, supervisor.ErrNoFiles):
		why = failure{What: "No file was picked", Instead: "Pick an episode for at least one of them."}
	case errors.Is(err, supervisor.ErrTwice):
		why = failure{What: "Two files were picked for the same episode", Instead: "Nothing was changed. Pick a different episode for one of them."}
	case errors.Is(err, supervisor.ErrNotLive):
		why = notLive
	case errors.Is(err, supervisor.ErrOldChoice), errors.Is(err, supervisor.ErrNotSearched), errors.Is(err, supervisor.ErrNothingToSwap):
		why = failure{What: "That isn't on offer any more", Instead: "Nothing was changed. Go back to see what there is now."}
	case errors.Is(err, supervisor.ErrSwapping):
		why = failure{What: "A swap is on its way already", Instead: "Stop that one first to pick another copy."}
	default:
		h.log.Error("could not deal with a download", "kind", kind, "err", err)
		status, why = http.StatusBadGateway, noAnswer(appOf(kind))
	}
	h.fail(w, status, why.at("Titles", path, cmp.Or(name, "Titles")))
}

// removal is what the dialog that removes a download needs to know.
type removal struct {
	supervisor.Waiting
	Title, From string
	ID, N       int
}

func newRemoval(w waiting, title string, id int, from string, n int) removal {
	return removal{w.Waiting, title, from, id, n}
}

// Down is the download itself, for the template.
func (p fixPage) Down() waiting { return p.waiting }

// RemoveID is the title whose page comes after the download was removed, or 0 when that was only a guess.
func (p fixPage) RemoveID() int {
	if p.Chosen {
		return 0
	}
	return p.ID
}

// ask is what the page asks before a button does something: what it's about to do, and what comes of that.
type ask struct{ Asks, Tells string }

// newAsk is the question for a button about a title.
func newAsk(what, title string, streams bool) ask {
	switch what {
	case "search":
		return ask{"Search for " + title + "?", "Gets a good copy now if there is one."}
	case "missing":
		if streams {
			return ask{"Search for " + title + "?", "Downloads it for good once Radarr finds it."}
		}
		return ask{"Get all of " + title + "?", "Downloads every missing episode, including any you deleted."}
	case "again":
		return ask{"Restore " + title + "?", "Gets back what you deleted."}
	case "keep-on":
		return ask{"Keep " + title + "?", "Your copy stays. Nothing is deleted."}
	case "watched":
		return ask{"Mark " + title + " as watched?", "It won't be fetched again. Nothing is deleted, and Plex is told too."}
	case "watched-kept":
		return ask{"Mark " + title + " as watched?", "Nothing is deleted, and Plex is told too."}
	case "unwatched":
		return ask{"Mark " + title + " as unwatched?", "What you deleted stays deleted, and Plex is told too."}
	case "unfollow":
		what := "new episodes"
		if streams {
			what = "better copies"
		}
		return ask{"Unfollow " + title + "?", "Stops " + what + ". Your copy and watchlist stay."}
	case "stop":
		return ask{"Stop swapping " + title + "?", "Your copy stays. The new one is dropped."}
	case "stop-looking":
		return ask{"Stop looking for " + title + "?", "Your copy stays."}
	case "stop-pick":
		return ask{"Stop getting " + title + "?", "The download is dropped, and the search goes on."}
	case "hide-pick":
		return ask{"Hide this for " + title + "?", "Activity still has it."}
	case "hide":
		return ask{"Hide the swap of " + title + "?", "Activity still has it."}
	case "add":
		if streams {
			return ask{"Stream " + title + "?", "Adds it to your Plex watchlist and gets it ready. Nothing is stored for good."}
		}
		return ask{"Add " + title + "?", "Adds it to your Plex watchlist and downloads it."}
	case "wait":
		return ask{"Add " + title + "?", "Adds it to your Plex watchlist and gets it once it's out."}
	case "seen":
		return ask{"Watched " + title + "?", "Marks it in Plex, and counts towards your suggestions. Nothing is added to your library."}
	case "unseen":
		return ask{"Unwatch " + title + "?", "Takes the mark back in Plex. It can be suggested again."}
	case "unplayed":
		return ask{"Unwatch " + title + "?", "Plex is told too. No files are deleted."}
	case "drop":
		return ask{"Skip " + title + "?", "Stops suggesting it. This can't be undone."}
	case "no":
		return ask{"Skip " + title + "?", "Stops suggesting it, and shows less like it. This can't be undone."}
	}
	return ask{"Go ahead?", ""}
}
