package lang

import (
	"fmt"
	"testing"
)

func TestNamesALanguage(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"eng": "English", "JPN": "Japanese", "ger": "German", "deu": "German", "Portuguese (Brazil)": "Portuguese", "pt-BR": "Portuguese",
		"Flemish": "Dutch", " english ": "English", "und": "", "": "", "Klingon": "", "Original": "",
	} {
		if got := Name(text); got != want {
			t.Errorf("%q is %q, want %q", text, got, want)
		}
	}
	seen := map[string]string{}
	for name, codes := range known {
		for _, c := range codes {
			if seen[c] != "" {
				t.Errorf("%s is both %s and %s", c, seen[c], name)
			}
			seen[c] = name
		}
	}
}

func TestListsCodes(t *testing.T) {
	t.Parallel()
	for codes, want := range map[string]string{
		"jpn/eng/jpn": "[Japanese English] true", "eng / fre": "[English French] true", "und": "[] false", "eng/und": "[English] false", "": "[] true",
	} {
		if got, all := Listed(codes); fmt.Sprint(got, all) != want {
			t.Errorf("%q: %v %v, want %s", codes, got, all, want)
		}
	}
}

func TestReadsNames(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		title    string
		app      []string
		original string
		want     Tracks
	}{
		{"Signal Hill S01 1080p WEB-DL", []string{"Japanese"}, "Japanese", Tracks{}}, // only the app's guess
		{"Signal Hill S01 ITALIAN 1080p", []string{"Italian"}, "English", Tracks{Audio: []string{"Italian"}, AllAudio: true}},
		{"Signal Hill S01 iTA ENG 1080p", []string{"Italian", "English"}, "English", Tracks{Audio: []string{"Italian", "English"}, AllAudio: true}},
		{"Signal Hill S01 German DL 1080p", []string{"German", "Original"}, "Korean", Tracks{Audio: []string{"German", "Korean"}, AllAudio: true}},
		{"Signal Hill S01 MULTi 1080p", []string{"French", "Unknown"}, "English", Tracks{Audio: []string{"French"}, Several: true}},
		{"Signal Hill S01 Dual-Audio 1080p", []string{"Japanese"}, "Japanese", Tracks{Audio: []string{"Japanese", "English"}, Several: true}},
		{"Signal Hill S01 Dual Audio", nil, "", Tracks{Several: true}},
		{"Signal Hill S01 Eng Subs", []string{"Korean"}, "Korean", Tracks{Subtitles: []string{"English"}}},
		{"The Subtle Knife 1080p", []string{"English"}, "English", Tracks{}},
	} {
		if got := Named(c.title, c.app, c.original); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %+v, want %+v", c.title, got, c.want)
		}
	}
}

func TestComparesLanguages(t *testing.T) {
	t.Parallel()
	w := Of([]string{"original", "English"}, []string{"English"}, "Japanese")
	both := Tracks{Audio: []string{"Japanese", "English"}, Subtitles: []string{"English"}, AllAudio: true, AllSubtitles: true}
	japanese := Tracks{Audio: []string{"Japanese"}, AllAudio: true, AllSubtitles: true}
	italian := Tracks{Audio: []string{"Italian"}, AllAudio: true}
	for name, c := range map[string]struct {
		release Tracks
		files   []Tracks
		want    string
	}{
		"nothing known":        {Tracks{}, []Tracks{{}}, "[]"},
		"a plain name":         {Tracks{}, []Tracks{both}, "[{{English false} may lose}]"},
		"several, not which":   {Tracks{Several: true}, []Tracks{both}, "[]"},
		"another language":     {italian, []Tracks{both}, "[{{Japanese false} loses} {{English false} loses}]"},
		"yours isn't known":    {italian, []Tracks{{}}, "[{{Japanese false} without} {{English false} without}]"},
		"what was missing":     {both, []Tracks{japanese}, "[{{Japanese false} included} {{English false} adds} {{English true} adds}]"},
		"missing in one of it": {both, []Tracks{both, japanese}, "[{{Japanese false} included} {{English false} adds} {{English true} adds}]"},
	} {
		if got := fmt.Sprint(w.Compare(c.release, c.files)); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	if got := fmt.Sprint(w.Lacks(japanese)); got != "[{English false} {English true}]" {
		t.Errorf("lacks %s", got)
	}
	// The original of an English title is asked for only once.
	if w := Of([]string{"original", "English"}, nil, "English"); len(w.Audio) != 1 || !w.Any() || Of([]string{"original"}, nil, "").Any() {
		t.Errorf("wants %+v", w)
	}
}
