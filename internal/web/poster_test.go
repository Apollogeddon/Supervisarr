package web

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

// A page asks for dozens of posters together, which used to be held all at once.
func TestHoldsAFewPostersAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := &handler{log: slog.New(slog.DiscardHandler), posters: make(chan struct{}, postersAtOnce)}
		var held, sent atomic.Int32
		free := make(chan struct{})
		var all sync.WaitGroup
		for range 60 {
			all.Go(func() {
				w := httptest.NewRecorder()
				h.sendPoster(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/poster/movie/1", nil), func() ([]byte, error) {
					held.Add(1)
					<-free
					held.Add(-1)
					return []byte("GIF89a"), nil
				})
				if w.Body.String() == "GIF89a" {
					sent.Add(1)
				}
			})
		}
		synctest.Wait()
		if n := held.Load(); n != postersAtOnce {
			t.Errorf("holds %d", n)
		}
		close(free)
		all.Wait()
		if n := sent.Load(); n != 60 {
			t.Errorf("sent %d", n)
		}
	})
}
