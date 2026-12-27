package supervisor

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// fakeAccount is plex.tv with the settings of one account.
type fakeAccount struct {
	sources map[string]string
	reads   int
	changes []string
	deaf    bool   // accepts changes without making them
	broken  string // the method that fails
}

// managedOnly is off for managed users, and on for the owner.
const managedOnly = "opt_out_managed"

func (f *fakeAccount) harness(t *testing.T, change func(*config.Config)) *harness {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const settings = "/api/v2/user/some-id/settings/opt_outs"
		if r.Header.Get("X-Plex-Token") != "token" || strings.Contains(r.URL.String(), "token") {
			t.Errorf("%s %s has the token in the wrong place", r.Method, r.URL)
		}
		switch at := r.Method + " " + r.URL.Path; {
		case r.Method == f.broken:
			w.WriteHeader(http.StatusInternalServerError)
		case at == "GET /api/v2/user":
			_ = json.NewEncoder(w).Encode(obj{"uuid": "some-id"})
		case at == "GET "+settings:
			f.reads++
			_ = json.NewEncoder(w).Encode(f.sources)
		case at == "POST "+settings:
			key, value := r.URL.Query().Get("key"), r.URL.Query().Get("value")
			f.changes = append(f.changes, key+"="+value)
			if !f.deaf {
				f.sources[key] = value
			}
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	t.Cleanup(srv.Close)
	h := newHarness(t, &fakeArr{}, nil, nil, change)
	h.account = plex.New(srv.URL, "token")
	return h
}

func TestSetsWhatTheAccountShows(t *testing.T) {
	t.Parallel()
	discover := func(c *config.Config) { c.Plex.Discover = true }
	hide := func(c *config.Config) { c.Plex.HideChannels = true }
	both := func(c *config.Config) { discover(c); hide(c) }
	allOff := map[string]string{plex.DiscoverSource: plex.SourceOff, plex.SearchSource: plex.SourceOff}
	for name, tc := range map[string]struct {
		sources map[string]string
		change  func(*config.Config)
		want    []string
	}{
		"turns on what is off":          {allOff, discover, []string{"includeDiscoverSource=opt_in", "includeMetadataInSearch=opt_in"}},
		"only what is off":              {map[string]string{plex.DiscoverSource: plex.SourceOn, plex.SearchSource: plex.SourceOff}, discover, []string{"includeMetadataInSearch=opt_in"}},
		"on for the owner is on":        {map[string]string{plex.DiscoverSource: managedOnly, plex.SearchSource: managedOnly}, discover, nil},
		"hides the channels":            {map[string]string{plex.FreeSource: plex.SourceOn, plex.LiveSource: managedOnly}, hide, []string{"tv.plex.provider.vod=opt_out", "tv.plex.provider.epg=opt_out"}},
		"hidden ones stay":              {map[string]string{plex.FreeSource: plex.SourceOff, plex.LiveSource: plex.SourceOff}, hide, nil},
		"never set, so on":              {map[string]string{}, both, []string{"tv.plex.provider.vod=opt_out", "tv.plex.provider.epg=opt_out"}},
		"nothing without being asked":   {allOff, nil, nil},
		"a dry run only says so":        {allOff, func(c *config.Config) { both(c); c.DryRun = true }, nil},
		"watch history is yours to say": {map[string]string{plex.HistorySource: plex.SourceOff}, discover, nil},
	} {
		f := &fakeAccount{sources: maps.Clone(tc.sources)}
		h := f.harness(t, tc.change)
		h.pass(t)
		h.pass(t)
		equal(t, name, f.changes, tc.want)
	}
}

func TestLooksAtTheAccountOnceADay(t *testing.T) {
	t.Parallel()
	f := &fakeAccount{sources: map[string]string{}}
	h := f.harness(t, func(c *config.Config) { c.Plex.Discover = true })
	for _, want := range []int{1, 1, 2} {
		h.pass(t)
		if f.reads != want {
			t.Errorf("looked %d times, want %d", f.reads, want)
		}
		h.clock = h.clock.Add(checkAccountEvery / 2)
	}

	h = f.harness(t, nil)
	f.reads = 0
	if h.pass(t); f.reads != 0 {
		t.Error("looked without being asked to")
	}
}

// A failure is told, leaves the pass alone, and is tried again sooner, but not on every pass.
func TestTriesTheAccountAgain(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]*fakeAccount{
		"can't be read":    {broken: http.MethodGet},
		"can't be changed": {broken: http.MethodPost},
		"doesn't listen":   {deaf: true},
	} {
		f.sources = map[string]string{plex.DiscoverSource: plex.SourceOff}
		h := f.harness(t, func(c *config.Config) { c.Plex.Discover = true })
		var log bytes.Buffer
		h.log = slog.New(slog.NewTextHandler(&log, nil))
		h.pass(t)
		h.pass(t)
		if n := strings.Count(log.String(), "level=ERROR"); n != 1 || f.sources[plex.DiscoverSource] != plex.SourceOff {
			t.Errorf("%s: %d errors in\n%s", name, n, log.String())
		}
		if d, err := h.store.Decisions(t.Context(), 9); err != nil || len(d) != 0 {
			t.Errorf("%s: recorded %v, %v", name, d, err)
		}
		f.broken, f.deaf = "", false
		h.clock = h.clock.Add(retryAfter)
		if h.pass(t); f.sources[plex.DiscoverSource] != plex.SourceOn {
			t.Errorf("%s: not tried again", name)
		}
	}
}

func TestSaysWhenPlexKeepsNoHistory(t *testing.T) {
	t.Parallel()
	f := &fakeAccount{sources: map[string]string{plex.HistorySource: plex.SourceOff}}
	h := f.harness(t, func(c *config.Config) { c.Plex.Discover = true })
	var log bytes.Buffer
	h.log = slog.New(slog.NewTextHandler(&log, nil))
	h.pass(t)
	h.clock = h.clock.Add(checkAccountEvery)
	h.pass(t)
	if n := strings.Count(log.String(), "keep your watch history"); n != 1 {
		t.Errorf("said so %d times", n)
	}
}
