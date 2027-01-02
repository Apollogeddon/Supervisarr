package supervisor

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/lang"
)

// spoken makes a title Japanese, and has its user want that and English.
func (l *living) spoken(codes ...string) {
	l.cfg.Languages = config.Languages{Audio: config.Values{"original", "English"}, Subtitles: config.Values{"English"}}
	l.titles[0]["originalLanguage"] = obj{"name": "Japanese"}
	for i, c := range codes {
		if c != "" {
			l.files[i]["mediaInfo"] = obj{"audioLanguages": c, "audioStreamCount": 1 + strings.Count(c, "/"), "subtitles": "eng"}
		}
	}
}

func inLanguages(names ...string) (out []obj) {
	for _, n := range names {
		out = append(out, obj{"name": n})
	}
	return out
}

func TestSaysWhichLanguagesASeasonHas(t *testing.T) {
	t.Parallel()
	l := newCompared(t, false)
	l.scored(3, 0, 0, 0, 0)
	for i, f := range l.files {
		f["seasonNumber"] = 1 + i/2
	}
	l.titles[0]["statistics"] = obj{"episodeFileCount": 4}
	l.spoken("jpn/eng", "eng/jpn/ger", "jpn", "")
	read := func() string {
		t.Helper()
		d, err := l.Kept(t.Context(), kindShow, 1)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(d.Speaks)
	}
	// The last episode is one that Sonarr didn't open, so nothing is said of all of season 2.
	if got, want := read(), "[{1 [Japanese English] [English] []} {2 [] [] [{{English false} true}]}]"; got != want {
		t.Errorf("speaks %s, want %s", got, want)
	}
	l.cfg.Languages = config.Languages{}
	if got := read(); got != "[]" {
		t.Errorf("speaks %s when nothing is wanted", got)
	}
}

func TestSaysWhichEpisodesLackALanguage(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		codes []string
		want  string
	}{
		"two of them":  {[]string{"jpn/eng", "jpn", "jpn/eng", "jpn"}, "[] [{English false}] [] [{English false}]"},
		"a season":     {[]string{"jpn/eng", "jpn/eng", "jpn", "jpn"}, "[] [] [{English false}] [{English false}]"},
		"all of them":  {[]string{"jpn", "jpn", "jpn", "jpn"}, "[] [] [] []"},
		"nobody knows": {[]string{"jpn", "jpn", "jpn", ""}, "[{English false}] [{English false}] [{English false}] []"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newCompared(t, false)
			l.holds(nil, nil, nil, nil)
			l.spoken(c.codes...)
			d, err := l.Kept(t.Context(), kindShow, 1)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range d.Seasons {
				for _, e := range s.Episodes {
					got = append(got, fmt.Sprint(e.Lacks))
				}
			}
			if strings.Join(got, " ") != c.want {
				t.Errorf("says %s, want %s", got, c.want)
			}
		})
	}
}

func TestPrefersWantedLanguages(t *testing.T) {
	t.Parallel()
	named := func(name string, weight, score int, languages ...string) obj {
		return with(release(name, 50), obj{"qualityWeight": weight, "customFormatScore": score, "languages": inLanguages(languages...), "infoHash": name})
	}
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.single = map[string][]obj{"movie": {
		named("sharp ITALIAN", 400, 0, "Italian"), named("sharp", 300, 0, "Japanese"), named("points", 200, 90, "Japanese"), named("both", 200, 0, "Japanese", "English"),
	}}
	order := func() (out []string) {
		t.Helper()
		for _, c := range offered(t, l.Supervisor, kindFilm, "", 0).Choices {
			out = append(out, c.Parts[0].Title)
		}
		return out
	}
	equal(t, "without languages", order(), []string{"sharp ITALIAN", "sharp", "points", "both"})
	l.spoken()
	l.files = []obj{{"id": 101, "size": 5, "quality": obj{"quality": obj{"id": 3}}, "mediaInfo": obj{"audioLanguages": "jpn/eng"}}}
	// The quality still goes before a language, except for a copy that has none that is wanted.
	equal(t, "with languages", order(), []string{"sharp", "both", "points", "sharp ITALIAN"})

	// What it swaps to by itself goes by the rules alone.
	p, _, err := l.picker(t.Context(), kindFilm, 1, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok, _, err := l.huntNow(t.Context(), &p); err != nil || !ok || c.Parts[0].Title != "sharp ITALIAN" {
		t.Errorf("chose %+v, %v, %v", c.Parts, ok, err)
	}
	// The one that the page shows can be picked.
	o := offered(t, l.Supervisor, kindFilm, "", 0)
	if got := fmt.Sprint(o.Choices[3].Changes()); got != "[{{Japanese false} loses} {{English false} loses}]" {
		t.Errorf("changes %s", got)
	}
	if err := l.Swap(t.Context(), kindFilm, 1, Picked{Choice: o.Choices[3].ID}); err != nil {
		t.Error(err)
	}
}

func TestListsACopyForItsLanguage(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		has       string
		languages []string
		weight    int
		found     bool
		want      string
	}{
		"English was missing":     {"jpn", []string{"Japanese", "English"}, 200, true, "[{{Japanese false} included} {{English false} adds}]"},
		"but it's less sharp":     {"jpn", []string{"Japanese", "English"}, 0, false, "[]"},
		"it doesn't say":          {"jpn", []string{"Japanese"}, 200, false, "[]"},
		"nobody knows what it is": {"", []string{"Japanese", "English"}, 200, false, "[]"},
		"Japanese would go":       {"jpn", []string{"English"}, 200, false, "[]"},
		"nothing was missing":     {"jpn/eng", []string{"Japanese", "English"}, 200, false, "[]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newCompared(t, true)
			l.scored(3, 50)
			l.spoken(c.has)
			l.single = map[string][]obj{"movie": {with(release("new", 50), obj{"qualityWeight": c.weight, "customFormatScore": 10, "languages": inLanguages(c.languages...), "size": 30})}}
			got := l.looks(t, 1)
			if (len(got.Copies) == 1) != c.found {
				t.Fatalf("got %+v", got)
			}
			if c.found && fmt.Sprint(got.Copies[0].Languages) != c.want {
				t.Errorf("changes %v, want %s", got.Copies[0].Languages, c.want)
			}
			if len(l.grabs)+len(l.writes) != 0 {
				t.Errorf("did something: %v, %v", l.grabs, l.writes)
			}
		})
	}
}

func TestPrefersOnlyAmongEquals(t *testing.T) {
	t.Parallel()
	have := ofSeasons("a:web", "a:web")
	have.Language.Name = "Japanese"
	for i := range have.have {
		have.have[i].speaks = lang.Tracks{Audio: []string{"Japanese"}, AllAudio: true}
	}
	speaking := func(c Copy, languages string) Copy {
		c.Languages = []byte(languages)
		return c
	}
	const both, italian = `[{"name":"Japanese"},{"name":"English"}]`, `[{"name":"Italian"}]`
	few := speaking(rel("few", disc, eps(1, 2)...), both)
	few.Seeders = 1
	p := pick(have, ScopeShow, 101,
		speaking(rel("italian", disc, eps(1, 2)...), italian), rel("plain", web, eps(1, 2)...), few,
		speaking(rel("s1", web, eps(1)...), both), speaking(rel("s2", web, eps(2)...), both), rel("other2", disc, eps(2)...))
	p.wanted = lang.Of([]string{"original", "English"}, nil, "Japanese")
	good, _ := p.choices()
	equal(t, "choices", listed(good), []string{
		"s1[101 102] + other2[201 202]", "plain[101 102 201 202]", "italian[101 102 201 202]", "few[101 102 201 202]",
	})
}

func TestLeavesLanguagesOutWhenTheAppIsDown(t *testing.T) {
	t.Parallel()
	l := newCompared(t, true)
	l.cfg.Languages = config.Languages{Audio: config.Values{"English"}}
	l.Supervisor.radarr = arr.NewRadarr("http://127.0.0.1:1", "k")
	if got := l.speaks(t.Context(), kindFilm, 1, arr.Details{}); got != nil {
		t.Errorf("speaks %+v", got)
	}
}
