package feedold

// Place is where a title comes among the candidates of its kind, from 1, and how many there are.
func Place(in Input, k Key) (int, int) {
	r := newRanker(in)
	place, of, mine := 1, 0, r.score(in.Titles[k])
	for _, t := range in.Titles {
		if t.Kind != k.Kind || t.Released.IsZero() || t.Released.After(in.Now) {
			continue
		}
		of++
		if r.score(t) > mine {
			place++
		}
	}
	return place, of
}
