package plex

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// The requests are those that a real server took.
func TestMakesARow(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity" {
			_, _ = w.Write([]byte(`{"MediaContainer": {"machineIdentifier": "box"}}`))
			return
		}
		got = append(got, r.Method+" "+r.URL.Path+"?"+r.URL.Query().Encode())
		_, _ = w.Write([]byte(`{"MediaContainer": {"Metadata": [{"ratingKey": "77", "title": "Films for you"}]}}`))
	}))
	t.Cleanup(srv.Close)
	c, l := New(srv.URL, "secret"), Library{Key: "3", Type: Movie}
	id, err := c.CreateCollection(t.Context(), l, "Films for you", []string{"5", "6"})
	if err != nil || id != "77" {
		t.Fatalf("got %q and %v", id, err)
	}
	if err := c.Promote(t.Context(), l, id); err != nil {
		t.Fatal(err)
	}
	if err := c.PutFirst(t.Context(), l, id); err != nil {
		t.Fatal(err)
	}
	if err := c.PutAfter(t.Context(), l, "78", id); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"POST /library/collections?sectionId=3&smart=0&title=Films+for+you&type=1&uri=server%3A%2F%2Fbox%2Fcom.plexapp.plugins.library%2Flibrary%2Fmetadata%2F5%2C6",
		"POST /hubs/sections/3/manage?metadataItemId=77&promotedToOwnHome=1&promotedToRecommended=1&promotedToSharedHome=0",
		"PUT /hubs/sections/3/manage/custom.collection.3.77/move?",
		"PUT /hubs/sections/3/manage/custom.collection.3.78/move?after=custom.collection.3.77",
	}
	if !slices.Equal(got, want) {
		t.Errorf("asked for\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestACollectionWithoutAnID(t *testing.T) {
	if _, err := answer(t, `{"MediaContainer": {"machineIdentifier": "box"}}`).CreateCollection(t.Context(), Library{Key: "1"}, "x", []string{"1"}); err == nil {
		t.Error("took a reply that says nothing")
	}
	if _, err := answer(t, `{"MediaContainer": {}}`).CreateCollection(t.Context(), Library{Key: "1"}, "x", []string{"1"}); err == nil {
		t.Error("asked a server that didn't say which it is")
	}
}

func TestOnlyA404IsGone(t *testing.T) {
	for code, want := range map[int]bool{200: false, 401: false, 404: true, 500: false, 503: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{}`))
		}))
		gone, err := New(srv.URL, "secret").Gone(t.Context(), "5")
		if srv.Close(); gone != want || (err == nil) != (code == 200 || code == 404) {
			t.Errorf("%d: %v and %v", code, gone, err)
		}
	}
}

func TestAnyPlayCounts(t *testing.T) {
	for name, h := range map[string]Held{"whole": {Views: 1}, "an episode": {Viewed: 1}, "a part": {Offset: 1}, "once": {LastViewed: 1}} {
		if !h.Played() {
			t.Errorf("%s: not played", name)
		}
	}
	if (Held{}).Played() {
		t.Error("played what nobody did")
	}
	playing, err := answer(t, `{"MediaContainer": {"Metadata": [{"ratingKey": "9", "grandparentRatingKey": "7"}]}}`).Playing(t.Context())
	if err != nil || !slices.Contains(playing, "7") {
		t.Errorf("playing %v and %v", playing, err)
	}
}

func TestPutsARowFirstWhenTheOtherIsHidden(t *testing.T) {
	for code, want := range map[int]int{http.StatusNotFound: 2, http.StatusBadRequest: 2, http.StatusServiceUnavailable: 1} {
		asked := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if asked++; r.URL.Query().Has("after") {
				w.WriteHeader(code)
			}
		}))
		err := New(srv.URL, "secret").PutAfter(t.Context(), Library{Key: "3"}, "78", "77")
		if srv.Close(); asked != want || (err == nil) != (want == 2) {
			t.Errorf("%d: asked %d times, error %v", code, asked, err)
		}
	}
}
