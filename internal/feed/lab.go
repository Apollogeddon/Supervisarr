package feed

import "strings"

// Place is where a title comes among the candidates of its kind, from 1, and how many there are.
// It's 0 for one that the rules leave out.
func Place(in Input, k Key) (int, int) {
	r := newRanker(in)
	fits := func(t Title) bool { return r.out(t) && r.next(t) && r.fits(t) }
	place, of, mine := 1, 0, r.score(in.Titles[k])
	for _, t := range in.Titles {
		if t.Kind != k.Kind || !fits(t) {
			continue
		}
		of++
		if r.score(t) > mine {
			place++
		}
	}
	if !fits(in.Titles[k]) {
		place = 0
	}
	return place, of
}

// Alone makes every row on its own, so that none loses a title to another.
func Alone(in Input, n int) []Row {
	r := newRanker(in)
	var rows []Row
	for _, g := range groups {
		made := 0
		for _, l := range g.lists(r) {
			if made == g.most {
				break
			}
			if picks := r.pick(l, map[Key]bool{}, n); len(picks) >= max(l.fewest, 1) {
				rows = append(rows, Row{strings.ReplaceAll(g.heading, "%s", l.about), picks, l.ready})
				made++
			}
		}
	}
	return rows
}
