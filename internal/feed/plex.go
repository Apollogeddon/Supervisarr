package feed

import "slices"

// The rows that Plex can have. The page has the first two as well.
const (
	ShowsForYou = "Shows for you"
	FilmsForYou = "Films for you"
	FilmsOutNow = "Films out now"
	ShowsOutNow = "Shows out now"
)

// ForPlex makes the rows that Plex can have, of at most n titles each and however few there are. Those for
// the user begin with what the page has. A title can be in two of them, for Share to settle.
func ForPlex(in Input, page []Row, n int) []Row {
	r := newRanker(in)
	passed := func(k Key) bool { return r.Passed[k] }
	forYou := func(heading string, l list) Row {
		var picks []Pick
		if i := slices.IndexFunc(page, func(row Row) bool { return row.Heading == heading }); i >= 0 {
			picks = slices.DeleteFunc(slices.Clone(page[i].Picks), func(p Pick) bool { return passed(p.Key) })
			picks = slices.Clip(picks[:min(len(picks), n)])
		}
		l.more = slices.DeleteFunc(l.keys, passed)
		return Row{Heading: heading, Picks: r.fill(l, picks, map[Key]bool{}, n-len(picks))}
	}
	outNow := func(heading string, films bool) Row {
		l := r.outNow(films)
		l.keys = slices.DeleteFunc(l.keys, passed)
		return Row{Heading: heading, Picks: r.pick(l, map[Key]bool{}, n)}
	}
	return []Row{forYou(FilmsForYou, r.films()), forYou(ShowsForYou, r.shows()), outNow(FilmsOutNow, true), outNow(ShowsOutNow, false)}
}

// outNow is the films or shows that came out lately. Older ones never fill it up.
func (r *ranker) outNow(films bool) list {
	return list{
		fresh: true, reason: r.why,
		// How far a title is from the years that the user watches says nothing about a new one.
		score: func(t Title) float64 {
			return r.score(t) + r.tooFar(t) + newWeight*(1-float64(r.Now.Sub(t.Released))/float64(NewFor))
		},
		keys: r.all(func(t Title) bool {
			return t.film() == films && r.out(t) && r.Now.Sub(t.Released) < NewFor && r.genre(t) >= 0 && (t.Votes >= fewVotes || r.linked(t))
		}),
	}
}

// Share settles which row gets the titles that both one for the user and a new one could have. The first
// has the next ones it wants, unless that leaves the new row with fewer than least.
func Share(forYou, fresh []Pick, wants, least int) (you, lately []Pick) {
	has := func(picks []Pick, k Key) bool {
		return slices.ContainsFunc(picks, func(p Pick) bool { return p.Key == k })
	}
	next := forYou[:min(len(forYou), max(wants, 0))]
	short := least
	for _, p := range fresh {
		if !has(next, p.Key) {
			short--
		}
	}
	for _, p := range fresh {
		if has(next, p.Key) {
			if short <= 0 {
				continue
			}
			short--
		}
		lately = append(lately, p)
	}
	for _, p := range forYou {
		if !has(lately, p.Key) {
			you = append(you, p)
		}
	}
	return you, lately
}
