// Package feed ranks titles to suggest, by rules that can be explained. It reads nothing itself.
package feed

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
	Maker bool // a film's director, rather than one of the cast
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
const halfLife = 365 * 24 * time.Hour

// Weight is how much a taste counts now.
func (t Taste) Weight(now time.Time) float64 {
	age := max(now.Sub(t.At), 0)
	return t.Like * max(math.Pow(0.5, float64(age)/float64(halfLife)), 0.1)
}

// played reports whether it was watched and liked, and not only wanted.
func (t Taste) played() bool { return (t.How == Watched || t.How == Rated) && t.Like > 0 }

// Input is what a feed is made from.
type Input struct {
	Now     time.Time
	Tastes  []Taste
	Titles  map[Key]Title // the candidates
	Popular []Key         // the candidates that many people watch now, most first
	// Shown is when each title was first suggested.
	Shown map[Key]time.Time
	// Waiting is when the first film came out that the user has of a franchise and hasn't seen.
	Waiting map[string]time.Time
	// Library is what the user has and hasn't watched, and Listed is the watchlist.
	Library map[Key]Title
	Listed  map[Key]bool
}

// Pick is a suggested title.
type Pick struct {
	Title
	Reason string
}

// Row is a row of suggestions.
type Row struct {
	Heading string
	Picks   []Pick
	Ready   bool // whether they can be played already
}

// Genre is the rows with only titles of one genre.
type Genre struct {
	Name string
	Rows []Row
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
	// ignored is taken off a title that was suggested for a while without an answer.
	ignored = 2
)

// IgnoredAfter is how long a title is suggested for before others take its place.
const IgnoredAfter = 14 * 24 * time.Hour

// minVotes is how many votes a review score needs. Under this it says little, and a title isn't
// popular. IMDb has many times the votes of TMDB, so this is low.
const minVotes = 2000

const (
	averageScore = 6.5
	leastPicks   = 3 // that make a row
	fewestTop    = 10
	newFor       = 18 * 30 * 24 * time.Hour
	// Films under leastFilm and shows under leastShow are left out, unless leastLeads liked titles
	// lead to one. TMDB rates shows higher.
	leastFilm  = 6.5
	leastShow  = 7.2
	leastLeads = 3
	// A film is from a time the user watches when leastNear liked ones are at most yearsApart from it,
	// and so is a show by the shows. With under fewYears of its kind there is too little to tell by.
	yearsApart = 12
	leastNear  = 2
	fewYears   = 5
	// A person counts once this many liked titles have them, as one may be a coincidence.
	leastWith = 2
	// strong is how much a genre is liked, at least, to be among the usual ones. One that under a
	// quarter of the candidates have can be the only reason to suggest what is popular.
	strong     = 0.4
	mostCommon = 0.25
	// The page can be filtered by this many genres, each with enough titles to be worth it.
	mostGenres   = 6
	leastInGenre = 6
	// A hidden gem is rated this well by no more than this many people.
	gemScore = 7.5
	gemVotes = 50000
)

type ranker struct {
	Input
	genres  map[string]float64 // 1 for the favourite, under 0 for the disliked
	people  map[string]float64 // only those in several titles
	leads   map[Key][]link     // strongest first
	popular map[Key]float64
	usual   []string             // the favourite genres
	share   map[string]float64   // how many of the candidates have a genre, up to 1
	common  map[string]float64   // how much a genre says, less for one that most titles have
	years   map[bool][]int       // of the films that were liked, and of the shows
	started map[string]*Taste    // the last film that was watched of a franchise
	first   map[string]time.Time // when the first film of a franchise that the user hasn't seen came out
}

// link is a taste that leads to a title.
type link struct {
	from   *Taste
	weight float64
}

// list is what a row is made from.
type list struct {
	about  string // for the heading
	keys   []Key
	score  func(Title) float64
	reason func(Title) string
	fewest int  // how many titles it needs, or 0 for the usual number
	any    bool // whether it may have titles that are rated low, or from another time
	ready  bool // whether it's from the library, and not from the candidates
	series bool // whether it's of series that the user has started
	leaves bool // whether it leaves some for the other rows when there are few
}

// The rows that Plex can have too.
const (
	ShowsForYou = "Shows for you"
	FilmsForYou = "Films for you"
)

// groups are the kinds of row, in the order of the page. One that comes first also chooses first.
var groups = []struct {
	heading string // %s is what the row is about
	most    int    // rows
	kept    int    // how many of its best titles the rows before it leave alone
	lists   func(*ranker) []list
}{
	{ShowsForYou, 1, 0, one((*ranker).shows)},
	{FilmsForYou, 1, 0, one((*ranker).films)},
	{"New and popular", 1, 0, one((*ranker).newAndPopular)},
	{"More like %s", 3, 0, (*ranker).becauseWatched},
	{"More from %s", 2, 0, (*ranker).moreFrom},
	{"Next in a series", 1, 0, one((*ranker).series)},
	{"Ready to watch", 1, 0, one((*ranker).ready)},
	{"Hidden gems", 1, 0, one((*ranker).gems)},
	{"A bit different", 1, 6, one((*ranker).different)},
}

func one(f func(*ranker) list) func(*ranker) []list {
	return func(r *ranker) []list { return []list{f(r)} }
}

// Build makes the rows, of at most n titles each. A title is in one row at most. Rows with too
// little to show are left out.
func Build(in Input, n int) []Row { return newRanker(in).build(n, "") }

// Genres makes the rows again for the genres that are worth it, by how much the user likes one and
// how many candidates it has.
// It picks from every candidate, as the rows for all genres have too few of any one.
func Genres(in Input, n int) []Genre {
	r := newRanker(in)
	worth := map[string]float64{}
	for g, share := range r.share {
		if r.genres[g] >= 0 {
			worth[g] = share * r.genres[g]
		}
	}
	var out []Genre
	for _, name := range slices.SortedFunc(maps.Keys(worth), func(a, b string) int {
		return cmp.Or(cmp.Compare(worth[b], worth[a]), cmp.Compare(r.share[b], r.share[a]), cmp.Compare(a, b))
	}) {
		rows, titles := r.build(n, name), 0
		for _, row := range rows {
			titles += len(row.Picks)
		}
		if titles < leastInGenre {
			continue
		}
		if out = append(out, Genre{name, rows}); len(out) == mostGenres {
			break
		}
	}
	return out
}

// build makes the rows, with only titles of a genre unless it's "". Then a row needs just one.
func (r *ranker) build(n int, genre string) []Row {
	used := map[Key]bool{}
	lists := make([][]list, len(groups))
	kept := map[Key]int{} // the group that a title is kept for
	for i, g := range groups {
		lists[i] = g.lists(r)
		for j := range lists[i] {
			l := &lists[i][j]
			if genre != "" {
				l.fewest = 1
				l.keys = slices.DeleteFunc(l.keys, func(k Key) bool {
					return !slices.Contains(r.Titles[k].Genres, genre) && !slices.Contains(r.Library[k].Genres, genre)
				})
			}
			if g.kept > 0 {
				for _, p := range r.pick(*l, nil, g.kept) {
					kept[p.Key] = i
				}
			}
		}
	}
	var rows []Row
	for i, g := range groups {
		made := 0
		for _, l := range lists[i] {
			if made == g.most {
				break
			}
			l.keys = slices.DeleteFunc(l.keys, func(k Key) bool {
				at, ok := kept[k]
				return ok && at != i
			})
			most := n
			if l.leaves {
				most = min(n, max(len(l.keys)/3, fewestTop))
			}
			picks := r.pick(l, used, most)
			if len(picks) < cmp.Or(l.fewest, leastPicks) {
				continue
			}
			for _, p := range picks {
				used[p.Key] = true
			}
			rows = append(rows, Row{strings.ReplaceAll(g.heading, "%s", l.about), picks, l.ready})
			made++
		}
	}
	return rows
}

// all returns the candidates that fit, in a fixed order.
func (r *ranker) all(fits func(Title) bool) []Key {
	var out []Key
	for k, t := range r.Titles {
		if fits(t) {
			out = append(out, k)
		}
	}
	slices.SortFunc(out, byKey)
	return out
}

func byKey(a, b Key) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID)) }

func (r *ranker) why(t Title) string { return r.reason(t, nil) }

// film reports whether a title is a film.
func (t Title) film() bool { return t.Kind == "movie" }

func (r *ranker) shows() list {
	return list{keys: r.all(func(t Title) bool { return !t.film() }), score: r.score, reason: r.why, leaves: true}
}

func (r *ranker) films() list {
	return list{keys: r.all(Title.film), score: r.score, reason: r.why, leaves: true}
}

// ready is what the user has and hasn't started, with what is on the watchlist first.
func (r *ranker) ready() list {
	first := map[string]time.Time{}
	for _, t := range r.Library {
		if at, ok := first[t.Franchise]; !ok || t.Released.Before(at) {
			first[t.Franchise] = t.Released
		}
	}
	keys := slices.SortedFunc(maps.Keys(r.Library), byKey)
	keys = slices.DeleteFunc(keys, func(k Key) bool {
		t := r.Library[k]
		return t.Franchise != "" && t.Released.After(first[t.Franchise])
	})
	return list{
		keys: keys, any: true, ready: true,
		score: func(t Title) float64 {
			if r.Listed[t.Key] {
				return r.score(t) + leadWeight
			}
			return r.score(t)
		},
		reason: func(t Title) string {
			if r.Listed[t.Key] {
				return "On your watchlist"
			}
			return r.why(t)
		},
	}
}

// series is the next film of each series that the user has started. No other row has them.
func (r *ranker) series() list {
	return list{
		keys: r.all(func(t Title) bool { return r.started[t.Franchise] != nil }), any: true, series: true, fewest: 1,
		score:  func(t Title) float64 { return leadWeight*r.started[t.Franchise].Weight(r.Now) + r.score(t) },
		reason: func(t Title) string { return "The same series as " + r.started[t.Franchise].Name },
	}
}

func (r *ranker) gems() list {
	return list{score: r.score, reason: r.why, keys: r.all(func(t Title) bool {
		return t.Score >= gemScore && t.Votes >= minVotes && t.Votes <= gemVotes && (r.linked(t) || r.genre(t) > 0)
	})}
}

// role says what a person did in a title.
func (p Person) role() string {
	if p.Maker {
		return "From " + p.Name
	}
	return "With " + p.Name
}

// moreFrom is a list for each person in what was liked, the most liked first.
func (r *ranker) moreFrom() []list {
	var names []string
	for name, liked := range r.people {
		if liked > 0 {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(r.people[b], r.people[a]), cmp.Compare(a, b)) })
	var out []list
	for _, name := range names {
		has := func(p Person) bool { return p.Name == name }
		out = append(out, list{
			about: name, score: r.score, keys: r.all(func(t Title) bool { return slices.ContainsFunc(t.People, has) }),
			reason: func(t Title) string { return t.People[slices.IndexFunc(t.People, has)].role() },
		})
	}
	return out
}

// becauseWatched is a list for each favourite, the most liked first.
func (r *ranker) becauseWatched() []list {
	var out []list
	for _, taste := range r.favourites() {
		l := list{about: taste.Name, score: r.score, reason: func(t Title) string { return r.reason(t, taste) }}
		for _, x := range taste.Leads {
			if r.like(r.Titles[x.Key], taste) {
				l.keys = append(l.keys, x.Key)
			}
		}
		out = append(out, l)
	}
	return out
}

// formats are the genres that say what a show is rather than what it's about. Plex calls a talk show
// similar to a comedy.
var formats = []string{"Talk", "Game Show", "Reality", "News", "Variety", "Sketch"}

// like reports whether a title that Plex calls similar to one that was liked has more in common with
// it than a genre, or than being on the same list.
func (r *ranker) like(t Title, to *Taste) bool {
	if isFormat := both(t.Genres, formats); len(isFormat) > 0 && len(both(isFormat, to.Genres)) == 0 {
		return false
	}
	return r.liked(t) > 1 || len(both(t.Genres, to.Genres)) > 1 || slices.ContainsFunc(t.People, to.with)
}

// with reports whether a person had a part in a title.
func (t Title) with(p Person) bool {
	return slices.ContainsFunc(t.People, func(o Person) bool { return o.Name == p.Name })
}

func (r *ranker) newAndPopular() list {
	l := list{reason: r.why, score: func(t Title) float64 { return r.score(t) + r.popular[t.Key] }}
	for _, k := range r.Popular {
		if t := r.Titles[k]; r.Now.Sub(t.Released) < newFor && t.Votes >= minVotes && r.genre(t) >= 0 && r.suits(t) {
			l.keys = append(l.keys, k)
		}
	}
	return l
}

// suits reports whether there is more to suggest a title for than a genre that many have.
func (r *ranker) suits(t Title) bool {
	return r.linked(t) || r.person(t) > 0 || slices.ContainsFunc(t.Genres, func(g string) bool {
		return r.genres[g] >= strong && r.share[g] < mostCommon
	})
}

// different is well-rated titles outside the favourite genres, which something liked still leads to.
func (r *ranker) different() list {
	return list{reason: r.why, score: func(t Title) float64 { return review(t) + r.lead(t) }, keys: r.all(func(t Title) bool {
		// Nearly everything is also a drama, so sharing a lesser genre is fine, but not the favourite.
		return t.Votes >= minVotes && t.Score >= 7.5 && r.genre(t) >= 0 && r.linked(t) && !slices.Contains(r.usual, mainGenre(t)) && (len(r.usual) == 0 || !slices.Contains(t.Genres, r.usual[0]))
	})}
}

func newRanker(in Input) *ranker {
	r := &ranker{Input: in, genres: map[string]float64{}, people: map[string]float64{}, share: map[string]float64{}, common: map[string]float64{}, years: map[bool][]int{}, started: map[string]*Taste{}, first: map[string]time.Time{}, leads: map[Key][]link{}, popular: map[Key]float64{}}
	with := map[string]map[string]bool{} // the titles that each person is in, by whether they were liked
	for i := range in.Tastes {
		t := &in.Tastes[i]
		w := t.Weight(in.Now)
		for _, g := range t.Genres {
			r.genres[g] += w
		}
		for _, p := range t.People {
			r.people[p.Name] += w
			if t.played() || t.Like < 0 {
				who := fmt.Sprint(p.Name, t.Like > 0)
				if with[who] == nil {
					with[who] = map[string]bool{}
				}
				with[who][t.Name] = true // a remake with the same name says nothing more
			}
		}
		for _, l := range t.Leads {
			r.leads[l.Key] = append(r.leads[l.Key], link{t, w * l.Strength})
		}
		if t.played() && t.Year > 0 {
			r.years[t.film()] = append(r.years[t.film()], t.Year)
		}
		if last := r.started[t.Franchise]; t.Franchise != "" && t.played() && (last == nil || t.Released.After(last.Released)) {
			r.started[t.Franchise] = t
		}
	}
	maps.DeleteFunc(r.people, func(name string, w float64) bool { return len(with[fmt.Sprint(name, w > 0)]) < leastWith })
	for _, t := range in.Titles {
		for _, g := range t.Genres {
			r.share[g] += 1 / float64(len(in.Titles))
		}
		if t.Franchise == "" || !r.out(t) {
			continue
		}
		if at, ok := r.first[t.Franchise]; !ok || t.Released.Before(at) {
			r.first[t.Franchise] = t.Released
		}
	}
	for name, at := range in.Waiting {
		if first, ok := r.first[name]; ok && at.Before(first) {
			r.first[name] = at
		}
	}
	for g, share := range r.share {
		r.common[g] = math.Log(1 + 1/share)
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
		if w >= strong {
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
		if t := &r.Tastes[i]; t.played() && t.Like >= 0.8 {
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

// genre is from -1 to 1. A genre that few titles have says more than one that most do.
func (r *ranker) genre(t Title) float64 {
	sum, most := 0.0, 0.0
	for _, g := range t.Genres {
		says := cmp.Or(r.common[g], 1)
		sum += says * r.genres[g]
		most += says
	}
	return sum / max(most, math.SmallestNonzeroFloat64)
}

// linked reports whether something that was watched and liked leads to a title.
func (r *ranker) linked(t Title) bool { return r.liked(t) > 0 }

func (r *ranker) liked(t Title) int {
	n := 0
	for _, l := range r.leads[t.Key] {
		if l.from.played() {
			n++
		}
	}
	return n
}

// out reports whether a title can be watched yet.
func (r *ranker) out(t Title) bool { return !t.Released.IsZero() && !t.Released.After(r.Now) }

// fits reports whether a title is good enough to suggest, and from a time that the user watches.
func (r *ranker) fits(t Title) bool {
	least := leastShow
	if t.film() {
		least = leastFilm
	}
	if t.Votes >= minVotes && t.Score > 0 && t.Score < least && r.liked(t) < leastLeads {
		return false
	}
	return r.near(t) || r.liked(t) >= leastLeads
}

// near reports whether a title is from a time that the user watches.
func (r *ranker) near(t Title) bool {
	years, near := r.years[t.film()], 0
	for _, y := range years {
		if max(y-t.Year, t.Year-y) <= yearsApart {
			near++
		}
	}
	return t.Year == 0 || len(years) < fewYears || near >= leastNear
}

// next reports whether a title is the first of its franchise that the user hasn't seen.
func (r *ranker) next(t Title) bool {
	return t.Franchise == "" || !t.Released.After(r.first[t.Franchise])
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
func (r *ranker) pick(l list, used map[Key]bool, n int) []Pick {
	type scored struct {
		Title
		score float64
	}
	var left []scored
	seen := map[Key]bool{}
	from := r.Titles
	if l.ready {
		from = r.Library
	}
	for _, k := range l.keys {
		t, ok := from[k]
		if !ok || used[k] || seen[k] || !r.out(t) || !l.ready && (!r.next(t) || l.series != (r.started[t.Franchise] != nil)) || !l.any && !r.fits(t) {
			continue
		}
		seen[k] = true
		score := l.score(t)
		if at, ok := r.Shown[k]; ok && r.Now.Sub(at) > IgnoredAfter {
			score -= ignored
		}
		left = append(left, scored{t, score})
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
		if left[best].score <= 0 && !l.any {
			break
		}
		out = append(out, Pick{t, l.reason(t)})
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
		if r.genres[g] > 0.2 && r.genres[g]*r.common[g] > r.genres[best]*r.common[best] {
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
	// Two titles can have one name.
	for _, l := range links[1:] {
		if l.weight > 0 && l.from.How != Listed && l.from.Name != first.Name {
			names = append(names, l.from.Name)
			break
		}
	}
	return "Because you watched " + and(names)
}

// knownFor names the person in it who the user has liked most, or anyone who made or was in row.
func (r *ranker) knownFor(t Title, row *Taste) string {
	var best Person
	for _, p := range t.People {
		if row != nil {
			if best.Name == "" && row.with(p) {
				best = p
			}
		} else if r.people[p.Name] > max(r.people[best.Name], 0) {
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
	}
	return best.role()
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
