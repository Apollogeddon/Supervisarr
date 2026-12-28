package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// counted counts the requests to the apps and the torrent client by what they are for.
func (h *harness) counted(t *testing.T) func() (of map[string]int, all int) {
	t.Helper()
	w := &wrong{}
	h.through(t, w)
	see, of := w.see, map[string]int{}
	w.see = func(r *http.Request) {
		of[r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v3/")]++
		see(r)
	}
	return func() (map[string]int, int) {
		w.mu.Lock()
		defer w.mu.Unlock()
		was, all := of, 0
		of = map[string]int{}
		for _, n := range was {
			all += n
		}
		return was, all
	}
}

// manyShows is a library of shows, of which only the first is up to date.
func manyShows(n int, change func(*config.Config)) func(t *testing.T) *harness {
	return func(t *testing.T) *harness {
		s, keys := &fakeArr{}, []string{}
		for id := 1; id <= n; id++ {
			s.titles, keys = append(s.titles, series(id, nil)), append(keys, "s"+strconv.Itoa(id))
		}
		s.episodes = []obj{episode(1, obj{"hasFile": true, "episodeFileId": 1})}
		return newHarness(t, nil, s, keys, change)
	}
}

func TestReadsTheHistoryOfAShowOnce(t *testing.T) {
	t.Parallel()
	h := manyShows(50, nil)(t)
	h.sonarr.episodes = append(h.sonarr.episodes, episode(2, nil))
	for id := 1; id <= 50; id++ {
		if err := h.store.Ask(t.Context(), h.key(t.Context(), kindShow, id), 2, testNow); err != nil {
			t.Fatal(err)
		}
	}
	count := h.counted(t)
	st, err := h.Status(t.Context())
	if err != nil || len(st.Problems) > 0 || len(st.Titles) != 50 {
		t.Fatalf("%d titles, %v, %v", len(st.Titles), st.Problems, err)
	}
	if of, _ := count(); of["GET history/series"] != 50 || of["GET episode"] != 50 {
		t.Errorf("asked for %v", of)
	}
	h.sonarr.episodes = h.sonarr.episodes[:1] // which leaves nothing that the user could have deleted
	if _, err := h.Status(t.Context()); err != nil {
		t.Fatal(err)
	}
	if of, all := count(); of["GET history/series"] != 0 || all > 60 {
		t.Errorf("%d requests for shows that are up to date: %v", all, of)
	}
}

func TestLooksForStuckTitlesAmongThoseThatWait(t *testing.T) {
	t.Parallel()
	home := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(home.Close)
	h := manyShows(50, func(c *config.Config) { c.HomeAssistant.URL = home.URL })(t)
	count := h.counted(t)
	lib, err := h.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	count()
	if err := h.findStuck(t.Context(), lib); err != nil {
		t.Fatal(err)
	}
	if of, all := count(); all != 0 {
		t.Errorf("none waits, and it asked for %v", of)
	}
	if err := h.store.Record(t.Context(), store.Decision{At: testNow, Action: "wait", Kind: kindShow, Title: "S S01E02", Reason: "no releases found"}); err != nil {
		t.Fatal(err)
	}
	h.sonarr.titles[0]["title"] = "S"
	for _, s := range h.sonarr.titles[1:] {
		s["title"] = "Another"
	}
	if err := h.findStuck(t.Context(), lib); err != nil {
		t.Fatal(err)
	}
	if of, _ := count(); of["GET episode"] != 1 {
		t.Errorf("one waits, and it asked for %v", of)
	}
}

func TestReadsTheProfilesOnceForACopyToKeep(t *testing.T) {
	t.Parallel()
	d := newStreamed(t, false, map[int]string{101: "old", 102: "old"}, nil)
	d.keepIt(t)
	count := d.counted(t)
	d.passes(t, 1)
	of, all := count()
	if d.savingOf(t) == nil {
		t.Fatal("it isn't being saved")
	}
	if of["GET qualityprofile"] > 4 || of["GET rootfolder"] > 3 || all > 32 {
		t.Errorf("%d requests: %v", all, of)
	}
}

func TestTheTitlePageAsksForNothingTwice(t *testing.T) {
	t.Parallel()
	d := newStreamed(t, false, map[int]string{101: "old", 102: "old"}, nil)
	d.pass(t) // which finds the folders
	count := d.counted(t)
	got, err := d.Details(t.Context(), kindShow, 1)
	if err != nil || got.KeepsIn == "" {
		t.Fatalf("keeps in %q, %v", got.KeepsIn, err)
	}
	of, _ := count()
	for what, n := range of {
		if n > 1 {
			t.Errorf("asked %d times for %s", n, what)
		}
	}
}

func TestReadsOneFilmForOneFilm(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, obj{"hasFile": true, "movieFile": obj{"id": 4}}), movie(2, nil)}}
	h := newHarness(t, r, nil, []string{"m1", "m2"}, nil)
	count := h.counted(t)
	if file, _, err := h.fileOf(t.Context(), kindFilm, 1, 0); err != nil || file != 4 {
		t.Errorf("file %d, %v", file, err)
	}
	if file, _, err := h.fileOf(t.Context(), kindFilm, 9, 0); err != nil || file != 0 {
		t.Errorf("a film that is gone has file %d, %v", file, err)
	}
	if o, err := h.filmCopies(t.Context(), 1); err != nil || len(o.have) != 1 {
		t.Errorf("%+v, %v", o, err)
	}
	if _, err := h.filmCopies(t.Context(), 9); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("a film that is gone: %v", err)
	}
	if of, _ := count(); of["GET movie"] != 0 {
		t.Errorf("asked for %v", of)
	}
}

// A big server can take longer to list what it has than a page can wait.
func TestAsksASlowPlexOnce(t *testing.T) {
	t.Parallel()
	var asks atomic.Int32
	answer := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/library/sections" {
			_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Directory": []obj{{"key": "1", "type": "movie", "title": "Films"}}}})
			return
		}
		n := asks.Add(1)
		select {
		case <-answer:
		case <-r.Context().Done():
			return
		}
		_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Metadata": []obj{{"ratingKey": strconv.Itoa(int(n)), "title": "One"}}}})
	}))
	t.Cleanup(srv.Close)
	h := newHarness(t, &fakeArr{}, nil, nil, func(c *config.Config) { c.Plex.URL = srv.URL })
	// Whoever asks first leaves, and so does the next one.
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		if got := h.contents(ctx)[kindFilm]; len(got) != 0 {
			t.Errorf("already has %v", got)
		}
		cancel()
	}
	answer <- struct{}{}
	has := func(key string) {
		t.Helper()
		for range 500 {
			if got := h.contents(t.Context())[kindFilm]; len(got) == 1 && got[0].RatingKey == key {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("never got %s", key)
	}
	has("1")
	if n := asks.Load(); n != 1 {
		t.Errorf("asked %d times", n)
	}
	h.clock = h.clock.Add(2 * plexEvery)
	at := time.Now()
	if got := h.contents(t.Context())[kindFilm]; len(got) != 1 || got[0].RatingKey != "1" || time.Since(at) > plexTakes/2 {
		t.Errorf("waited %s for %v", time.Since(at), got)
	}
	answer <- struct{}{}
	has("2")
	if n := asks.Load(); n != 2 {
		t.Errorf("asked %d times", n)
	}
}

func TestRemembersTheLatestEpisodeOfEachShow(t *testing.T) {
	t.Parallel()
	v := &viewer{held: []obj{}}
	for id := range 30 {
		v.history = append(v.history, saw(id+1, 1))
	}
	h := newHarness(t, nil, &fakeArr{titles: []obj{series(1, obj{"title": "S"})}}, []string{"s1"}, follow(v, t, 1))
	h.pass(t)
	if at, err := h.upTo(t.Context(), 1); err != nil || at.Episode != 30 || len(h.views) != 1 {
		t.Errorf("up to %+v of %v, %v", at, h.views, err)
	}
}

func TestDoesAFewThingsAtOnce(t *testing.T) {
	t.Parallel()
	var now, most, done atomic.Int32
	if err := together(20, func(int) error {
		n := now.Add(1)
		for was := most.Load(); n > was && !most.CompareAndSwap(was, n); was = most.Load() {
		}
		time.Sleep(5 * time.Millisecond)
		now.Add(-1)
		done.Add(1)
		return nil
	}); err != nil || done.Load() != 20 || most.Load() < 2 || most.Load() > readsAtOnce {
		t.Errorf("did %d, %d at once, %v", done.Load(), most.Load(), err)
	}
	broken := errors.New("broken")
	done.Store(0)
	if err := together(1000, func(int) error { done.Add(1); return broken }); !errors.Is(err, broken) || done.Load() > 2*readsAtOnce {
		t.Errorf("did %d after a failure, %v", done.Load(), err)
	}
}
