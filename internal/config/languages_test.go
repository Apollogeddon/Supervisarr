package config

import "testing"

func TestReadsLanguages(t *testing.T) {
	const ok = "plex: {token: p}\nradarr: {url: http://r, api_key: k}\n"
	c, err := load(t, ok)
	if err != nil || c.Languages.Of("Japanese").Any() {
		t.Errorf("without any: %+v, %v", c.Languages, err)
	}
	c, err = load(t, ok+"languages: {audio: [Original, english], subtitles: English}\n")
	if w := c.Languages.Of("Japanese"); err != nil || len(w.Audio) != 2 || w.Audio[0] != "Japanese" || w.Audio[1] != "English" || len(w.Subtitles) != 1 {
		t.Errorf("wants %+v, %v", w, err)
	}
}
