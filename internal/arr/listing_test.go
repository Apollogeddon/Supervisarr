package arr

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestRecentLists(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			reads.Add(1)
		}
		_, _ = w.Write([]byte(`[{"id": 1, "tags": [4]}]`))
	}))
	defer srv.Close()
	s := NewSonarr(srv.URL, "k")
	read := func(recently bool, want int32) {
		t.Helper()
		ctx := t.Context()
		if recently {
			ctx = Recent(ctx)
		}
		got, err := s.Series(ctx)
		if err != nil || len(got) != 1 || got[0].Tags[0] != 4 {
			t.Fatalf("%+v, %v", got, err)
		}
		got[0].Tags[0] = 9 // which is the caller's own
		if n := reads.Load(); n != want {
			t.Errorf("read %d times, want %d", n, want)
		}
	}
	read(true, 1) // nothing was read yet
	read(true, 1)
	read(false, 2)
	if err := s.command(t.Context(), "X", "id", 1); err != nil {
		t.Fatal(err)
	}
	read(true, 3) // as that may have changed something
}
