package supervisor

import (
	"cmp"
	"context"
	"slices"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/lang"
)

// The languages of what there is of a title, and of what it can be swapped to. They only change what the
// user is shown: nothing is searched for, swapped or turned down by itself for them.

// Speaks is the languages of one season, or of a film with season 0.
type Speaks struct {
	Season int
	// Audio and Subtitles are in every file. They're empty unless that is known of all of them.
	Audio, Subtitles []string
	Lacks            []Lacking
}

// Lacking is a language that is wanted and isn't there.
type Lacking struct {
	lang.Language
	Some bool // it's only missing from some episodes
}

// speaks returns the languages of a title's files, for as far as its app knows them.
func (s *Supervisor) speaks(ctx context.Context, kind string, id int, d arr.Details) []Speaks {
	wanted := s.cfg.Languages.Of(d.Language.Name)
	if !wanted.Any() {
		return nil
	}
	files, err := s.filesOf(ctx, kind, id)
	if err != nil { // the rest of the page doesn't depend on it
		s.log.Warn("could not read the languages of a title", "title", d.Title, "err", err)
		return nil
	}
	out := speaksIn(wanted, kind, files, d)
	s.mu.Lock()
	defer s.mu.Unlock()
	known := s.looked[titleKey{kind, id}]
	known.speaks = out
	s.looked[titleKey{kind, id}] = known
	return out
}

// addLacks says which episodes lack a language. When every one does, that is said of the show alone.
func (s *Supervisor) addLacks(d *Details, files []arr.HeldFile) {
	wanted := s.cfg.Languages.Of(d.About.Language.Name)
	if !wanted.Any() {
		return
	}
	lacks := map[int][]lang.Language{}
	for _, f := range files {
		lacks[f.ID] = wanted.Lacks(f.Speaks(d.About.Language.Name))
	}
	there, without := 0, map[lang.Language]int{}
	for _, one := range d.Seasons {
		for _, e := range one.Episodes {
			if e.File != 0 {
				there++
			}
			for _, l := range lacks[e.File] {
				without[l]++
			}
		}
	}
	for i := range d.Seasons {
		for j := range d.Seasons[i].Episodes {
			e := &d.Seasons[i].Episodes[j]
			for _, l := range lacks[e.File] {
				if without[l] < there {
					e.Lacks = append(e.Lacks, l)
				}
			}
		}
	}
}

func speaksIn(wanted lang.Wanted, kind string, files []arr.HeldFile, d arr.Details) []Speaks {
	if !wanted.Any() {
		return nil
	}
	seasons := map[int][]lang.Tracks{}
	for _, f := range files {
		if kind == kindFilm || f.Season > 0 {
			seasons[f.Season] = append(seasons[f.Season], f.Speaks(d.Language.Name))
		}
	}
	var out []Speaks
	for n, tracks := range seasons {
		out = append(out, speaksOf(wanted, n, tracks))
	}
	slices.SortFunc(out, func(a, b Speaks) int { return cmp.Compare(a.Season, b.Season) })
	return out
}

// lackingNow returns the languages of a title that were read earlier, for the lists, which have too many to read them for.
func (s *Supervisor) lackingNow(kind string, id int) []Speaks {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.looked[titleKey{kind, id}].speaks
}

func speaksOf(wanted lang.Wanted, season int, files []lang.Tracks) Speaks {
	out := Speaks{Season: season}
	lacks := map[lang.Language]int{}
	heard, read := true, true
	for i, t := range files {
		heard, read = heard && t.AllAudio, read && t.AllSubtitles
		for _, l := range wanted.Lacks(t) {
			if lacks[l]++; lacks[l] == 1 {
				out.Lacks = append(out.Lacks, Lacking{Language: l})
			}
		}
		if i == 0 {
			out.Audio, out.Subtitles = slices.Clone(t.Audio), slices.Clone(t.Subtitles)
			continue
		}
		out.Audio = slices.DeleteFunc(out.Audio, func(l string) bool { return !slices.Contains(t.Audio, l) })
		out.Subtitles = slices.DeleteFunc(out.Subtitles, func(l string) bool { return !slices.Contains(t.Subtitles, l) })
	}
	if !heard {
		out.Audio = nil
	}
	if !read {
		out.Subtitles = nil
	}
	for i, l := range out.Lacks {
		out.Lacks[i].Some = lacks[l.Language] < len(files)
	}
	first := func(l string, in []string) int { return rankOf(slices.Contains(in, l)) }
	slices.SortStableFunc(out.Audio, func(a, b string) int { return first(a, wanted.Audio) - first(b, wanted.Audio) })
	slices.SortStableFunc(out.Subtitles, func(a, b string) int { return first(a, wanted.Subtitles) - first(b, wanted.Subtitles) })
	return out
}

// speak notes what each of these copies changes about the languages, and puts those first that suit the user
// among as good ones, and last those that lack what is wanted.
func (p picker) speak(all []Copy) {
	if !p.wanted.Any() {
		return
	}
	for i := range all {
		c := &all[i]
		var files []lang.Tracks
		for _, r := range c.Replaces {
			if h, ok := p.of(r.ID); ok {
				files = append(files, h.speaks)
			}
		}
		c.Speaks = c.Release.Speaks(p.Language.Name)
		c.Changes = p.wanted.Compare(c.Speaks, files)
	}
	prefer(all, p.min, func(c Copy) (arr.Release, []lang.Change) { return c.Release, c.Changes })
}

// Changes is what a choice changes about the languages, in any of its parts.
func (c Choice) Changes() (out []lang.Change) {
	for _, p := range c.Parts {
		for _, l := range p.Changes {
			if !slices.Contains(out, l) {
				out = append(out, l)
			}
		}
	}
	return out
}

func prefer[T any](all []T, minSeeders int, of func(T) (arr.Release, []lang.Change)) {
	lacks := func(c T) int {
		_, l := of(c)
		return rankOf(!lang.Has(l, lang.Loses, lang.Without))
	}
	enough := func(a, b T) bool {
		x, _ := of(a)
		y, _ := of(b)
		return (x.Seeders < minSeeders) == (y.Seeders < minSeeders)
	}
	inRuns(all, enough, func(a, b T) int { return lacks(a) - lacks(b) })
	inRuns(all, func(a, b T) bool {
		x, _ := of(a)
		y, _ := of(b)
		return enough(a, b) && lacks(a) == lacks(b) && x.Weight/100 == y.Weight/100
	}, func(a, b T) int {
		_, x := of(a)
		_, y := of(b)
		return lang.Taste(y) - lang.Taste(x)
	})
}

// inRuns sorts each run of neighbours that are alike, so that the order of the runs stays.
func inRuns[T any](all []T, alike func(a, b T) bool, by func(a, b T) int) {
	for start := 0; start < len(all); {
		end := start + 1
		for end < len(all) && alike(all[start], all[end]) {
			end++
		}
		slices.SortStableFunc(all[start:end], by)
		start = end
	}
}

// speaksBetter reports whether a choice has a language to listen to that is wanted and that all it replaces
// lacks, at no loss of quality or of another language.
func (p picker) speaksBetter(c Choice) bool {
	replaced := map[int]bool{}
	for _, part := range c.Parts {
		if lang.Has(part.Changes, lang.Loses, lang.Without, lang.MayLose) ||
			!slices.ContainsFunc(part.Changes, func(l lang.Change) bool { return l.Effect == lang.Adds && !l.Subtitles }) {
			return false
		}
		for _, r := range part.Replaces {
			h, ok := p.of(r.ID)
			if !ok || h.download || part.Weight/100 < h.weight/100 || !p.short(h) {
				return false
			}
			replaced[r.ID] = true
		}
	}
	for id := range p.first {
		if !replaced[id] {
			return false
		}
	}
	return true
}

// short reports whether a file surely lacks a language to listen to.
func (p picker) short(h held) bool {
	return slices.ContainsFunc(p.wanted.Lacks(h.speaks), func(l lang.Language) bool { return !l.Subtitles })
}
