package arr

import (
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestClientsForATag(t *testing.T) {
	r := server(t, reply(`[{"id": 3, "enable": true, "tags": [7]}, {"id": 1, "enable": true, "tags": [7, 8]}, {"id": 2, "enable": true, "tags": []}, {"id": 4, "enable": false, "tags": [9]}]`))
	for tag, want := range map[int][]int{7: {1, 3}, 8: {1}, 9: {2}, 0: {2}} {
		if got, err := r.ClientsFor(t.Context(), tag); err != nil || !slices.Equal(got, want) {
			t.Errorf("%d: got %v and %v", tag, got, err)
		}
	}
}

func TestWhetherAFolderIsInUse(t *testing.T) {
	r := server(t, func(w http.ResponseWriter, r *http.Request) {
		body := map[string]string{
			"/films":       `{"directories": [{"path": "/films/Empty/"}, {"path": "/films/Full/"}]}`,
			"/films/Empty": `{"directories": [], "files": []}`,
			"/films/Full":  `{"files": [{"path": "/films/Full/a.srt"}]}`,
		}[r.URL.Query().Get("path")]
		if body == "" {
			t.Errorf("asked for %s", r.URL)
		}
		_, _ = w.Write([]byte(body))
	})
	for path, want := range map[string]bool{"/films/Empty": false, "/films/Full": true, "/films/New": false} {
		if got, err := r.InUse(t.Context(), "/films", path); err != nil || got != want {
			t.Errorf("%s: %v and %v", path, got, err)
		}
	}
	if _, err := server(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }).InUse(t.Context(), "/films", "/films/New"); err == nil {
		t.Error("took a failure for an empty folder")
	}
}

// Radarr says of any film that it's available when it's only looked up.
func TestWhetherAFilmIsAtHome(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for body, want := range map[string]bool{
		`{"status": "released"}`: true,
		`{"status": "inCinemas", "isAvailable": true, "inCinemas": "2026-05-01T00:00:00Z"}`:     false,
		`{"status": "inCinemas", "digitalRelease": "2026-06-02T00:00:00Z"}`:                     false,
		`{"status": "inCinemas", "digitalRelease": "2026-05-31T00:00:00Z"}`:                     true,
		`{"physicalRelease": "2026-05-31T00:00:00Z", "digitalRelease": "2026-07-01T00:00:00Z"}`: true,
		`{"status": "announced"}`: false, `{}`: false,
	} {
		d, err := server(t, reply(body)).LookUp(t.Context(), 1)
		if err != nil || d.AtHome(now) != want {
			t.Errorf("%s: %v and %v", body, d.AtHome(now), err)
		}
	}
}

// Every other way to remove a title keeps its files.
func TestWhatRemovesFiles(t *testing.T) {
	var got string
	r := server(t, func(_ http.ResponseWriter, r *http.Request) { got = r.URL.Query().Get("deleteFiles") })
	s := NewSonarr(r.base, key)
	for want, remove := range map[string][]func() error{
		"true":  {func() error { return r.RemoveWithFiles(t.Context(), 1) }, func() error { return s.RemoveWithFiles(t.Context(), 1) }},
		"false": {func() error { return r.RemoveMovie(t.Context(), 1) }, func() error { return s.RemoveSeries(t.Context(), 1) }},
	} {
		for _, f := range remove {
			if err := f(); err != nil || got != want {
				t.Errorf("got %s and %v, want %s", got, err, want)
			}
		}
	}
}
