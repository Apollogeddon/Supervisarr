package web

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// countsFor is how long counts are reused, as dashboards ask every few seconds and an answer takes
// several calls to Radarr and Sonarr.
const countsFor = time.Minute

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
}

// maxWebhook is ample for the settings of a webhook.
const maxWebhook = 64 << 10

type api struct {
	source APISource
	log    *slog.Logger
	now    func() time.Time

	mu       sync.Mutex
	at       time.Time
	requests requestCount
	issues   issueCount
}

// NewAPI returns the part of Seerr's API that dashboards use: counts to read, and for Home
// Assistant, the webhook that hears of events.
func NewAPI(source APISource, key string, log *slog.Logger) http.Handler {
	return newAPI(source, key, log, time.Now)
}

func newAPI(source APISource, key string, log *slog.Logger, now func() time.Time) http.Handler {
	a := &api{source: source, log: log, now: now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/request/count", a.reply(func() any { return a.requests }))
	mux.HandleFunc("GET /api/v1/issue/count", a.reply(func() any { return a.issues }))
	mux.HandleFunc("GET "+webhookPath, a.webhook)
	mux.HandleFunc("POST "+webhookPath, a.setWebhook)
	mux.HandleFunc("POST "+webhookPath+"/test", a.testWebhook)
	want := sha256.Sum256([]byte(key))
	return secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := sha256.Sum256([]byte(r.Header.Get("X-Api-Key")))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			// Seerr's status, which clients take to mean a wrong key.
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "The API key is missing or wrong."})
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

// reply answers with what counts returns, which is called with the counts up to date and locked.
func (a *api) reply(counts func() any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.now().Sub(a.at) >= countsFor {
			if err := a.count(r.Context()); err != nil {
				a.log.Error("could not count the titles", "err", err)
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Radarr, Sonarr or the database couldn't be read. The log has the details."})
				return
			}
		}
		writeJSON(w, http.StatusOK, counts())
	}
}

const webhookPath = "/api/v1/settings/notifications/webhook"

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
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxWebhook)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The webhook's settings couldn't be read."})
		return in, false
	}
	return in, true
}

func (a *api) hookFailed(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, supervisor.ErrNoEvents):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Events are off: " + err.Error() + "."})
	case errors.Is(err, supervisor.ErrNotAWebhook):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "That is " + err.Error() + "."})
	default:
		a.log.Error("could not set up events for Home Assistant", "err", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "That didn't work. The log has the details."})
	}
}

func (a *api) count(ctx context.Context) error {
	// Whoever asked may hang up, but the next one to ask needs the answer too.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
	defer cancel()
	st, err := a.source.Status(ctx)
	if err != nil {
		return err
	}
	// Counts without one of the apps would look like titles had gone.
	if len(st.Problems) > 0 {
		return st.Problems[0]
	}
	a.requests, a.issues = countTitles(st.Titles, a.now())
	a.at = a.now()
	return nil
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

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
