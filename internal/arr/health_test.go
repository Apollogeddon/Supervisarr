package arr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestSwitchedOff(t *testing.T) {
	indexers := []Indexer{
		{Name: "One", Interactive: true}, {Name: "One, two", Interactive: true}, {Name: "One, two and more", RSS: true}, {Name: "Off by hand"},
	}
	for _, tt := range []struct {
		m    Message
		want []string
		ok   bool
	}{
		{Message{"IndexerStatusCheck", "warning", "Indexers unavailable due to failures: One"}, []string{"One"}, true},
		{Message{"IndexerStatusCheck", "warning", "Indexers unavailable due to failures: One, two"}, []string{"One, two"}, true},
		{Message{"IndexerStatusCheck", "warning", "Indexers unavailable due to failures: One, two, One"}, []string{"One, two", "One"}, true},
		{Message{"IndexerLongTermStatusCheck", "warning", "Indexers unavailable due to failures for more than 6 hours: One, two and more, One"}, []string{"One, two and more", "One"}, true},
		// The app can be set to another language.
		{Message{"IndexerStatusCheck", "warning", "由于故障而不可用的索引器：One, two"}, []string{"One, two"}, true},
		{Message{"IndexerStatusCheck", "error", "All indexers are unavailable due to failures"}, []string{"One", "One, two", "One, two and more"}, true},
		{Message{"IndexerStatusCheck", "warning", "Indexers unavailable due to failures: Renamed"}, nil, false},
		{Message{"UpdateCheck", "error", "New update is available: One"}, nil, false},
	} {
		got, ok := tt.m.SwitchedOff(indexers)
		if ok != tt.ok || ok && !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, %v", tt.m.Text, got, ok)
		}
	}
}

func TestIndexerAddress(t *testing.T) {
	var i Indexer
	in := `{"name": "One", "enableInteractiveSearch": true, "supportsSearch": true, "fields": [{"name": "apiPath", "value": "/api"}, {"name": "categories", "value": [1]}, {"name": "baseUrl", "value": "http://x/1/"}, {"name": "apiKey"}]}`
	if err := json.Unmarshal([]byte(in), &i); err != nil || i.Address != "http://x/1/api" || i.Name != "One" || !i.CanSearch() {
		t.Errorf("%+v, %v", i, err)
	}
}

func TestRefusals(t *testing.T) {
	record := func(id int, hash, state, health string) string {
		return `{"id": ` + string(rune('0'+id)) + `, "seriesId": 3, "downloadId": "` + hash + `", "trackedDownloadState": "` + state + `", "trackedDownloadStatus": "` + health + `", "statusMessages": [{"title": "a.mkv", "messages": ["Sample"]}, {"title": "b.mkv", "messages": ["Sample", "No audio"]}]}`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/v3/queue" || q.Get("includeUnknownMovieItems") != "true" || q.Get("includeUnknownSeriesItems") != "true" {
			t.Errorf("asked for %s", r.URL)
		}
		page := record(1, "A", "importPending", "warning") + "," + record(2, "A", "importPending", "warning") + "," + record(3, "B", "importPending", "ok")
		if q.Get("page") == "2" {
			page = record(4, "C", "downloading", "warning") + "," + record(5, "", "importBlocked", "error")
		}
		_, _ = w.Write([]byte(`{"totalRecords": 5, "records": [` + page + `]}`))
	}))
	defer srv.Close()
	got, err := NewSonarr(srv.URL, "key").Refusals(t.Context())
	if err != nil || len(got) != 2 || got[0].Hash != "A" || got[1].Hash != "5" {
		t.Fatalf("%+v, %v", got, err)
	}
	if why := got[0].Reasons(); !slices.Equal(why, []string{"Sample", "No audio"}) {
		t.Errorf("reasons: %q", why)
	}
}
