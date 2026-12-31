package arr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

const key = "secret-key"

func server(t *testing.T, h http.HandlerFunc) *Radarr {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewRadarr(srv.URL+"/", key)
}

func reply(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
}

func TestErrorsAreShortAndHideTheKey(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"error page": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(strings.Repeat("x", 100_000)))
		},
		"not JSON":     reply("<html>sign in</html>"),
		"cut short":    reply(`[{"id": 1`),
		"hung up":      func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"unauthorised": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := server(t, h).Movies(context.Background())
			if err == nil {
				t.Fatal("no error")
			}
			if msg := err.Error(); len(msg) > 500 || strings.Contains(msg, key) {
				t.Errorf("%d characters: %.500s", len(msg), msg)
			}
		})
	}
}

func TestStatusIsKept(t *testing.T) {
	_, err := server(t, http.NotFound).Movies(context.Background())
	var status *StatusError
	if !errors.As(err, &status) || status.Code != http.StatusNotFound {
		t.Errorf("got %v", err)
	}
}

func TestKeyIsNotSentToAnotherHost(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed the redirect") }))
	defer other.Close()
	r := server(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	if _, err := r.Movies(context.Background()); err == nil {
		t.Error("no error")
	}
}

func TestSearchGivesUp(t *testing.T) {
	r := server(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	r.SearchTimeout = 50 * time.Millisecond
	if _, err := r.SearchMovie(context.Background(), 1); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrTooSlow) {
		t.Errorf("got %v", err)
	}
}

func TestPicksByName(t *testing.T) {
	profiles := server(t, reply(`[{"id": 1, "name": "Any"}, {"id": 2, "name": "HD"}]`))
	for name, want := range map[string]int{"": 1, "HD": 2, "4K": 0} {
		id, err := profiles.QualityProfile(context.Background(), name)
		if id != want || (err != nil) != (want == 0) {
			t.Errorf("profile %q: got %d, %v", name, id, err)
		}
	}
	folders := server(t, reply(`[{"path": "/a/"}, {"path": "/b"}]`))
	for path, want := range map[string]string{"": "/a/", "/a": "/a/", "/b/": "/b", "/c": ""} {
		f, err := folders.RootFolder(context.Background(), path)
		if f.Path != want || (err != nil) != (want == "") {
			t.Errorf("folder %q: got %q, %v", path, f.Path, err)
		}
	}
	// The apps save tags in lower case.
	if id, err := server(t, reply(`[{"id": 3, "label": "stream"}]`)).Tag(context.Background(), "Stream"); id != 3 || err != nil {
		t.Errorf("tag: got %d, %v", id, err)
	}
}

func TestTimeLeft(t *testing.T) {
	for in, want := range map[string]time.Duration{
		`"00:12:34"`: 12*time.Minute + 34*time.Second, `"1.02:03:04"`: 26*time.Hour + 3*time.Minute + 4*time.Second, `"00:00:07.1234567"`: 7 * time.Second,
		`null`: 0, `"soon"`: 0, `""`: 0, `7`: 0,
	} {
		var d Download
		if err := json.Unmarshal([]byte(`{"size":1,"timeleft":`+in+`}`), &d); err != nil || time.Duration(d.TimeLeft) != want || d.Size != 1 {
			t.Errorf("%s: %s, error %v", in, time.Duration(d.TimeLeft), err)
		}
	}
}

func TestReadsEveryPageOfTheQueue(t *testing.T) {
	const total = 2500
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
		records := []map[string]int{}
		for id := (page-1)*size + 1; id <= min(page*size, total); id++ {
			records = append(records, map[string]int{"id": id, "episodeId": id})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"totalRecords": total, "records": records})
	}))
	defer srv.Close()
	queue, err := NewSonarr(srv.URL, key).QueuedEpisodes(context.Background())
	if err != nil || len(queue) != total || !queue.Has(total) {
		t.Errorf("got %d of %d, %v", len(queue), total, err)
	}
}

func TestScore(t *testing.T) {
	for body, want := range map[string]Score{
		`{"votes": 9, "value": 7.6}`: 7.6, `{"imdb": {"value": 6.7}, "tmdb": {"value": 6.5}, "metacritic": {"value": 38}}`: 6.5,
		`{"imdb": {"value": 6.7}, "tmdb": {"value": 0}}`: 6.7, `{"metacritic": {"value": 38}}`: 0, `null`: 0,
	} {
		var d Details
		if err := json.Unmarshal([]byte(`{"ratings": `+body+`}`), &d); err != nil || d.Score != want {
			t.Errorf("%s: got %v, %v", body, d.Score, err)
		}
	}
}
