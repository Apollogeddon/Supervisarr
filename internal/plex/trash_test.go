package plex

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestTrash(t *testing.T) {
	t.Parallel()
	var asked []string
	broken := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.String())
		if broken {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"MediaContainer": {"Metadata": [
			{"Media": [{"Part": [{"file": "/here"}]}]},
			{"deletedAt": 5, "Media": [{"Part": [{"file": "/gone"}, {"file": "/gone too"}]}]},
			{"Media": [{"Part": [{"file": "/kept"}]}, {"deletedAt": 5, "Part": [{"file": "/other version"}]}]},
			{"deletedAt": 5}]}}`))
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL, "token")
	for kind, want := range map[string]string{Movie: "1", Show: "4"} {
		asked = nil
		there, got, err := c.Files(t.Context(), Library{Key: "3", Type: kind})
		if err != nil || !slices.Equal(there, []string{"/here", "/kept"}) || !slices.Equal(got, []string{"/gone", "/gone too", "/other version", ""}) {
			t.Errorf("%s: %q, %v", kind, got, err)
		}
		if !slices.Equal(asked, []string{"GET /library/sections/3/all?type=" + want}) {
			t.Errorf("%s: asked %q", kind, asked)
		}
	}
	asked = nil
	l := Library{Key: "3"}
	if err := c.Scan(t.Context(), l, "/a b"); err != nil {
		t.Error(err)
	}
	if err := c.EmptyTrash(t.Context(), l); err != nil {
		t.Error(err)
	}
	if !slices.Equal(asked, []string{"GET /library/sections/3/refresh?path=%2Fa+b", "PUT /library/sections/3/emptyTrash?"}) {
		t.Errorf("asked %q", asked)
	}
	broken = true
	if _, _, err := c.Files(t.Context(), l); err == nil || c.Scan(t.Context(), l, "/a") == nil || c.EmptyTrash(t.Context(), l) == nil {
		t.Error("no error from a server that is down")
	}
}
