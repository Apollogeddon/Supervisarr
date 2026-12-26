package feedold

import "fmt"

// Place is where a title comes among the candidates of its kind, from 1, and how many there are,
// with the parts of its score.
func Place(in Input, k Key) (int, int, string) {
	r := newRanker(in)
	t := in.Titles[k]
	place, of, mine := 1, 0, r.score(t)
	for _, t := range in.Titles {
		if t.Kind != k.Kind || t.Released.IsZero() || t.Released.After(in.Now) {
			continue
		}
		of++
		if r.score(t) > mine {
			place++
		}
	}
	return place, of, fmt.Sprintf("%.1f %.1f %.1f %.1f", leadWeight*r.lead(t), genreWeight*r.genre(t), peopleWeight*r.person(t), reviewWeight*review(t))
}
