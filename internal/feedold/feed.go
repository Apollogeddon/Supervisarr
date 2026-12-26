// Package feedold ranks titles to suggest, by rules that can be explained. It reads nothing itself.
package feedold

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// Key names a title.
type Key struct {
	Kind string // movie or series
	ID   string // Plex's
}

// Person had a part in a title.
type Person struct {
	Name  string
	Maker bool // a director, rather than one of the cast
}

// Title is a film or show.
type Title struct {
	Key
	Name      string
	Released  time.Time
	Year      int
	Poster    string // its address
	Genres    []string
	People    []Person
	Franchise string  // the collection that a film belongs to, or ""
	Score     float64 // TMDB's, out of 10, or 0
	Votes     int     // on IMDb, as Plex has no count of TMDB's
}

// How is how a taste is known.
type How string

// The ways that a taste is known.
const (
	Watched    How = "watched"
	Rated      How = "rated"
	Listed     How = "listed" // on the watchlist
	TurnedDown How = "turned down"
)

// Lead is a title that Plex lists as similar to another.
type Lead struct {
	Key
	Strength float64 // up to 1
}

// Taste is a title that says something about what to suggest.
type Taste struct {
	Title
	How   How
	Like  float64 // under 0 for one that was disliked
	At    time.Time
	Leads []Lead
}

// halfLife is how long it takes for a taste to count half as much.
const halfLife = 182 * 24 * time.Hour

// Weight is how much a taste counts now.
func (t Taste) Weight(now time.Time) float64 {
	age := max(now.Sub(t.At), 0)
	return t.Like * max(math.Pow(0.5, float64(age)/float64(halfLife)), 0.1)
}

// Input is what a feed is made from.
type Input struct {
	Now     time.Time
	Tastes  []Taste
	Titles  map[Key]Title // the candidates
	Popular []Key         // the candidates that many people watch now, most first
}

// Sizes is how many titles rows have.
type Sizes struct{ Top, Row int }

// Pick is a suggested title.
type Pick struct {
	Title
	Reason string
}

// Row is a row of suggestions.
type Row struct {
	Heading string
	Picks   []Pick
}

// How much each part of a score counts. Each part is up to 1, and some go under 0.
const (
	leadWeight    = 4
	genreWeight   = 2
	peopleWeight  = 1.5
	reviewWeight  = 2
	popularWeight = 1
	// sameGenre is taken off for each title in the row with the same main genre.
	sameGenre = 0.3
	// sameLead is taken off for each one that the same title led to, or a single show fills the row.
	sameLead = 0.5
)

// minVotes is how many votes a review score needs. Under this it says little, and a title isn't
// popular. IMDb has many times the votes of TMDB, so this is low.
const minVotes = 2000

const (
	averageScore = 6.5
	becauseRows  = 3
	leastPicks   = 3 // that make a row
	fewestTop    = 10
	newFor       = 18 * 30 * 24 * time.Hour
)

type ranker struct {
	Input
	genres  map[string]float64 // 1 for the favourite, under 0 for the disliked
	people  map[string]float64
	leads   map[Key][]link // strongest first
	popular map[Key]float64
	usual   []string // the favourite genres
}

// link is a taste that leads to a title.
type link struct {
	from   *Taste
	weight float64
}

// Build makes the rows. A title is in one row at most. Rows with too little to show are left out.
func Build(in Input, size Sizes) []Row {
	r := newRanker(in)
	used := map[Key]bool{}
	var rows []Row
	add := func(heading string, keys []Key, n int, score func(Title) float64, reason func(Title) string) {
		picks := r.pick(keys, used, n, score, reason)
		if len(picks) < leastPicks {
			return
		}
		for _, p := range picks {
			used[p.Key] = true
		}
		rows = append(rows, Row{heading, picks})
	}

	all := slices.SortedFunc(maps.Keys(in.Titles), func(a, b Key) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID)) })
	// With few titles to choose from it must leave some for the other rows.
	add("Top picks for you", all, min(size.Top, max(len(all)/3, fewestTop)), r.score, func(t Title) string { return r.reason(t, nil) })
	because := 0
	for _, taste := range r.favourites() {
		if because == becauseRows {
			break
		}
		var keys []Key
		for _, l := range taste.Leads {
			keys = append(keys, l.Key)
		}
		before := len(rows)
		add("Because you watched "+taste.Name, keys, size.Row, r.score, func(t Title) string { return r.reason(t, taste) })
		because += len(rows) - before
	}
	var fresh []Key
	for _, k := range in.Popular {
		if t := in.Titles[k]; in.Now.Sub(t.Released) < newFor && t.Votes >= minVotes && r.genre(t) >= 0 {
			fresh = append(fresh, k)
		}
	}
	add("New and popular, for your taste", fresh, size.Row, func(t Title) float64 { return r.score(t) + r.popular[t.Key] }, func(t Title) string { return r.reason(t, nil) })
	if len(r.usual) > 0 {
		var other []Key
		for _, k := range all {
			t := in.Titles[k]
			// Nearly everything is also a drama, so sharing a lesser genre is fine, but not the favourite.
			if t.Votes >= minVotes && t.Score >= 7.5 && r.genre(t) >= 0 && !slices.Contains(r.usual, mainGenre(t)) && !slices.Contains(t.Genres, r.usual[0]) {
				other = append(other, k)
			}
		}
		add("Something different", other, size.Row, review, r.change)
	}
	return rows
}

func newRanker(in Input) *ranker {
	r := &ranker{Input: in, genres: map[string]float64{}, people: map[string]float64{}, leads: map[Key][]link{}, popular: map[Key]float64{}}
	for i := range in.Tastes {
		t := &in.Tastes[i]
		w := t.Weight(in.Now)
		for _, g := range t.Genres {
			r.genres[g] += w
		}
		for _, p := range t.People {
			r.people[p.Name] += w
		}
		for _, l := range t.Leads {
			r.leads[l.Key] = append(r.leads[l.Key], link{t, w * l.Strength})
		}
	}
	most := 0.0
	for _, w := range r.genres {
		most = max(most, w)
	}
	for g, w := range r.genres {
		r.genres[g] = max(w/max(most, 1), -1)
	}
	for _, links := range r.leads {
		slices.SortStableFunc(links, func(a, b link) int { return cmp.Compare(b.weight, a.weight) })
	}
	for i, k := range in.Popular {
		if _, ok := r.popular[k]; !ok {
			r.popular[k] = 1 - float64(i)/float64(len(in.Popular))
		}
	}
	for g, w := range r.genres {
		if w >= 0.4 {
			r.usual = append(r.usual, g)
		}
	}
	slices.SortFunc(r.usual, func(a, b string) int { return cmp.Or(cmp.Compare(r.genres[b], r.genres[a]), cmp.Compare(a, b)) })
	r.usual = r.usual[:min(len(r.usual), 4)]
	return r
}

// favourites returns what was watched and liked, by how much it counts.
func (r *ranker) favourites() []*Taste {
	var out []*Taste
	for i := range r.Tastes {
		if t := &r.Tastes[i]; (t.How == Watched || t.How == Rated) && t.Like >= 0.8 {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b *Taste) int { return cmp.Compare(b.Weight(r.Now), a.Weight(r.Now)) })
	return out
}

func (r *ranker) score(t Title) float64 {
	return leadWeight*r.lead(t) + genreWeight*r.genre(t) + peopleWeight*r.person(t) + reviewWeight*review(t) + popularWeight*r.popular[t.Key]
}

// enough brings a sum under 1, so that the first few that add to it count the most.
func enough(sum, half float64) float64 { return sum / (math.Abs(sum) + half) }

func (r *ranker) lead(t Title) float64 {
	sum := 0.0
	for _, l := range r.leads[t.Key] {
		sum += l.weight
	}
	return enough(sum, 1)
}

func (r *ranker) genre(t Title) float64 {
	sum := 0.0
	for _, g := range t.Genres {
		sum += r.genres[g]
	}
	return sum / float64(max(len(t.Genres), 1))
}

func (r *ranker) person(t Title) float64 {
	sum := 0.0
	for _, p := range t.People {
		sum += r.people[p.Name]
	}
	return enough(sum, 1)
}

// review is from 0 to 1. A score from few votes counts as average.
func review(t Title) float64 {
	score := t.Score
	if t.Votes < minVotes || score == 0 {
		score = averageScore
	}
	return min(max((score-5)/3.5, 0), 1)
}

// pick takes the best titles, one at a time so that each makes others like it less likely.
func (r *ranker) pick(keys []Key, used map[Key]bool, n int, score func(Title) float64, reason func(Title) string) []Pick {
	type scored struct {
		Title
		score float64
	}
	var left []scored
	seen := map[Key]bool{}
	for _, k := range keys {
		t, ok := r.Titles[k]
		if !ok || used[k] || seen[k] || t.Released.IsZero() || t.Released.After(r.Now) {
			continue
		}
		seen[k] = true
		left = append(left, scored{t, score(t)})
	}
	genres := map[string]int{}
	leads := map[*Taste]int{}
	var out []Pick
	for len(out) < n && len(left) > 0 {
		value := func(s scored) float64 {
			return s.score - sameGenre*float64(genres[mainGenre(s.Title)]) - sameLead*float64(leads[r.mainLead(s.Title)])
		}
		best := 0
		for i := range left {
			if value(left[i]) > value(left[best]) {
				best = i
			}
		}
		t := left[best].Title
		if left[best].score <= 0 {
			break
		}
		out = append(out, Pick{t, reason(t)})
		genres[mainGenre(t)]++
		if from := r.mainLead(t); from != nil {
			leads[from]++
		}
		left = slices.DeleteFunc(left, func(s scored) bool {
			return s.Key == t.Key || t.Franchise != "" && s.Franchise == t.Franchise
		})
	}
	return out
}

// mainLead returns the taste that leads to a title the most, if any.
func (r *ranker) mainLead(t Title) *Taste {
	if links := r.leads[t.Key]; len(links) > 0 {
		return links[0].from
	}
	return nil
}

func mainGenre(t Title) string {
	if len(t.Genres) == 0 {
		return ""
	}
	return t.Genres[0]
}

// reason says in a line why a title is there. row is the taste that its row is about, if any, as
// the heading names it already.
func (r *ranker) reason(t Title, row *Taste) string {
	if row == nil {
		if s := r.because(t); s != "" {
			return s
		}
	}
	if s := r.knownFor(t, row); s != "" {
		return s
	}
	if row != nil {
		if shared := both(t.Genres, row.Genres); len(shared) > 0 {
			return "More " + strings.ToLower(and(shared[:min(len(shared), 2)]))
		}
	}
	best := ""
	for _, g := range t.Genres {
		if r.genres[g] > max(r.genres[best], 0.2) {
			best = g
		}
	}
	switch {
	case best != "":
		return "For your taste in " + strings.ToLower(best)
	case r.popular[t.Key] > 0:
		return "Popular right now"
	}
	return rated(t)
}

func (r *ranker) because(t Title) string {
	links := r.leads[t.Key]
	if len(links) == 0 || links[0].weight <= 0 {
		return ""
	}
	first := links[0].from
	if first.How == Listed {
		return "Like " + first.Name + ", on your watchlist"
	}
	names := []string{first.Name}
	if len(links) > 1 && links[1].weight > 0 && links[1].from.How != Listed {
		names = append(names, links[1].from.Name)
	}
	return "Because you watched " + and(names)
}

// knownFor names the person in it who the user has liked most, or who also made or was in row.
func (r *ranker) knownFor(t Title, row *Taste) string {
	var best Person
	for _, p := range t.People {
		if row != nil && !slices.ContainsFunc(row.People, func(o Person) bool { return o.Name == p.Name }) {
			continue
		}
		if r.people[p.Name] > max(r.people[best.Name], 0) {
			best = p
		}
	}
	switch {
	case best.Name == "":
		return ""
	case row != nil && best.Maker:
		return "Also from " + best.Name
	case row != nil:
		return "Also with " + best.Name
	case best.Maker:
		return "From " + best.Name
	}
	return "With " + best.Name
}

func (r *ranker) change(t Title) string {
	return rated(t) + ", and a change from " + strings.ToLower(r.usual[0])
}

func rated(t Title) string {
	if t.Votes < minVotes || t.Score == 0 {
		return "Something you may have missed"
	}
	return fmt.Sprintf("Rated %.1f on TMDB", t.Score)
}

func both(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(x string) bool { return !slices.Contains(b, x) })
}

func and(names []string) string { return strings.Join(names, " and ") }
