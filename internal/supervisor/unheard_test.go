package supervisor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
)

// unanswered is a swap of a film whose grab went through without supervisarr hearing of it.
func unanswered(t *testing.T, progress float64) (*living, string) {
	t.Helper()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
	l.sends("new", progress, []int{0}, "new/new.mkv")
	key := l.swapTo(t, partOf("new", 0))
	w := &wrong{how: cutOff, at: 1, only: "POST /api/v3/release"}
	l.through(t, w)
	w.on = true
	return l, key
}

func TestGoesOnWithAGrabWhoseAnswerWasLost(t *testing.T) {
	t.Parallel()
	l, _ := unanswered(t, 0.5)
	l.goOn(10 * time.Minute)
	l.arrives("new")
	l.goOn(time.Minute)
	if l.from(t, 0) != "new" || len(l.grabs) != 1 {
		t.Errorf("from %q, grabbed %v", l.from(t, 0), l.grabs)
	}
	said(t, l, "you have new now")
}

func TestStopsASwapWhoseAnswerWasLost(t *testing.T) {
	t.Parallel()
	for name, onRecord := range map[string]bool{"once it's on record": true, "before it's on record": false} {
		t.Run(name, func(t *testing.T) {
			l, key := unanswered(t, 0.5)
			l.Swaps(context.Background())
			if l.client.more["new"] == nil {
				t.Fatal("nothing was grabbed")
			}
			if !onRecord {
				l.queue = nil
				l.history = slices.DeleteFunc(l.history, func(h obj) bool { return h["eventType"] == "grabbed" && h["sourceTitle"] == "new" })
			}
			if err := l.StopSwap(t.Context(), kindFilm, 1); err != nil {
				t.Fatal(err)
			}
			l.goOn(time.Minute)
			if l.client.more["new"] != nil || len(l.queue) != 0 || l.client.more["old"] == nil || l.from(t, 0) != "old" {
				t.Errorf("from %q, client %v, queue %v", l.from(t, 0), l.client.more, l.queue)
			}
			if r, there := l.pending(t, key); there && r.Ended.IsZero() {
				t.Error("still swapping")
			}
		})
	}
}

// The app may have taken the new copy by itself by the time that supervisarr looks.
func TestFindsThatAnUnheardGrabWasImported(t *testing.T) {
	t.Parallel()
	l, _ := unanswered(t, 1)
	l.Swaps(context.Background())
	l.has(0, "new", "new", "/dl/new/new.mkv")
	l.goOn(time.Minute)
	said(t, l, "you have new now")
}

func TestTellsAGrabThatFailedFromOneThatMayNotHave(t *testing.T) {
	t.Parallel()
	dial := &net.OpError{Op: "dial", Err: errors.New("refused")}
	for err, want := range map[error]bool{
		&arr.StatusError{Code: http.StatusConflict}:                        false,
		&arr.StatusError{Code: http.StatusInternalServerError}:             false,
		&arr.StatusError{Code: http.StatusGatewayTimeout}:                  true,
		&url.Error{Op: "Post", Err: dial}:                                  false,
		&url.Error{Op: "Post", Err: context.DeadlineExceeded}:              true,
		&url.Error{Op: "Post", Err: &net.OpError{Op: "read", Err: io.EOF}}: true,
		errors.New("the database is locked"):                               false,
	} {
		if got := mayHaveGrabbed(err); got != want {
			t.Errorf("%v: %v", err, got)
		}
	}
}

// lostGrab is a harness whose app takes the first grab without its answer arriving.
func lostGrab(t *testing.T, radarr, sonarr *fakeArr, on string) *harness {
	t.Helper()
	h := newHarness(t, radarr, sonarr, []string{on}, nil)
	w := &wrong{how: cutOff, at: 1, only: "POST /api/v3/release"}
	h.through(t, w)
	w.on = true
	return h
}

// Another release would be a second copy of the same title.
func TestGrabsNothingElseWhenTheAnswerWasLost(t *testing.T) {
	t.Parallel()
	past := func(guid string, episode int) obj {
		return event("grabbed", guid, "ABC", episode, testNow.Format(time.RFC3339))
	}
	for name, now := range map[string]bool{"on record at once": true, "on record later": false} {
		for _, film := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, film %t", name, film), func(t *testing.T) {
				t.Parallel()
				f := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {release("a", 50), release("b", 40)}}}
				queue := []obj{{"id": 5, "movieId": 1, "downloadId": "ABC", "size": 100, "sizeleft": 50, "status": "downloading"}}
				history := []obj{past("a", 0)}
				var h *harness
				if film {
					h = lostGrab(t, f, nil, "m1")
				} else {
					f.titles, f.single = []obj{series(1, nil)}, nil
					f.episodes = []obj{episode(1, nil), episode(2, nil)}
					f.season = []obj{pack("a", 50, 1, 2), pack("b", 40, 1, 2)}
					queue, history = nil, nil
					for _, id := range []int{1, 2} {
						queue = append(queue, obj{"id": id, "seriesId": 1, "episodeId": id, "downloadId": "ABC", "size": 100, "sizeleft": 50, "status": "downloading"})
						history = append(history, past("a", id))
					}
					h = lostGrab(t, nil, f, "s1")
				}
				f.onGrab = func(string) {
					if now {
						f.queue, f.history = queue, history
					}
				}
				h.pass(t)
				equal(t, "grabs", f.grabs, []string{"a"})
				grabs, err := h.store.LatestGrabs(t.Context())
				if err != nil || len(grabs) > 0 != now {
					t.Errorf("noted %v, %v", grabs, err)
				}
				f.queue, f.history = queue, history
				for range 4 {
					h.clock = h.clock.Add(5 * time.Minute)
					h.pass(t)
				}
				equal(t, "grabs once it's in the queue", f.grabs, []string{"a"})
			})
		}
	}
}

func TestTriesAgainWhenAnUnheardGrabCameToNothing(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {release("a", 50), release("b", 40)}}}
	h := lostGrab(t, r, nil, "m1")
	h.pass(t)
	h.clock = h.clock.Add(5 * time.Minute)
	h.pass(t)
	equal(t, "grabs meanwhile", r.grabs, []string{"a"})
	h.clock = h.clock.Add(retryFailed)
	h.pass(t)
	equal(t, "grabs", r.grabs, []string{"a", "a"})
}

// Its files are checked like those of any other grab, once it turns up.
func TestChecksADownloadWhoseGrabWentUnheard(t *testing.T) {
	t.Parallel()
	client := &fakeTorrents{files: []obj{file(0, "setup.exe", 1)}}
	r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {with(release("a", 50), obj{"infoHash": "abc"})}}}
	h := newHarness(t, r, nil, []string{"m1"}, func(c *config.Config) { c.Torrent.URL = client.serve(t) })
	w := &wrong{how: cutOff, at: 1, only: "POST /api/v3/release"}
	h.through(t, w)
	w.on = true
	h.pass(t)
	r.queue = []obj{{"id": 5, "movieId": 1, "downloadId": "ABC", "status": "downloading"}}
	r.history = []obj{event("grabbed", "a", "ABC", 0, testNow.Format(time.RFC3339))}
	h.clock = h.clock.Add(5 * time.Minute)
	h.pass(t)
	if got := h.reasons(t); !strings.Contains(got, "turn down: ") {
		t.Errorf("said %s", got)
	}
}
