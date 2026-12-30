package plex

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
)

func TestWatched(t *testing.T) {
	answers := map[string]string{
		"/library/metadata/show/userState":    `{"MediaContainer":{"UserState":{"ratingKey":"show","type":"show","viewedLeafCount":3}}}`,
		"/library/metadata/film/userState":    `{"MediaContainer":{"UserState":[{"viewCount":2,"lastViewedAt":77}]}}`,
		"/library/metadata/none/userState":    `{"MediaContainer":{"UserState":[]}}`,
		"/library/metadata/show/children":     `{"MediaContainer":{"Metadata":[{"ratingKey":"specials","index":0},{"ratingKey":"one","index":1}]}}`,
		"/library/metadata/specials/children": `{"MediaContainer":{"Metadata":[{"ratingKey":"s","index":3}]}}`,
		"/library/metadata/one/children":      `{"MediaContainer":{"Metadata":[{"ratingKey":"a","index":1,"viewCount":1,"lastViewedAt":5},{"ratingKey":"b","index":2}]}}`,
		"/library/metadata/held/allLeaves":    `{"MediaContainer":{"Metadata":[{"ratingKey":"9","parentIndex":2,"index":4,"viewCount":1,"lastViewedAt":6}]}}`,
		"/library/metadata/broke/userState":   `{"MediaContainer":{"UserState":"?"}}`,
	}
	var marks []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch q := r.URL.Query(); {
		case q.Has("identifier"):
			marks = append(marks, r.URL.Path+" "+q.Get("key"))
			if q.Get("key") == "refused" {
				w.WriteHeader(http.StatusUnauthorized)
			}
		case answers[r.URL.Path] == "":
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = fmt.Fprint(w, answers[r.URL.Path])
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "token")
	for id, want := range map[string]Viewed{"show": {Episodes: 3}, "film": {Views: 2, LastViewed: 77}, "none": {}, "unknown": {}} {
		if got, err := c.Viewed(t.Context(), id); err != nil || got != want {
			t.Errorf("%s: %+v, %v", id, got, err)
		}
	}
	if _, err := c.Viewed(t.Context(), "broke"); err == nil {
		t.Error("read what isn't an answer")
	}
	got, err := c.ViewedEpisodes(t.Context(), "show")
	if want := []Episode{{RatingKey: "s", Number: 3}, {RatingKey: "a", Season: 1, Number: 1, Views: 1, LastViewed: 5}, {RatingKey: "b", Season: 1, Number: 2}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := c.ViewedEpisodes(t.Context(), "unknown"); err == nil {
		t.Error("no error for a show that it can't read")
	}
	got, err = c.HeldEpisodes(t.Context(), "held")
	if want := []Episode{{RatingKey: "9", Season: 2, Number: 4, Views: 1, LastViewed: 6}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	for _, watched := range []bool{true, false} {
		if err := c.MarkHeld(t.Context(), "9", watched); err != nil {
			t.Error(err)
		}
		if err := c.MarkViewed(t.Context(), "a", watched); err != nil {
			t.Error(err)
		}
	}
	if err := c.MarkHeld(t.Context(), "refused", true); err == nil {
		t.Error("no error for a mark that was refused")
	}
	if want := []string{"/:/scrobble 9", "/actions/scrobble a", "/:/unscrobble 9", "/actions/unscrobble a", "/:/scrobble refused"}; !slices.Equal(marks, want) {
		t.Errorf("marked %v", marks)
	}
}
