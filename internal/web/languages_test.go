package web

import (
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/lang"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestTitleSaysItsLanguages(t *testing.T) {
	lacks := func(some bool, names ...string) (out []supervisor.Lacking) {
		for _, n := range names {
			out = append(out, supervisor.Lacking{Language: lang.Language{Name: n}, Some: some})
		}
		return out
	}
	both, read := []string{"Japanese", "English"}, []string{"English", "French", "German", "Spanish"}
	for name, c := range map[string]struct {
		speaks []supervisor.Speaks
		want   []string
		not    string
	}{
		"nothing known": {nil, nil, "audio"},
		"a film":        {[]supervisor.Speaks{{Audio: both, Subtitles: read}}, []string{`<p class="quiet">Japanese and English audio, English and 3 more subtitles</p>`}, "No English"},
		"it lacks one": {
			[]supervisor.Speaks{{Audio: both[:1], Lacks: []supervisor.Lacking{{Language: lang.Language{Name: "English", Subtitles: true}}}}},
			[]string{`<p class="quiet">Japanese audio</p>`, "No English subtitles</li>"},
			"subtitles in",
		},
		"seasons alike": {[]supervisor.Speaks{{Season: 1, Audio: both}, {Season: 2, Audio: both}}, []string{`<p class="quiet">Japanese and English audio</p>`}, "</ol><p"},
		"one season is not": {
			[]supervisor.Speaks{{Season: 1, Audio: both}, {Season: 2, Audio: both[:1], Lacks: lacks(false, "English")}},
			[]string{`</ol><p class="quiet">Japanese and English audio</p>`, `</ol><p class="quiet">Japanese audio</p>`, "No English audio in season 2</li>"},
			"",
		},
		"part of one": {
			[]supervisor.Speaks{{Season: 1, Audio: both}, {Season: 2, Lacks: lacks(true, "English")}}, []string{"No English audio in some of season 2</li>"}, "",
		},
		"several": {
			[]supervisor.Speaks{{Season: 1, Lacks: lacks(false, "English", "Japanese")}, {Season: 2, Lacks: append(lacks(false, "English"), lacks(true, "Japanese")...)}, {Season: 3}},
			[]string{"No English audio in 2 seasons</li>", "No Japanese audio in some episodes</li>"},
			"",
		},
	} {
		d := supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Signal Hill", State: supervisor.Ready}, Speaks: c.speaks}
		for n := 1; n <= 2; n++ {
			d.Seasons = append(d.Seasons, supervisor.Season{Number: n, Episodes: []supervisor.Episode{{ID: n, Number: 1, State: supervisor.Ready}}})
		}
		_, body, _ := send(t, &fakeSource{details: d}, get("/title/series/4"))
		wants(t, name, body, c.want...)
		if c.not != "" && strings.Contains(body, c.not) {
			t.Errorf("%s: has %q", name, c.not)
		}
	}
}

func TestSwapSaysWhatLanguagesChange(t *testing.T) {
	english := lang.Language{Name: "English"}
	o := aFilm()
	o.Choices[0].Parts[0].Changes = []lang.Change{{Language: english, Effect: lang.Adds}, {Language: lang.Language{Name: "Japanese"}, Effect: lang.Included}}
	o.Choices[0].Parts[0].Speaks = lang.Tracks{Audio: []string{"Japanese", "English"}}
	o.Choices[1].Parts[0].Changes = []lang.Change{{Language: english, Effect: lang.MayLose}}
	o.TurnedDown[0].Parts[0].Changes = []lang.Change{{Language: english, Effect: lang.Loses}}
	_, body, _ := send(t, &fakeSource{offered: o}, get("/swap/movie/2"))
	wants(t, "film", body, "Adds English audio</span>", "Japanese and English, 5.1 sound", "May lose English audio</span>", "Loses English audio</span>")
	if strings.Contains(body, "Japanese audio") {
		t.Error("says what stays the same")
	}

	show := aShow(true)
	for i, c := range show.Choices {
		if c.Each() {
			for n := range c.Others {
				for j := range c.Others[n] {
					show.Choices[i].Others[n][j].Changes = []lang.Change{{Language: english, Effect: lang.Without}}
				}
			}
		}
	}
	_, body, _ = send(t, &fakeSource{offered: show}, get("/swap/series/4?scope=show"))
	wants(t, "packs", body, "no English audio, ")
}

func TestBetterCopySaysWhatLanguagesChange(t *testing.T) {
	found := supervisor.BetterCopies{Looked: 1, Of: 1, Copies: []supervisor.BetterCopy{{Kind: "movie", ID: 2, Title: "The Paper Moon", Better: store.Better{
		Parts: 1, Quality: "WEBDL-1080p", HadQuality: "WEBDL-1080p", Score: 10, HadScore: 50,
		Languages: []lang.Change{{Language: lang.Language{Name: "English"}, Effect: lang.Adds}},
	}}}}
	_, body, _ := send(t, &fakeSource{better: &found}, get("/better"))
	wants(t, "the page", body, "Adds English audio</span>")
	if strings.Contains(body, "Better version</p>") {
		t.Error("says that the rules prefer it")
	}
}
