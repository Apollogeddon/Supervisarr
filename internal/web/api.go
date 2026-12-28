package web

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// answersFor is how long an answer from the apps is reused, as dashboards ask every few seconds and an answer takes
// several calls to Radarr and Sonarr.
const answersFor = time.Minute

// requestCount answers as Seerr does. A title on the watchlist is a request that is approved already.
type requestCount struct {
	Total      int `json:"total"`
	Movie      int `json:"movie"`
	TV         int `json:"tv"`
	Pending    int `json:"pending"`  // still looking
	Approved   int `json:"approved"` // on its way, or not out yet
	Declined   int `json:"declined"`
	Processing int `json:"processing"` // on its way
	Available  int `json:"available"`
	Completed  int `json:"completed"` // the same, as Seerr's versions differ
}

// issueCount answers as Seerr does. An issue is a title that needs the user.
type issueCount struct {
	Total     int `json:"total"`
	Video     int `json:"video"`
	Audio     int `json:"audio"`
	Subtitles int `json:"subtitles"`
	Others    int `json:"others"`
	Open      int `json:"open"`
	Closed    int `json:"closed"`
}

// APISource is where the API's answers come from.
type APISource interface {
	Status(ctx context.Context) (supervisor.Status, error)
	Webhook(ctx context.Context) (store.Webhook, error)
	SetWebhook(ctx context.Context, w store.Webhook) error
	TestWebhook(ctx context.Context, address string) error
	Find(ctx context.Context, term string) ([]supervisor.Found, error)
	LookUp(ctx context.Context, kind string, tmdb int) (supervisor.Found, error)
	Request(ctx context.Context, kind string, tmdb int) (supervisor.Found, error)
	SearchNow(ctx context.Context, kind string, id int) error
	Unrequest(ctx context.Context, kind string, known int) error
}

// maxBody is ample for the settings of a webhook, the largest thing that is sent.
const maxBody = 64 << 10

type api struct {
	source  APISource
	version string
	log     *slog.Logger
	wake    func()
	now     func() time.Time

	mu     sync.Mutex
	at     time.Time
	status supervisor.Status
}

// NewAPI returns the parts of Seerr's API that make sense for one watchlist: what is on it and where
// that is up to, searching for more and asking for it, and the webhook that hears of events. wake is
// called when a pass should run at once.
func NewAPI(source APISource, key, version string, log *slog.Logger, wake func()) http.Handler {
	return newAPI(&api{source: source, version: version, log: log, wake: wake, now: time.Now}, key)
}

func newAPI(a *api, key string) http.Handler {
	mux := http.NewServeMux()
	for pattern, answer := range map[string]http.HandlerFunc{
		"GET /status":                   a.health,
		"GET /auth/me":                  a.me,
		"GET /user":                     a.users,
		"GET /user/{id}":                a.user,
		"GET /request":                  a.listRequests,
		"POST /request":                 a.request,
		"GET /request/count":            a.counts(func(r requestCount, _ issueCount) any { return r }),
		"GET /request/{id}":             a.oneRequest,
		"POST /request/{id}/retry":      a.retry,
		"DELETE /request/{id}":          a.unrequest("Request not found."),
		"DELETE /media/{id}":            a.unrequest("Media not found."),
		"GET /issue":                    a.listIssues,
		"GET /issue/count":              a.counts(func(_ requestCount, i issueCount) any { return i }),
		"GET /issue/{id}":               a.oneIssue,
		"GET /movie/{id}":               a.movie,
		"GET /tv/{id}":                  a.tv,
		"GET /search":                   a.search,
		"GET /discover/watchlist":       a.watchlist,
		"GET " + webhookPath:            a.webhook,
		"POST " + webhookPath:           a.setWebhook,
		"POST " + webhookPath + "/test": a.testWebhook,
	} {
		method, path, _ := strings.Cut(pattern, " ")
		mux.HandleFunc(method+" /api/v1"+path, answer)
	}
	want := sha256.Sum256([]byte(key))
	return secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := sha256.Sum256([]byte(r.Header.Get("X-Api-Key")))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			// Seerr's status, which clients take to mean a wrong key.
			refuse(w, http.StatusForbidden, "The API key is missing or wrong.")
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

// read returns where every title is up to, which can be a minute old. An answer without one of the
// apps isn't kept.
func (a *api) read(ctx context.Context) (supervisor.Status, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.now().Sub(a.at) < answersFor {
		return a.status, nil
	}
	// Whoever asked may hang up, but the next one to ask needs the answer too.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
	defer cancel()
	st, err := a.source.Status(ctx)
	if err == nil && len(st.Problems) == 0 {
		a.status, a.at = st, a.now()
	}
	return st, err
}

// titles is read for an answer that needs every title, as without one of the apps it would look like
// titles had gone. It has answered already when it returns false.
func (a *api) titles(w http.ResponseWriter, r *http.Request) ([]supervisor.TitleStatus, bool) {
	st, err := a.read(r.Context())
	if err == nil && len(st.Problems) > 0 {
		err = st.Problems[0]
	}
	if err != nil {
		a.failed(w, "read the titles", err)
		return nil, false
	}
	return st.Titles, true
}

// changed has the next answer read again, and a pass run.
func (a *api) changed() {
	a.mu.Lock()
	a.at = time.Time{}
	a.mu.Unlock()
	a.wake()
}

func (a *api) failed(w http.ResponseWriter, what string, err error) {
	a.log.Error("could not "+what+" for the API", "err", err)
	refuse(w, http.StatusBadGateway, "Plex, Radarr, Sonarr or the database didn't answer. The log has the details.")
}

func (a *api) counts(pick func(requestCount, issueCount) any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if titles, ok := a.titles(w, r); ok {
			writeJSON(w, http.StatusOK, pick(countTitles(titles, a.now())))
		}
	}
}

const webhookPath = "/settings/notifications/webhook"

// webhookSettings is a webhook as Seerr describes it.
type webhookSettings struct {
	Enabled bool `json:"enabled"`
	Types   int  `json:"types"`
	Options struct {
		URL     string `json:"webhookUrl"`
		Payload string `json:"jsonPayload"`
	} `json:"options"`
}

func (a *api) webhook(w http.ResponseWriter, r *http.Request) {
	hook, err := a.source.Webhook(r.Context())
	if err != nil {
		a.hookFailed(w, err)
		return
	}
	out := webhookSettings{Enabled: hook.URL != "", Types: hook.Types}
	out.Options.URL, out.Options.Payload = hook.URL, hook.Payload
	writeJSON(w, http.StatusOK, out)
}

func (a *api) setWebhook(w http.ResponseWriter, r *http.Request) {
	in, ok := readWebhook(w, r)
	if !ok {
		return
	}
	err := a.source.SetWebhook(r.Context(), store.Webhook{URL: in.Options.URL, Types: in.Types, Payload: in.Options.Payload})
	if err != nil {
		a.hookFailed(w, err)
		return
	}
	a.log.Info("Home Assistant will hear of events")
	writeJSON(w, http.StatusOK, in)
}

func (a *api) testWebhook(w http.ResponseWriter, r *http.Request) {
	in, ok := readWebhook(w, r)
	if !ok {
		return
	}
	if err := a.source.TestWebhook(r.Context(), in.Options.URL); err != nil {
		a.hookFailed(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func readWebhook(w http.ResponseWriter, r *http.Request) (webhookSettings, bool) {
	var in webhookSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&in); err != nil {
		refuse(w, http.StatusBadRequest, "The webhook's settings couldn't be read.")
		return in, false
	}
	return in, true
}

func (a *api) hookFailed(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, supervisor.ErrNoEvents):
		refuse(w, http.StatusNotFound, "Events are off: "+err.Error()+".")
	case errors.Is(err, supervisor.ErrNotAWebhook):
		refuse(w, http.StatusBadRequest, "That is "+err.Error()+".")
	default:
		a.log.Error("could not set up events for Home Assistant", "err", err)
		refuse(w, http.StatusBadGateway, "That didn't work. The log has the details.")
	}
}

func countTitles(titles []supervisor.TitleStatus, now time.Time) (requestCount, issueCount) {
	var r requestCount
	var i issueCount
	for _, t := range titles {
		r.Total++
		if t.Kind == "movie" {
			r.Movie++
		} else {
			r.TV++
		}
		switch t.State {
		case supervisor.Looking:
			r.Pending++
		case supervisor.Coming:
			r.Approved++
			r.Processing++
		case supervisor.Unaired:
			r.Approved++
		case supervisor.Ready:
			r.Available++
			r.Completed++
		}
		if t.Stuck(now) {
			i.Total++
			i.Others++
			i.Open++
		}
	}
	return r, i
}

// refuse answers with an error, as Seerr words one.
func refuse(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"status": status, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
