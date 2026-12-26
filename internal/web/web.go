// Package web serves the page that shows where each title is up to.
package web

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const (
	loadTimeout = 45 * time.Second
	// shownDecisions is how many decisions Activity lists.
	shownDecisions = 200
)

//go:embed pages.html
var pagesHTML string

//go:embed assets
var assets embed.FS

var pages = template.Must(template.New("pages").Funcs(template.FuncMap{"icon": icon, "forYou": func() bool { return false }}).Parse(pagesHTML))

func icon(name string) template.HTML {
	return template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" ` + //nolint:gosec // only fixed names from the pages
		`stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">` + iconPaths[name] + `</svg>`)
}

// Source is what the page shows and acts on.
type Source interface {
	Status(ctx context.Context) (supervisor.Status, error)
	Decisions(ctx context.Context, limit int) ([]store.Decision, error)
	SearchNow(ctx context.Context, kind string, id int) error
	Swap(ctx context.Context, kind string, id, episode int) error
	Keep(ctx context.Context, kind string, id int) error
	StartFrom(ctx context.Context, kind string, id, episode int) error
	GetAgain(ctx context.Context, kind string, id int) error
	Poster(ctx context.Context, kind string, id int) ([]byte, error)
	Details(ctx context.Context, kind string, id int) (supervisor.Details, error)
	Offer(ctx context.Context, term string) (supervisor.Offers, error)
	Stream(ctx context.Context, kind string, tmdb int) error
	Undo(ctx context.Context, kind string, tmdb int) error
	KeepNew(ctx context.Context, kind string, tmdb int) error
	FoundPoster(ctx context.Context, kind string, tmdb int) ([]byte, error)
	ForYouOn() bool
	ForYou(ctx context.Context) (supervisor.ForYou, error)
	AddSuggested(ctx context.Context, kind, id string) error
	Dismiss(ctx context.Context, kind, id string, why store.Mark) error
	SuggestedPoster(ctx context.Context, kind, id string) ([]byte, error)
}

type handler struct {
	source Source
	log    *slog.Logger
	wake   func()
	now    func() time.Time
	guard  *guard
	pages  *template.Template
}

// New returns the pages' handler, which asks for password. wake is called when a pass should run at
// once.
func New(source Source, password string, log *slog.Logger, wake func()) http.Handler {
	h := &handler{source: source, log: log, wake: wake, now: time.Now, guard: newGuard(password)}
	h.pages = template.Must(pages.Clone()).Funcs(template.FuncMap{"forYou": source.ForYouOn})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.guard.protect(h.overview))
	mux.HandleFunc("GET /titles", h.guard.protect(h.titles))
	mux.HandleFunc("GET /new", h.guard.protect(h.offers))
	mux.HandleFunc("GET /new/poster/{kind}/{id}", h.guard.protect(h.foundPoster))
	mux.HandleFunc("POST /new", h.guard.protect(h.pickOffer))
	mux.HandleFunc("GET /title/{kind}/{id}", h.guard.protect(h.title))
	mux.HandleFunc("GET /poster/{kind}/{id}", h.guard.protect(h.poster))
	mux.HandleFunc("GET /activity", h.guard.protect(h.activity))
	mux.HandleFunc("POST /search", h.guard.protect(h.act(whole(source.SearchNow), "search")))
	mux.HandleFunc("POST /again", h.guard.protect(h.act(whole(source.GetAgain), "again")))
	mux.HandleFunc("POST /swap", h.guard.protect(h.act(source.Swap, "swap")))
	mux.HandleFunc("POST /keep", h.guard.protect(h.act(whole(source.Keep), "keep")))
	mux.HandleFunc("POST /start", h.guard.protect(h.act(source.StartFrom, "start")))
	if source.ForYouOn() {
		mux.HandleFunc("GET /for-you", h.guard.protect(h.forYou))
		mux.HandleFunc("GET /for-you/poster/{kind}/{id}", h.guard.protect(h.suggestedPoster))
		mux.HandleFunc("POST /for-you", h.guard.protect(h.answer))
	}
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, _ *http.Request) { h.render(w, http.StatusOK, "login", "") })
	mux.HandleFunc("POST /login", h.login)
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		h.guard.logout(r)
		setCookie(w, r, "")
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
	mux.Handle("GET /assets/", http.FileServerFS(assets))
	// Browsers send the cookie along with some requests that other sites make.
	return secure(http.NewCrossOriginProtection().Handler(mux))
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; font-src 'self'; img-src 'self'; manifest-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			h.Set("Cache-Control", "max-age=3600")
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	session, problem, status := h.guard.login(r.PostFormValue("password"))
	if problem != "" {
		h.render(w, status, "login", problem)
		return
	}
	setCookie(w, r, session)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *handler) render(w http.ResponseWriter, status int, name string, data any) {
	var b bytes.Buffer
	if err := h.pages.ExecuteTemplate(&b, name, data); err != nil {
		h.log.Error("could not draw a page", "page", name, "err", err)
		http.Error(w, "supervisarr couldn't draw this page. The log has the details.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = b.WriteTo(w)
}

// action does something to a title, or to one episode of it when episode isn't 0.
type action func(ctx context.Context, kind string, id, episode int) error

// whole is an action that is only for a whole title.
func whole(do func(context.Context, string, int) error) action {
	return func(ctx context.Context, kind string, id, _ int) error { return do(ctx, kind, id) }
}

func (h *handler) act(do action, name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
		id, err := strconv.Atoi(r.PostFormValue("id"))
		if err != nil {
			http.Error(w, "That title has no valid ID. Go back and reload the page.", http.StatusBadRequest)
			return
		}
		episode, err := strconv.Atoi(cmp.Or(r.PostFormValue("episode"), "0"))
		if err != nil {
			http.Error(w, "That episode has no valid ID. Go back and reload the page.", http.StatusBadRequest)
			return
		}
		err = do(r.Context(), r.PostFormValue("kind"), id, episode)
		switch {
		case errors.Is(err, supervisor.ErrUnknownTitle):
			http.Error(w, "That title is no longer here. Go back and reload the page.", http.StatusNotFound)
			return
		case errors.Is(err, supervisor.ErrNothingToSwap):
			http.Error(w, "There is no file or download to swap any more. Go back and reload the page.", http.StatusConflict)
			return
		case errors.Is(err, supervisor.ErrNowhereToKeep):
			http.Error(w, "There is no permanent library to keep it in. Add one to libraries.permanent in the settings.", http.StatusConflict)
			return
		case err != nil:
			h.log.Error("could not do what the page asked", "action", name, "err", err)
			http.Error(w, "Radarr or Sonarr didn't answer. Go back and try again; the log has the details.", http.StatusBadGateway)
			return
		}
		h.wake()
		page, query := "/", url.Values{}
		switch r.PostFormValue("from") {
		case "titles":
			page, query = "/titles", readFilter(r.PostFormValue("filter")).query()
		case "title":
			page = titlePath(r.PostFormValue("kind"), id)
		}
		query.Set("done", name)
		http.Redirect(w, r, page+"?"+query.Encode(), http.StatusSeeOther)
	}
}

type row struct {
	supervisor.TitleStatus
	Summary    string
	Pill, Tone string
	Detail     string
	Again      string // the label of the button that gets deleted files again
}

type event struct {
	What, Why, When string
}

// notices is what the top of a page says about supervisarr itself.
type notices struct {
	Notice   string
	Undo     *undo // takes back what Notice says was done
	DryRun   bool
	Warnings []string
	Checked  string
}

// withStatus draws a page from where every title is up to.
func (h *handler) withStatus(w http.ResponseWriter, r *http.Request, page string, view func(supervisor.Status, notices) any) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	st, err := h.source.Status(ctx)
	if err != nil {
		h.unreadable(w, err)
		return
	}
	h.render(w, http.StatusOK, page, view(st, newNotices(st, r.URL.Query().Get("done"), h.now())))
}

func (h *handler) activity(w http.ResponseWriter, r *http.Request) {
	decisions, err := h.source.Decisions(r.Context(), shownDecisions)
	if err != nil {
		h.unreadable(w, err)
		return
	}
	var events []event
	for _, d := range decisions {
		events = append(events, newEvent(d, h.now()))
	}
	h.render(w, http.StatusOK, "activity", events)
}

func (h *handler) unreadable(w http.ResponseWriter, err error) {
	h.log.Error("could not load a page", "err", err)
	http.Error(w, "supervisarr couldn't read its database. The log has the details.", http.StatusInternalServerError)
}

func newNotices(st supervisor.Status, done string, now time.Time) notices {
	v := notices{DryRun: st.DryRun, Checked: "The first check of your watchlist is still running.", Notice: doneNotice(done)}
	if !st.Last.At.IsZero() {
		v.Checked = "Watchlist checked " + ago(now.Sub(st.Last.At)) + "."
		if st.Last.Err != nil {
			v.Checked = ""
			v.Warnings = append(v.Warnings, "The last check, "+ago(now.Sub(st.Last.At))+", didn't finish: "+st.Last.Err.Error())
		}
	}
	if st.Last.Full {
		v.Warnings = append(v.Warnings, "Downloads are on hold, as there is too little free space. Delete something you've finished with.")
	}
	for _, p := range st.Problems {
		v.Warnings = append(v.Warnings, "Some titles are missing from this page: "+p.Error())
	}
	return v
}

// doneNotice says what the button that was just pressed does.
func doneNotice(done string) string {
	switch done {
	case "search":
		return "Searching now. This page changes once something is found, which can take a few minutes."
	case "swap":
		return "Swapping it. This page changes once another release is found, which can take a few minutes."
	case "start":
		return "Starting from there. Episodes are looked for in the next check, which can take a few minutes."
	case "keep":
		return "Keeping it. It moves in the next check, and then downloads for good."
	case "again":
		return "Getting it again. This page changes once something is found, which can take a few minutes."
	}
	return ""
}

// episodesAre comes before how many episodes are in each state.
const episodesAre = "Episodes: "

func newRow(t supervisor.TitleStatus, now time.Time) row {
	r := row{TitleStatus: t}
	var parts []string
	for _, c := range []struct {
		state supervisor.State
		words string
	}{
		{supervisor.Ready, "ready"},
		{supervisor.Coming, "on the way"},
		{supervisor.Looking, "to find"},
		{supervisor.Later, "for later"},
		{supervisor.Deleted, "deleted"},
		{supervisor.Past, "before where you are"},
	} {
		if n := t.Count(c.state); n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, c.words))
		}
	}
	if len(parts) > 0 {
		// So that a line can end with a dot, but not start with one.
		r.Summary = episodesAre + strings.Join(parts, "\u00a0· ")
	}
	if t.CanGetAgain() {
		r.Again = "Get again"
		if len(t.Seasons) > 0 {
			r.Again = "Get deleted episodes again"
		}
	}
	if t.CanSearch() {
		r.Pill, r.Tone, r.Detail = "Next in line", "tone-wait", "It's searched for in the next check."
		if wait := t.Next.Sub(now); wait > 0 {
			r.Pill, r.Detail = "Waiting", "Searches again in "+span(wait)+"."
		}
		if t.Reason != "" {
			r.Pill, r.Tone = "Nothing found", "tone-warn"
			r.Detail = lastSearch(t) + " " + r.Detail
		}
	}
	return r
}

// lastSearch says why the last search for a title came to nothing.
func lastSearch(t supervisor.TitleStatus) string {
	s := "Last search: " + t.Reason + "."
	if t.TurnedDown != "" {
		s += " Most common problem: " + strings.TrimSuffix(t.TurnedDown, ".") + "."
	}
	return s
}

// newEvent puts a decision in the user's words.
func newEvent(d store.Decision, now time.Time) event {
	verbs := map[string][2]string{
		"add movie":           {"Added", "Would add"},
		"add show":            {"Added", "Would add"},
		"undo":                {"Took off your watchlist:", "Would take off your watchlist:"},
		"request":             {"Put on your watchlist:", "Would put on your watchlist:"},
		"remove movie":        {"Removed", "Would remove"},
		"remove show":         {"Removed", "Would remove"},
		"grab":                {"Fetched", "Would fetch"},
		"wait":                {"Found nothing for", "Found nothing for"},
		"import":              {"Got from a pack you have:", "Would get from a pack you have:"},
		"download":            {"Getting from a pack you have:", "Would get from a pack you have:"},
		"choose":              {"Chose episodes of", "Would choose episodes of"},
		"give up on":          {"Gave up on a collection for", "Would give up on a collection for"},
		"clear":               {"Tidied up after", "Would tidy up after"},
		"keep":                {"Kept for good:", "Would keep for good:"},
		"swap":                {"Swapped", "Would swap"},
		"stop fetching":       {"Stopped fetching", "Would stop fetching"},
		"use hard links":      {"Turned on hard links in", "Would turn on hard links in"},
		"keep offline titles": {"Stopped Plex emptying the trash on", "Would stop Plex emptying the trash on"},
		"stop scans":          {"Stopped Plex reading whole files for", "Would stop Plex reading whole files for"},
		"use ratings":         {"Changed whose ratings Plex uses in", "Would change whose ratings Plex uses in"},
		"create library":      {"Created the library", "Would create the library"},
	}
	verb, ok := verbs[d.Action]
	if !ok {
		verb = [2]string{d.Action + ":", "Would " + d.Action + ":"}
	}
	i := 0
	if d.DryRun {
		i = 1
	}
	return event{What: verb[i] + " " + d.Title, Why: d.Reason, When: ago(now.Sub(d.At))}
}

func ago(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	return span(d) + " ago"
}

// span is a length of time in its largest unit.
func span(d time.Duration) string {
	n, unit := int(d.Round(time.Minute)/time.Minute), "minute"
	switch {
	case d >= 48*time.Hour:
		n, unit = int(d/(24*time.Hour)), "day"
	case d >= 90*time.Minute:
		n, unit = int(d.Round(time.Hour)/time.Hour), "hour"
	}
	return plural(max(n, 1), unit)
}

func plural(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
