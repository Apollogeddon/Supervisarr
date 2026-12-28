package arr

import (
	"net/http"
	"testing"
)

func TestRemovingKeepsFiles(t *testing.T) {
	var got string
	r := server(t, func(_ http.ResponseWriter, r *http.Request) { got = r.URL.Query().Get("deleteFiles") })
	s := NewSonarr(r.base, key)
	for app, remove := range map[string]func() error{
		"Radarr": func() error { return r.RemoveMovie(t.Context(), 1) },
		"Sonarr": func() error { return s.RemoveSeries(t.Context(), 1) },
	} {
		if err := remove(); err != nil || got != "false" {
			t.Errorf("%s: got %s and %v", app, got, err)
		}
		got = ""
	}
}

func TestDeletingDoesntKeepATitleOut(t *testing.T) {
	var got string
	r := server(t, func(_ http.ResponseWriter, r *http.Request) { got = r.Method + " " + r.URL.RequestURI() })
	s := NewSonarr(r.base, key)
	for want, remove := range map[string]func() error{
		"movie":  func() error { return r.DeleteMovie(t.Context(), 1) },
		"series": func() error { return s.DeleteSeries(t.Context(), 1) },
	} {
		if err := remove(); err != nil || got != "DELETE /api/v3/"+want+"/1?addImportListExclusion=false&deleteFiles=true" {
			t.Errorf("%s: got %s and %v", want, got, err)
		}
	}
}
