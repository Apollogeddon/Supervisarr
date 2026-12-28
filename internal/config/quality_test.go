package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const base = "plex: { token: t }\nradarr: { url: \"http://radarr:7878\", api_key: k }\nquality:\n"

func loadText(t *testing.T, text string) (Config, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(file)
}

func TestQuality(t *testing.T) {
	c, err := loadText(t, base+`
  manage: on
  upgrades: false
  stop_at: 150
  wait: 6h
  radarr:
    profiles:
      - name: Best
        equal: [WEBRip-1080p, WEBDL-1080p]
        better: Bluray-1080p
    sizes:
      Bluray-1080p: { min: 1, preferred: 30, max: 200 }
      WEBDL-1080p: { min: 2 }
  formats:
    - name: Good
      score: 200
      title: '\bGOOD\b(?!-BAD)'
      not_title: ['(?<!x)WORSE', '^(?=.*a)b']
`)
	if err != nil {
		t.Fatal(err)
	}
	q := c.Quality
	if q.Manage != ManageOn || q.Upgrades == nil || *q.Upgrades || q.Least != nil || *q.Wait != 6*time.Hour || len(q.Formats[0].NotTitle) != 2 || q.Radarr.Profiles[0].Better[0] != "Bluray-1080p" {
		t.Errorf("%+v", q)
	}
	if c, err := loadText(t, base+"  stop_at: 1\n"); err != nil || c.Quality.Manage == ManageOn {
		t.Errorf("managed without being asked: %q, %v", c.Quality.Manage, err)
	}
}

func TestQualityMistakes(t *testing.T) {
	for want, text := range map[string]string{
		"not off, preview or on":         "manage: maybe",
		"stop_at is under least":         "{ stop_at: 1, least: 2 }",
		"wait must be in whole minutes":  "wait: 90s",
		"stream_wait must be":            "stream_wait: -1h",
		"number 1 has no name":           "formats: [{ score: 1, title: a }]",
		"two called":                     "formats: [{ name: A, title: a }, { name: a, title: b }]",
		"has no rules":                   "formats: [{ name: A }]",
		"can't be read":                  "formats: [{ name: A, title: '(a' }]",
		"one title with not_title":       "formats: [{ name: A, title: [a, b], not_title: c }]",
		"one group with not_group":       "formats: [{ name: A, group: [a, b], not_group: c }]",
		"one language with not_language": "formats: [{ name: A, languages: [English, Korean], not_languages: Original }]",
		"sonarr needs sonarr.url":        "sonarr: { profiles: [{ name: A, equal: B }] }",
		"takes nothing":                  "radarr: { profiles: [{ name: A, leave: B }] }",
		"has b twice":                    "radarr: { profiles: [{ name: A, equal: B, leave: b }] }",
		"aren't in order":                "radarr: { sizes: { B: { min: 5, preferred: 3 } } }",
	} {
		if _, err := loadText(t, base+"  "+text+"\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", text, err)
		}
	}
}
