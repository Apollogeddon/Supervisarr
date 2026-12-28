package web

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/lang"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// fewLanguages is how many are named before the rest are only counted.
const fewLanguages = 2

func someOf(names []string) string {
	if len(names) > fewLanguages {
		return names[0] + " and " + strconv.Itoa(len(names)-1) + " more"
	}
	return and(names)
}

// spoken puts the languages of a copy in words, or "" when none are known.
func spoken(audio, subtitles []string) string {
	var out []string
	if len(audio) > 0 {
		out = append(out, someOf(audio)+" audio")
	}
	if len(subtitles) > 0 {
		out = append(out, someOf(subtitles)+" subtitles")
	}
	return strings.Join(out, ", ")
}

func languageName(l lang.Language) string {
	if l.Subtitles {
		return l.Name + " subtitles"
	}
	return l.Name + " audio"
}

// speaks says once what every season has, or beside each season where they differ, and marks what is lacking.
func (p *titlePage) speaks(d supervisor.Details) {
	says := map[int]string{}
	same := true
	for _, s := range d.Speaks {
		says[s.Season] = spoken(s.Audio, s.Subtitles)
		same = same && says[s.Season] == says[d.Speaks[0].Season]
	}
	if same && len(d.Speaks) > 0 {
		p.Speaks = says[d.Speaks[0].Season]
	} else {
		for i, s := range p.Seasons {
			p.Seasons[i].Speaks = says[s.Number]
		}
	}
	p.Badges = append(p.Badges, lacking(d.Speaks)...)
}

// lacking is a badge for each language that is wanted and isn't everywhere.
func lacking(all []supervisor.Speaks) (out []badge) {
	var order []lang.Language
	in := map[lang.Language][]string{}
	some := map[lang.Language]bool{}
	for _, s := range all {
		for _, l := range s.Lacks {
			if in[l.Language] == nil {
				order = append(order, l.Language)
			}
			where := fmt.Sprintf("season %d", s.Season)
			if l.Some {
				where = fmt.Sprintf("some of season %d", s.Season)
			}
			in[l.Language], some[l.Language] = append(in[l.Language], where), some[l.Language] || l.Some
		}
	}
	for _, l := range order {
		name := "No " + languageName(l)
		switch where := in[l]; {
		case len(where) == len(all) && !some[l]:
		case len(where) == 1:
			name += " in " + where[0]
		case some[l]:
			name += " in some episodes"
		default:
			name += " in " + strconv.Itoa(len(where)) + " seasons"
		}
		out = append(out, badge{"triangle-alert", name, "warn"})
	}
	return out
}

// languageMarks is what a copy changes about the languages that are wanted.
func languageMarks(all []lang.Change) (out []mark) {
	for _, c := range all {
		name := languageName(c.Language)
		var m mark
		switch c.Effect {
		case lang.Adds:
			m = mark{Icon: "arrow-up", Name: "Adds " + name, How: "better"}
		case lang.Loses:
			m = mark{Icon: "arrow-down", Name: "Loses " + name, How: "worse"}
		case lang.Without:
			m = mark{Icon: "arrow-down", Name: "No " + name, How: "worse"}
		case lang.MayLose:
			m = mark{Icon: "arrow-down", Name: "May lose " + name, How: "worse"}
		default:
			continue
		}
		m.Whole = true
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// worseLanguages is what to know of a pack before picking it for its season, or "".
func worseLanguages(c supervisor.Copy) string {
	var out []string
	for _, m := range languageMarks(c.Changes) {
		if m.How == "worse" {
			out = append(out, strings.ToLower(m.Name[:1])+m.Name[1:])
		}
	}
	return strings.Join(out, ", ")
}

// languagesOf is what a release says about its languages, or what its app makes of it when that's nothing.
func languagesOf(c supervisor.Copy) string {
	if s := spoken(c.Speaks.Audio, nil); s != "" {
		return strings.TrimSuffix(s, " audio")
	}
	return languages(c.Languages)
}
