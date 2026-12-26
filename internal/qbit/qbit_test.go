package qbit

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// serve is a client that wants a login, and answers as the versions before 5.2 did unless newer.
func serve(t *testing.T, newer bool, handle http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			good := r.FormValue("username") == "me" && r.FormValue("password") == "a&b"
			switch {
			case good:
				http.SetCookie(w, &http.Cookie{Name: "SID", Value: "1", Path: "/"})
				if newer {
					w.WriteHeader(http.StatusNoContent)
				}
			case newer:
				w.WriteHeader(http.StatusUnauthorized)
			default:
				_, _ = w.Write([]byte("Fails."))
			}
			return
		}
		if c, err := r.Cookie("SID"); err != nil || c.Value != "1" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		handle(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestLogsInAndChooses(t *testing.T) {
	for _, newer := range []bool{false, true} {
		var got []string
		url := serve(t, newer, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/torrents/files":
				if r.FormValue("hash") != "ab" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(`[{"index": 1, "name": "Pack/a.mkv", "size": 5, "progress": 1, "priority": 0}]`))
			case "/api/v2/torrents/filePrio":
				got = append(got, r.Method+" "+r.FormValue("hash")+" "+r.FormValue("id")+" "+r.FormValue("priority"))
			case "/api/v2/app/version":
				_, _ = w.Write([]byte("v5.1.0"))
			}
		})
		c := New(url+"/", "me", "a&b")
		files, err := c.Files(t.Context(), "AB")
		if err != nil || len(files) != 1 || files[0] != (File{1, "Pack/a.mkv", 5, 1, 0}) || !files[0].Done() {
			t.Fatalf("files %+v, error %v", files, err)
		}
		if _, err := c.Files(t.Context(), "cd"); !errors.Is(err, ErrNotFound) {
			t.Errorf("a torrent that isn't there: %v", err)
		}
		if err := errors.Join(c.Want(t.Context(), "AB", []int{1, 2}, false), c.Want(t.Context(), "AB", []int{3}, true), c.Want(t.Context(), "AB", nil, true)); err != nil {
			t.Error(err)
		}
		if len(got) != 2 || got[0] != "POST ab 1|2 0" || got[1] != "POST ab 3 1" {
			t.Errorf("chose %q", got)
		}
		if v, err := c.Version(t.Context()); v != "5.1.0" || err != nil {
			t.Errorf("version %q, %v", v, err)
		}
		for _, wrong := range []*Client{New(url, "me", "wrong"), New(url, "", "")} {
			if _, err := wrong.Version(t.Context()); !errors.Is(err, ErrLogin) {
				t.Errorf("with a wrong login: %v", err)
			}
		}
	}
}

func TestReportsOtherProblems(t *testing.T) {
	url := serve(t, false, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no such file", http.StatusConflict) })
	if err := New(url, "me", "a&b").Want(t.Context(), "ab", []int{9}, true); err == nil || err.Error() != "torrents/filePrio: status 409: no such file\n" {
		t.Errorf("got %v", err)
	}
}

func TestListsTorrents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/torrents/info" {
			t.Errorf("asked for %s", r.URL)
		}
		_, _ = w.Write([]byte(`[{"hash": "aa", "infohash_v1": "aa"}, {"hash": "cut", "infohash_v1": "bb"}, {"hash": "cc"}]`))
	}))
	defer srv.Close()
	got, err := New(srv.URL, "", "").Hashes(t.Context())
	if want := []string{"aa", "cut", "bb", "cc"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %v, %v, want %v", got, err, want)
	}
}
