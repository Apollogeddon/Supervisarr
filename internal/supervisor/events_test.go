package supervisor

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// fakeHome is a Home Assistant that takes events.
type fakeHome struct {
	status int
	got    []string
	last   obj
}

func (f *fakeHome) serve(t *testing.T) func(*config.Config) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.status != 0 {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(f.status)
			return
		}
		f.last = nil
		if err := json.NewDecoder(r.Body).Decode(&f.last); err != nil {
			t.Error(err)
		}
		f.got = append(f.got, r.URL.Path+" "+f.last["notification_type"].(string)+" "+f.last["subject"].(string))
	}))
	t.Cleanup(srv.Close)
	return func(c *config.Config) { c.HomeAssistant.URL = srv.URL + "/" }
}

const hookAddress = "http://somewhere.else/api/webhook/abc"

func (h *harness) listen(t *testing.T) {
	t.Helper()
	if err := h.SetWebhook(t.Context(), store.Webhook{URL: hookAddress}); err != nil {
		t.Fatal(err)
	}
}

func TestTellsHomeAssistantWhenATitleIsReady(t *testing.T) {
	t.Parallel()
	added := testNow.Add(-time.Hour).Format(time.RFC3339)
	home := &fakeHome{}
	r := &fakeArr{titles: []obj{movie(1, obj{"added": added}), movie(2, obj{"added": added, "hasFile": true})}}
	h := newHarness(t, r, nil, []string{"m1", "m2"}, home.serve(t))
	h.listen(t)
	h.pass(t)
	equal(t, "events", home.got, nil)

	// It's sent once Home Assistant is back, and only once.
	r.titles[0]["hasFile"] = true
	home.status = http.StatusBadGateway
	h.pass(t)
	home.status = 0
	h.pass(t)
	h.pass(t)
	equal(t, "events", home.got, []string{"/api/webhook/abc MEDIA_AVAILABLE M"})
	media := home.last["media"].(obj)
	if media["media_type"] != "movie" || media["tmdb_id"] != "1" || media["tvdb_id"] != "" || media["status"] != "AVAILABLE" {
		t.Errorf("media %v", media)
	}
}

func TestDropsNewsThatIsADayOld(t *testing.T) {
	t.Parallel()
	home := &fakeHome{status: http.StatusBadGateway}
	r := &fakeArr{titles: []obj{movie(1, obj{"added": testNow.Format(time.RFC3339)})}}
	h := newHarness(t, r, nil, []string{"m1"}, home.serve(t))
	h.listen(t)
	h.pass(t)
	r.titles[0]["hasFile"] = true
	h.pass(t)
	home.status = 0
	h.clock = h.clock.Add(25 * time.Hour)
	h.pass(t)
	equal(t, "events", home.got, nil)
}

func TestTellsHomeAssistantWhenATitleIsStuck(t *testing.T) {
	t.Parallel()
	home := &fakeHome{}
	s := &fakeArr{titles: []obj{series(3, nil)}, episodes: []obj{episode(1, nil)}}
	h := newHarness(t, nil, s, []string{"s3"}, home.serve(t))
	h.pass(t) // nobody listens yet
	equal(t, "events", home.got, nil)
	h.listen(t)
	h.pass(t)
	h.pass(t)
	equal(t, "events", home.got, []string{"/api/webhook/abc MEDIA_FAILED S"})
	if media := home.last["media"].(obj); media["media_type"] != "tv" || media["tvdb_id"] != "3" || media["tmdb_id"] != "" {
		t.Errorf("media %v", media)
	}
	if m := home.last["message"].(string); !strings.HasPrefix(m, "Not found in two days: ") {
		t.Errorf("message %q", m)
	}
}

func TestADryRunSendsNoEvents(t *testing.T) {
	t.Parallel()
	home := &fakeHome{}
	change := home.serve(t)
	s := &fakeArr{titles: []obj{series(3, nil)}, episodes: []obj{episode(1, nil)}}
	h := newHarness(t, nil, s, []string{"s3"}, func(c *config.Config) { change(c); c.DryRun = true })
	h.listen(t)
	h.pass(t)
	h.pass(t)
	equal(t, "events", home.got, nil)
	// The test that Home Assistant asks for changes nothing, so it still works.
	if err := h.TestWebhook(t.Context(), hookAddress); err != nil {
		t.Error(err)
	}
	equal(t, "events", home.got, []string{"/api/webhook/abc TEST_NOTIFICATION supervisarr"})
}

func TestWebhookAddresses(t *testing.T) {
	t.Parallel()
	home := &fakeHome{}
	h := newHarness(t, &fakeArr{}, nil, nil, home.serve(t))
	for _, address := range []string{
		"", "http://ha/", "http://ha/api/webhook/", "http://ha/api/webhook/a/b", "http://ha/api/webhook/..",
		"http://ha/api/webhook/a%2F..%2Fb", "http://ha/other/abc", "https://hooks.example.com/abc", "::",
	} {
		if err := h.TestWebhook(t.Context(), address); !errors.Is(err, ErrNotAWebhook) {
			t.Errorf("test %q: %v", address, err)
		}
		if err := h.SetWebhook(t.Context(), store.Webhook{URL: address}); !errors.Is(err, ErrNotAWebhook) {
			t.Errorf("set %q: %v", address, err)
		}
	}
	equal(t, "events", home.got, nil)

	home.status = http.StatusTemporaryRedirect
	if err := h.TestWebhook(t.Context(), hookAddress); err == nil || strings.Contains(err.Error(), "abc") {
		t.Errorf("a redirect: %v", err)
	}
	h.cfg.HomeAssistant.URL = "http://127.0.0.1:1"
	if err := h.TestWebhook(t.Context(), hookAddress); err == nil || strings.Contains(err.Error(), "abc") {
		t.Errorf("nobody there: %v", err)
	}
	h.cfg.HomeAssistant.URL = ""
	if _, err := h.Webhook(t.Context()); !errors.Is(err, ErrNoEvents) {
		t.Errorf("turned off: %v", err)
	}
	if err := h.TestWebhook(t.Context(), hookAddress); !errors.Is(err, ErrNoEvents) {
		t.Errorf("test, turned off: %v", err)
	}
}

// What a dry run couldn't find says nothing about a title that is live now.
func TestADryRunLeavesNothingStuck(t *testing.T) {
	t.Parallel()
	home := &fakeHome{}
	s := &fakeArr{titles: []obj{series(3, nil)}, episodes: []obj{episode(1, nil)}}
	h := newHarness(t, nil, s, []string{"s3"}, home.serve(t))
	h.listen(t)
	if err := h.store.Record(t.Context(), store.Decision{At: testNow.Add(-time.Hour), DryRun: true, Action: "wait", Kind: kindShow, Title: "S S01E01", Reason: "no usable release among 0 found"}); err != nil {
		t.Fatal(err)
	}
	if st, err := h.Status(t.Context()); err != nil || st.Titles[0].Reason != "" {
		t.Errorf("%+v, %v", st.Titles, err)
	}
	h.pass(t)
	equal(t, "events", home.got, nil)
	// Its own search does.
	h.pass(t)
	equal(t, "events", home.got, []string{"/api/webhook/abc MEDIA_FAILED S"})
}
