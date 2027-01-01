package feed

import (
	"cmp"
	"slices"
)

// Knobs are what the hide-and-find test tries. Each is next to what it is now.
type Knobs struct {
	Lead, Genre, People, Review, Known, Years float64
	Half                                      float64 // of a lead
	HalfLife, Floor                           float64
	ByMatch                                   bool // whether the favourites with the best matches have a row
}

// Now is what the feed does.
var Now = Knobs{Lead: 1, Genre: 1, People: 1, Review: 1, Known: 1, Years: 1, Half: 1, HalfLife: 1, Floor: 0.1}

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

// Place returns where a title comes among the candidates of its kind, from 1, and how many there are. One that
// can't be suggested comes last.
func Place(in Input, key Key) (int, int) {
	r := newRanker(in)
	t := in.Titles[key]
	own, of, before := r.score(t), 0, 0
	for k, x := range in.Titles {
		if k.Kind != key.Kind || !r.out(x) || !r.fits(x) {
			continue
		}
		of++
		if k != key && r.score(x) >= own {
			before++
		}
	}
	if !r.out(t) || !r.fits(t) {
		return of + 1, of + 1
	}
	return before + 1, of
}
