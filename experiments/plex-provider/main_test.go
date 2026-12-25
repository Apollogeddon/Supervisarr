package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProvider(t *testing.T) {
	var log bytes.Buffer
	srv := httptest.NewServer(logged(slog.New(slog.NewTextHandler(&log, nil)), handler()))
	defer srv.Close()
	for path, want := range map[string]string{
		"/": `"type":"promoted"`, "/hubs/promoted?count=5&X-Plex-Token=hush": "The Matrix", "/hubs/for-you": "Parasite",
		"/library/metadata/603": "The Matrix", "/poster/603.png": "PNG",
	} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.Header.Set("X-Plex-Token", "hush")
		req.Header.Set("X-Plex-Product", "Plex Web")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.Contains(b.String(), want) || want != "PNG" && !json.Valid(b.Bytes()) {
			t.Errorf("%s: %d %s", path, res.StatusCode, b.String())
		}
	}
	if s := log.String(); strings.Contains(s, "hush") || !strings.Contains(s, "count=5") || !strings.Contains(s, "Plex Web") {
		t.Errorf("logged %s", s)
	}
}
