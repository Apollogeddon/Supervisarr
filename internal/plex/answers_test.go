package plex

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A title that isn't on the watchlist is removed, so an answer without one mustn't pass for an empty one.
func TestAnAnswerWithoutAWatchlistIsAnError(t *testing.T) {
	for body, fine := range map[string]bool{
		`{}`:                                   false,
		`{"MediaContainer": {}}`:               false,
		`{"MediaContainer": null}`:             false,
		`{"error": "try again later"}`:         false,
		`null`:                                 false,
		`{"MediaContainer": {"size": 0}}`:      true,
		`{"MediaContainer": {"totalSize": 0}}`: true,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
		items, err := New(srv.URL, "token").Watchlist(t.Context())
		srv.Close()
		if len(items) > 0 || (err == nil) != fine {
			t.Errorf("%s: %v, %v", body, items, err)
		}
	}
}
