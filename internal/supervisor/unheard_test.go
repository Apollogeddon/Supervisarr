package supervisor

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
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
