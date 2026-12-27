package plex

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRedirects(t *testing.T) {
	const list = `{"MediaContainer":{"Metadata":[{"ratingKey":"a","title":"Northbound","type":"movie"}]}}`
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("asked another server, with the token")
	}))
	defer elsewhere.Close()
	puts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut:
			puts++
			http.Redirect(w, r, "/changed", http.StatusTemporaryRedirect)
		case r.URL.Path == "/away":
			http.Redirect(w, r, elsewhere.URL+"/away", http.StatusFound)
		case r.URL.Path == "/round":
			http.Redirect(w, r, "/round", http.StatusFound)
		case r.URL.Query().Get("service") == "":
			http.Redirect(w, r, r.URL.Path+"?service=one", http.StatusFound)
		case r.Header.Get("X-Plex-Token") != "secret":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			_, _ = w.Write([]byte(list))
		}
	}))
	defer server.Close()
	c := New(server.URL, "secret")

	if items, err := c.OnShelf(t.Context(), Shelf{Key: "/list"}, 10); err != nil || len(items) != 1 {
		t.Errorf("got %v, %v from a list that redirects within the server", items, err)
	}
	for _, path := range []string{"/away", "/round"} {
		var status *StatusError
		if _, err := c.OnShelf(t.Context(), Shelf{Key: path}, 10); !errors.As(err, &status) || status.Code != http.StatusFound {
			t.Errorf("%s: got %v", path, err)
		}
	}
	if err := c.put(t.Context(), "/change", nil); err == nil || puts != 1 {
		t.Errorf("sent a change %d times after a redirect, err %v", puts, err)
	}
}
