package supervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

const (
	// StuckAfter is how long a title may go without a release before it needs the user.
	StuckAfter = 48 * time.Hour
	// staleAfter is when an event that couldn't be sent stops being news.
	staleAfter = 24 * time.Hour
	// hookTimeout allows for Home Assistant reading the counts again before it answers.
	hookTimeout = 30 * time.Second
	hookPath    = "/api/webhook/"
)

// The events, as Seerr names them.
const (
	eventReady = "MEDIA_AVAILABLE"
	eventStuck = "MEDIA_FAILED"
	eventTest  = "TEST_NOTIFICATION"
)

var (
	// ErrNoEvents means that events are turned off.
	ErrNoEvents = errors.New("home_assistant.url isn't set")
	// ErrNotAWebhook means that an address isn't that of a webhook in Home Assistant.
	ErrNotAWebhook = errors.New("not the address of a Home Assistant webhook")
)

// Stuck reports whether a title has gone without a release for so long that it needs the user.
func (t TitleStatus) Stuck(now time.Time) bool {
	return t.CanSearch() && t.Reason != "" && now.Sub(t.Since) >= StuckAfter
}

// Webhook returns the webhook that Home Assistant registered.
func (s *Supervisor) Webhook(ctx context.Context) (store.Webhook, error) {
	if s.cfg.HomeAssistant.URL == "" {
		return store.Webhook{}, ErrNoEvents
	}
	return s.store.Webhook(ctx)
}

// SetWebhook has events sent to w.
func (s *Supervisor) SetWebhook(ctx context.Context, w store.Webhook) error {
	if _, err := s.hookURL(w.URL); err != nil {
		return err
	}
	return s.store.SetWebhook(ctx, w)
}

// TestWebhook sends a test event to a webhook.
func (s *Supervisor) TestWebhook(ctx context.Context, address string) error {
	return s.send(ctx, address, store.Event{What: eventTest, Title: "supervisarr", Message: "Events from supervisarr arrive here."})
}

// hookURL returns where to send events for a webhook. Only its path is taken from whoever
// registered it, so that the API key can't be used to reach other servers.
func (s *Supervisor) hookURL(address string) (string, error) {
	if s.cfg.HomeAssistant.URL == "" {
		return "", ErrNoEvents
	}
	u, err := url.Parse(address)
	if err != nil {
		return "", ErrNotAWebhook
	}
	id, ok := strings.CutPrefix(u.Path, hookPath)
	if !ok || id == "" || id == "." || id == ".." || strings.Contains(id, "/") {
		return "", ErrNotAWebhook
	}
	return strings.TrimSuffix(s.cfg.HomeAssistant.URL, "/") + hookPath + url.PathEscape(id), nil
}

// announce tells Home Assistant which titles are stuck, and what else is news. Failing to is only
// logged, as it must not hold up the work.
func (s *Supervisor) announce(ctx context.Context, lib *library) {
	if s.cfg.DryRun || s.cfg.HomeAssistant.URL == "" {
		return
	}
	hook, err := s.store.Webhook(ctx)
	if err == nil && hook.URL == "" {
		return // nobody is listening yet
	}
	if err == nil {
		err = s.findStuck(ctx, lib)
	}
	if err == nil {
		err = s.sendEvents(ctx, hook)
	}
	if err != nil {
		s.log.Error("could not send events to Home Assistant", "err", err)
	}
}

// waitingTitles returns where the titles are up to that a search came to nothing for, which only a few did. An app that doesn't
// answer is told about elsewhere.
func (s *Supervisor) waitingTitles(ctx context.Context) ([]TitleStatus, error) {
	decisions, err := s.Decisions(ctx, recentDecisions)
	if err != nil {
		return nil, err
	}
	why := waitReasons(decisions)
	if !slices.ContainsFunc(slices.Collect(maps.Values(why.live)), func(reason string) bool { return reason != "" }) {
		return nil, nil
	}
	var out []TitleStatus
	if s.radarr != nil {
		if movies, err := s.managedMovies(ctx); err == nil {
			of, _ := s.movieStatuses(ctx, why, slices.DeleteFunc(movies, func(m arr.Movie) bool { return why.of(kindFilm, m.Title, false) == "" }))
			out = append(out, of...)
		}
	}
	if s.sonarr != nil {
		if shows, err := s.managedShows(ctx); err == nil {
			of, _ := s.showStatuses(ctx, why, slices.DeleteFunc(shows, func(sh arr.Series) bool { return why.of(kindShow, sh.Title, false) == "" }))
			out = append(out, of...)
		}
	}
	return out, nil
}

func (s *Supervisor) findStuck(ctx context.Context, lib *library) error {
	titles, err := s.waitingTitles(ctx)
	if err != nil {
		return err
	}
	tmdb, tvdb := map[int]int{}, map[int]int{}
	for _, m := range lib.movies {
		tmdb[m.ID] = m.TMDB
	}
	for _, sh := range lib.series {
		tvdb[sh.ID] = sh.TVDB
	}
	for _, t := range titles {
		ctx := s.forTitle(ctx, t.Kind, t.About)
		if s.dry(ctx) || !t.Stuck(s.now()) {
			continue
		}
		e := store.Event{At: s.now(), Key: s.key(ctx, t.Kind, t.ID), What: eventStuck, Kind: t.Kind, Title: t.Title, Message: "Not found in two days: " + t.Reason}
		if t.Kind == kindFilm {
			e.TMDB = tmdb[t.ID]
		} else {
			e.TVDB = tvdb[t.ID]
		}
		if err := s.store.Announce(ctx, e); err != nil {
			return err
		}
	}
	return nil
}

func (s *Supervisor) sendEvents(ctx context.Context, hook store.Webhook) error {
	events, err := s.store.Unsent(ctx, s.now().Add(-staleAfter))
	if err != nil {
		return err
	}
	for _, e := range events {
		// The rest would fail too, and all of them are tried again in the next pass.
		if err := s.send(ctx, hook.URL, e); err != nil {
			return err
		}
		if err := s.store.Sent(ctx, e.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Supervisor) send(ctx context.Context, address string, e store.Event) (err error) {
	to, err := s.hookURL(address)
	if err != nil {
		return err
	}
	body, err := json.Marshal(payload(e))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(body))
	if err != nil {
		return errors.New("home_assistant.url is not an address")
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer func() { s.heard(&s.homeHeard, err) }()
	res, err := client.Do(req)
	if err != nil {
		// The full error has the webhook's address, and whoever knows that can send it events.
		var failed *url.Error
		if errors.As(err, &failed) {
			err = failed.Err
		}
		return fmt.Errorf("send an event: %w", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("send an event: Home Assistant answered %s", res.Status)
	}
	return nil
}

// payload has every field that Home Assistant asks Seerr for, as it stops at a missing one.
func payload(e store.Event) map[string]any {
	out := map[string]any{
		"notification_type": e.What, "event": "", "subject": e.Title, "message": e.Message, "image": "",
		"media": nil, "request": nil, "issue": nil, "comment": nil, "extra": []any{},
	}
	number := func(id int) string {
		if id == 0 {
			return ""
		}
		return strconv.Itoa(id)
	}
	status := "PENDING"
	switch e.What {
	case eventReady:
		out["event"], status = "Ready to watch", "AVAILABLE"
	case eventStuck:
		out["event"] = "Stuck"
	default:
		out["event"] = "Test"
		return out
	}
	kind := "movie"
	if e.Kind == kindShow {
		kind = "tv"
	}
	out["media"] = map[string]any{
		"media_type": kind, "imdb_id": "", "tmdb_id": number(e.TMDB), "tvdb_id": number(e.TVDB),
		"jellyfin_media_id": "", "status": status, "status4k": "UNKNOWN",
	}
	return out
}
