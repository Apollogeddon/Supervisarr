package feed

import (
	"fmt"
	"strings"
)

// Placed is where a title comes among the candidates of its kind that the rules allow.
type Placed struct {
	Place, Plain int    // from 1, and how it would be if every genre said as much
	Out          string // the rule that leaves it out, or ""
	Parts        string // of its score
}

// Place finds where the rules put a title.
func Place(in Input, k Key) Placed {
	t := in.Titles[k]
	r := newRanker(in)
	place := func() int {
		place, mine := 1, r.score(t)
		for _, x := range in.Titles {
			if x.Kind == k.Kind && r.out(x) && r.next(x) && r.fits(x) && r.score(x) > mine {
				place++
			}
		}
		return place
	}
	out := Placed{Place: place(), Parts: fmt.Sprintf("%.1f %.1f %.1f %.1f", leadWeight*r.lead(t), genreWeight*r.genre(t), peopleWeight*r.person(t), reviewWeight*review(t))}
	switch {
	case !r.out(t):
		out.Out = "not out yet"
	case !r.next(t):
		out.Out = InSeries
	case !r.fits(t) && !r.near(t):
		out.Out = "years"
	case !r.fits(t):
		out.Out = "rating"
	}
	for g := range r.common {
		r.common[g] = 1
	}
	out.Plain = place()
	return out
}

// InSeries is for a film with an earlier one that the user hasn't seen.
const InSeries = "an earlier film first"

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
