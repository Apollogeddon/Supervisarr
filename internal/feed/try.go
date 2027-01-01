package feed

import (
	"cmp"
	"math"
	"slices"
)

// Knobs are what the hide-and-find test tries.
type Knobs struct {
	Lead, Genre, Near, People, Review, Half, SameGenre, SameLead, MostAlike float64
	Nearest                                                                 int
	ByMatch                                                                 bool // whether the favourites with the best matches have a row
}

// Now is what the feed does.
var Now = Knobs{Lead: 4, Genre: 1, Near: 2, Nearest: 5, People: 1.5, Review: 3, Half: 2, SameGenre: 0.3, SameLead: 0.5, MostAlike: 0.25}

// Try is what is tried.
var Try = Now

// byMatch puts first the favourites that count the most and have the best matches.
func (r *ranker) byMatch(lists []list) {
	value := map[string]float64{}
	for _, t := range r.favourites() {
		if _, ok := value[t.Name]; !ok {
			value[t.Name] = enough(t.Weight(r.Now), 0.5)
		}
	}
	for i := range lists {
		var scores []float64
		for _, k := range lists[i].keys {
			if t, ok := r.Titles[k]; ok && r.fits(t) {
				scores = append(scores, max(r.score(t), 0))
			}
		}
		slices.SortFunc(scores, func(a, b float64) int { return cmp.Compare(b, a) })
		sum := 0.0
		for _, s := range scores[:min(len(scores), keptLike)] {
			sum += s / keptLike
		}
		value[lists[i].about] *= sum
	}
	slices.SortStableFunc(lists, func(a, b list) int { return cmp.Compare(value[b.about], value[a.about]) })
}

// Place returns where a title comes among the candidates of its kind, from 0 to 1, and among only those that about as many people know. One
// that can't be suggested comes last.
func Place(in Input, key Key) (float64, float64) {
	r := newRanker(in)
	t := in.Titles[key]
	own := r.score(t)
	var of, before, alike, ahead float64
	for k, x := range in.Titles {
		if k.Kind != key.Kind || !r.out(x) || !r.fits(x) {
			continue
		}
		if k == key {
			continue
		}
		same := math.Abs(math.Log(float64(max(x.Votes, 1))/float64(max(t.Votes, 1)))) < 1
		of++
		if same {
			alike++
		}
		if r.score(x) >= own {
			before++
			if same {
				ahead++
			}
		}
	}
	if !r.out(t) || !r.fits(t) {
		return 1, 1
	}
	return before / max(of, 1), ahead / max(alike, 1)
}
