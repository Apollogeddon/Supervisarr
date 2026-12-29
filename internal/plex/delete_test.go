package plex

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestDeletesVersions(t *testing.T) {
	t.Parallel()
	var asked []string
	status, playing := http.StatusOK, "9"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			asked = append(asked, r.URL.Path)
			w.WriteHeader(status)
			return
		}
		if r.URL.Path == "/status/sessions" {
			_, _ = w.Write([]byte(`{"MediaContainer": {"Metadata": [{"ratingKey": "` + playing + `"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"MediaContainer": {"Metadata": [
			{"ratingKey": "1", "Media": [{"id": 10, "Part": [{"file": "/a"}]}]},
			{"ratingKey": "2", "Media": [{"id": 20, "Part": [{"file": "/b"}]}, {"id": 21, "Part": [{"file": "/kept"}]}]},
			{"ratingKey": "3", "Media": [{"id": 30, "Part": [{"file": "/a"}, {"file": "/kept"}]}]},
			{"ratingKey": "4", "Media": [{"id": 40}]},
			{"Media": [{"id": 50, "Part": [{"file": "/a"}]}]}]}}`))
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL, "token")
	got, err := c.Copies(t.Context(), Library{Key: "3", Type: Movie}, map[string]bool{"/a": true, "/b": true})
	if err != nil || len(got) != 2 {
		t.Fatalf("found %v, %v", got, err)
	}
	for key, want := range map[string]bool{"9": false, "2": true} {
		playing = key
		if is, err := c.Playing(t.Context(), got); err != nil || is != want {
			t.Errorf("%s plays: %t, %v", key, is, err)
		}
	}
	for _, v := range got {
		if err := c.Delete(t.Context(), v); err != nil {
			t.Error(err)
		}
	}
	// The other version of the second stays.
	if want := []string{"/library/metadata/1", "/library/metadata/2/media/20"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("deleted %q, want %q", asked, want)
	}
	status = http.StatusForbidden
	if err := c.Delete(t.Context(), got[0]); err == nil {
		t.Error("no error when it isn't allowed")
	}
}
