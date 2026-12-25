// Package web serves the page that shows where each title is up to.
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed" // the page and its style
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const (
	loadTimeout = 45 * time.Second
	// shownDecisions is how many decisions the page lists.
	shownDecisions = 30
)

//go:embed page.html
var pageHTML string

//go:embed style.css
var styleCSS []byte

var page = template.Must(template.New("page").Parse(pageHTML))

// Source is what the page shows and acts on.
type Source interface {
	Status(ctx context.Context) (supervisor.Status, error)
	SearchNow(ctx context.Context, kind string, id int) error
	GetAgain(ctx context.Context, kind string, id int) error
}

type handler struct {
	source Source
	log    *slog.Logger
	wake   func()
	now    func() time.Time
}

// New returns the page's handler, which asks for password. wake is called when a pass should run
// at once.
func New(source Source, password string, log *slog.Logger, wake func()) http.Handler {
	h := &handler{source: source, log: log, wake: wake, now: time.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.show)
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(styleCSS)
	})
	mux.HandleFunc("POST /search", h.act(source.SearchNow, "search"))
	mux.HandleFunc("POST /again", h.act(source.GetAgain, "again"))
	// Browsers send the password along with requests that other sites make.
	return secure(signIn(password, http.NewCrossOriginProtection().Handler(mux)))
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func signIn(password string, next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(password))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, given, _ := r.BasicAuth()
		got := sha256.Sum256([]byte(given))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="supervisarr", charset="UTF-8"`)
			http.Error(w, "Sign in with any user name and the password from SUPERVISARR_PASSWORD.", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handler) act(do func(context.Context, string, int) error, name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
		id, err := strconv.Atoi(r.PostFormValue("id"))
		if err != nil {
			http.Error(w, "That title has no valid ID. Go back and reload the page.", http.StatusBadRequest)
			return
		}
		err = do(r.Context(), r.PostFormValue("kind"), id)
		switch {
		case errors.Is(err, supervisor.ErrUnknownTitle):
			http.Error(w, "That title is no longer here. Go back and reload the page.", http.StatusNotFound)
			return
		case err != nil:
			h.log.Error("could not do what the page asked", "action", name, "err", err)
			http.Error(w, "Radarr or Sonarr didn't answer. Go back and try again; the log has the details.", http.StatusBadGateway)
			return
		}
		h.wake()
		http.Redirect(w, r, "/?done="+name, http.StatusSeeOther)
	}
}

// group is a heading and the titles under it.
type group struct {
	Name   string
	Titles []row
}

type row struct {
	supervisor.TitleStatus
	Summary string
	Detail  string
	Again   string // the label of the button that gets deleted files again
}

type event struct {
	What, Why, When string
}

type view struct {
	Notice   string
	DryRun   bool
	Warnings []string
	Checked  string
	Groups   []group
	Events   []event
}

func (h *handler) show(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	st, err := h.source.Status(ctx)
	if err != nil {
		h.log.Error("could not load the page", "err", err)
		http.Error(w, "supervisarr couldn't read its database. The log has the details.", http.StatusInternalServerError)
		return
	}
	var b bytes.Buffer
	if err := page.Execute(&b, h.view(st, r.URL.Query().Get("done"))); err != nil {
		h.log.Error("could not draw the page", "err", err)
		http.Error(w, "supervisarr couldn't draw this page. The log has the details.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = b.WriteTo(w)
}

func (h *handler) view(st supervisor.Status, done string) view {
	now := h.now()
	v := view{DryRun: st.DryRun, Checked: "The first check of your watchlist is still running."}
	switch done {
	case "search":
		v.Notice = "Searching now. Reload in a few minutes to see what it found."
	case "again":
		v.Notice = "Getting it again. Reload in a few minutes to see what it found."
	}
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
	for _, g := range []struct {
		state supervisor.State
		name  string
	}{
		{supervisor.Looking, "Still looking"},
		{supervisor.Coming, "On its way"},
		{supervisor.Ready, "Ready to watch"},
		{supervisor.Unaired, "Not out yet"},
		{supervisor.Deleted, "Deleted"},
	} {
		out := group{Name: g.name}
		for _, t := range st.Titles {
			if t.State == g.state {
				out.Titles = append(out.Titles, newRow(t, now))
			}
		}
		if len(out.Titles) > 0 {
			v.Groups = append(v.Groups, out)
		}
	}
	for _, d := range st.Decisions[:min(len(st.Decisions), shownDecisions)] {
		v.Events = append(v.Events, newEvent(d, now))
	}
	return v
}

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
	} {
		if n := t.Count(c.state); n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, c.words))
		}
	}
	if len(parts) > 0 {
		r.Summary = "Episodes: " + strings.Join(parts, ", ")
	}
	if t.CanGetAgain() {
		r.Again = "Get again"
		if len(t.Seasons) > 0 {
			r.Again = "Get deleted episodes again"
		}
	}
	if t.CanSearch() {
		if t.Reason != "" {
			r.Detail = "Last search: " + t.Reason + ". "
		}
		if wait := t.Next.Sub(now); wait > 0 {
			r.Detail += "Searches again in " + span(wait) + "."
		} else {
			r.Detail += "Next in line for a search."
		}
	}
	return r
}

// newEvent puts a decision in the user's words.
func newEvent(d store.Decision, now time.Time) event {
	verbs := map[string][2]string{
		"add movie":      {"Added", "Would add"},
		"add show":       {"Added", "Would add"},
		"remove movie":   {"Removed", "Would remove"},
		"remove show":    {"Removed", "Would remove"},
		"grab":           {"Fetched", "Would fetch"},
		"wait":           {"Found nothing for", "Found nothing for"},
		"stop fetching":  {"Stopped fetching", "Would stop fetching"},
		"create library": {"Created the library", "Would create the library"},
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
	n = max(n, 1)
	if n > 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}
