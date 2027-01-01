package feed

import (
	"cmp"
	"math"
	"slices"
)

// Knobs are what the hide-and-find test tries. Each is next to what it is now.
type Knobs struct {
	Lead, Genre, People, Review, Known, Years float64
	Half                                      float64 // of a lead
	HalfLife, Floor                           float64
	Near                                      float64 // how much the genres of the few closest favourites count
	ByMatch                                   bool    // whether the favourites with the best matches have a row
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

// near is how much a title has the genres of the few favourites that it's closest to, and not of all at once.
func (r *ranker) near(t Title) float64 {
	if Try.Near == 0 {
		return 0
	}
	var best [5]float64
	for i := range r.Tastes {
		x := &r.Tastes[i]
		if x.Like <= 0 || x.Kind != t.Kind {
			continue
		}
		v := r.shared(t, x) * x.Weight(r.Now)
		for j := range best {
			if v > best[j] {
				v, best[j] = best[j], v
			}
		}
	}
	sum := 0.0
	for _, v := range best {
		sum += v
	}
	return Try.Near * enough(sum, 1)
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
