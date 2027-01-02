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
	Minor bool // one of the cast, but not of its leading roles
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
	Age       int     // the youngest that it's for, or 0 when nobody says
}

// How is how a taste is known.
type How string

// The ways that a taste is known.
const (
	Watched    How = "watched"
	Rated      How = "rated"
	Listed     How = "listed" // on the watchlist
	Kept       How = "kept"   // in a library for good, and not watched
	TurnedDown How = "turned down"
)

// Unseen reports whether the user has or wants it and hasn't watched it, so that it says less.
func (h How) Unseen() bool { return h == Listed || h == Kept }

// Lead is a title that Plex lists as similar to another, or as by the same people.
type Lead struct {
	Key
	Strength float64 // up to 1
	Credits  bool    // whether it's only by the same people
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
	// Found is what Plex lists of a genre, the most popular first. Only the rows of that genre have them.
	Found map[string][]Title
	// Shown is when each title was first suggested.
	Shown map[Key]time.Time
	// Waiting is when the first film came out that the user has of a franchise and hasn't seen.
	Waiting map[string]time.Time
	// Library is what the user has and hasn't watched, and Listed is the watchlist.
	Library map[Key]Title
	Listed  map[Key]bool
	// PickUp is the shows that the user stopped partway, and Rewatch what they finished long ago.
	PickUp, Rewatch map[Key]Again
	// Longest is how many titles a row can grow to, when there are more that suit nearly as well.
	Longest int
}

// Again is a title that the user knows already.
type Again struct {
	Title
	Reason string
	Value  float64 // how much it's worth suggesting, next to the others
	Ready  bool    // whether it can be played already
}

// Pick is a suggested title.
type Pick struct {
	Title
	Reason string
	Ready  bool // whether it can be played already
	Again  bool // whether the user has seen some of it
}

// Row is a row of suggestions.
type Row struct {
	Heading string
	Picks   []Pick
}

// Genre is the rows with only titles of one genre.
type Genre struct {
	Name string
	Rows []Row
}

// How much each part of a score counts. Each part is up to 1, and some go under 0.
const (
	leadWeight  = 4
	genreWeight = 1
	// nearWeight is for the genres of the few favourites that a title is closest to. All of them at once would
	// make somebody who likes two kinds of title want both in one.
	nearWeight    = 2
	nearest       = 5
	peopleWeight  = 1.5
	reviewWeight  = 3
	popularWeight = 1
	knownWeight   = 1
	// halfLeads is how much has to lead to a title for it to count half.
	halfLeads = 2
	// waitWeight is taken off for each year that a title isn't out for.
	waitWeight = 2
	// yearsWeight is for each decade that a film is too far from the years that the user watches,
	// up to mostYears.
	yearsWeight = 1
	mostYears   = 3
	// eraWeight is for a show from a year that is nothing like those that the user watches shows from.
	eraWeight = 2
	// eraWidth is how many years apart two shows are and still from about the same time.
	eraWidth = 4
	// sameGenre is taken off for each title in the row with the same main genre.
	sameGenre = 0.3
	// sameLead is taken off for each one that the same title led to, or a single show fills the row.
	sameLead = 0.5
	// ignored is taken off a title that was suggested for a while without an answer.
	ignored = 2
)

// IgnoredAfter is how long a title is suggested for before others take its place.
const IgnoredAfter = 14 * 24 * time.Hour

// newFor is how long a title is new.
const newFor = 18 * 30 * 24 * time.Hour

// The votes are IMDb's, which has many times those of TMDB, and the scores TMDB's, as Plex has no
// count for them. So they say how much a score is worth, and how widely a title is known.
const (
	// minVotes is how many a title needs to be popular, or for its score to be the reason for it.
	minVotes = 2000
	// sureVotes is how many it takes for a score to count for as much as the average does. An
	// average is a little low, as a title that few people know is seldom a find.
	sureVotes   = 20000
	averageFilm = 6.3
	averageShow = 7.0
	// Between these two a title goes from unknown to known by everyone.
	fewVotes  = 1000
	mostVotes = 1000000
)

// These are what most people watch, and what somebody new starts from. The more the user has watched the more
// their own titles say instead, when those are rated lower or less known. See habits.
const (
	leastPicks = 3 // that make a row
	leastLike  = 5 // that a row like a favourite is filled up to
	leastNew   = 6 // of what is popular
	fewestTop  = 10
	soonFor    = 365 * 24 * time.Hour // the longest wait for one that is suggested
	// Films under leastFilm and shows under leastShow are left out, unless leastLeads liked titles
	// lead to one. Nothing makes up for less than worstFilm or worstShow. TMDB rates shows higher.
	leastFilm  = 6.8
	leastShow  = 7.4
	leastLeads = 3
	worstFilm  = 6
	// leastBy is for a film in a row about somebody, as they are the reason for it.
	leastBy   = 6.5
	worstShow = 6.8
	// A film is from a time the user watches when leastNear liked ones are at most yearsApart from it, and
	// one rated classic or better is for any time. With under fewYears of its kind there is too little to
	// tell by, for a show as well.
	yearsApart = 12
	leastNear  = 2
	fewYears   = 5
	classic    = 8
	// A person has a row once this many liked titles have them, as one may be a coincidence.
	leastWith = 2
	// keptFrom is how many of a person's titles the other rows leave for that.
	keptFrom = 5
	// keptLike is how many of the titles that are really like a favourite the other rows leave for that.
	keptLike = 5
	// fewestLike is how many such a row needs, or the next favourite has it.
	fewestLike = 4
	// longAgo is what a title loses for its years, from where it isn't like a favourite whatever Plex says.
	longAgo = 1.5
	// broad is the share of the candidates from which a genre says too little to make two titles alike.
	broad = 0.25
	// once is how much somebody counts who was in just one liked title, next to somebody in several.
	once = 0.25
	// plenty is how many candidates there are before that, or the first rows would be left with too few.
	plenty = 100
	// mostBy is how many titles by one person any other row has.
	mostBy = 2
	// mostAlike is the share of titles of one genre, or that one favourite leads to, after which the others come
	// first in a row that is for finding something else. There's still a row when there are no others.
	mostAlike = 0.25
	tooAlike  = 100
	// nearly is how much of the usual score of a row's first titles another one needs to make the row longer.
	nearly = 0.8
	// topGenres is how many of the user's genres have a row, each with leastWith liked titles.
	topGenres = 3
	// leastAlike is how many titles have to be really like a favourite before others fill up its row.
	leastAlike = 2
	// strong is how much a genre is liked, at least, to be among the usual ones.
	strong = 0.4
	// alike is how much of its genres a title shares with a favourite to be like it.
	alike = 0.5
	// A hidden gem is rated this well by no more than this many people.
	gemScore = 7.5
	gemShow  = 7.8 // TMDB rates shows higher
	gemVotes = 50000
	// usualGem is how much the user likes its genres, unless several liked titles lead to it.
	usualGem = 0.5
	// sureHabits is how many titles of a kind it takes for what the user watches to count for as much as these do.
	sureHabits = 10
	// Nothing is for people over older years above what the user watches, once fewYears titles say who they are for.
	older = 2
)

type ranker struct {
	Input
	only    string             // the genre that every title is to be of, or ""
	genres  map[string]float64 // 1 for the favourite, under 0 for the disliked
	people  map[string]float64
	follows map[string]bool // who made or led several titles that were liked
	directs map[string]bool // who made several of them
	leading map[string]bool // who made or led any of them
	leads   map[Key][]link  // strongest first
	nears   map[Key]float64 // what near returned
	popular map[Key]float64
	usual   []string             // the favourite genres
	share   map[string]float64   // how many of the candidates have a genre, up to 1
	common  map[string]float64   // how much a genre says, less for one that most titles have
	years   []int                // of the films that were liked
	shows   int                  // how many were liked and played
	eras    map[int]float64      // how much the user watches shows from about each year, up to 1
	started map[string]*Taste    // the last film that was watched of a franchise
	first   map[string]time.Time // when the first film of a franchise that the user hasn't seen came out
	ofFilms habits               // what the user's films say to ask of others, and the same for shows
	ofShows habits
	oldest  int // the age that the user watches titles for, or 0 when that isn't known
}

// link is a taste that leads to a title.
type link struct {
	from    *Taste
	weight  float64
	credits bool // whether it's only by the same people, which says little about how alike they are
}

// list is what a row is made from.
type list struct {
	about  string // for the heading
	keys   []Key
	more   []Key  // to fill it up to leastLike with
	had    []Pick // that are in the row already
	score  func(Title) float64
	reason func(Title) string
	fewest int           // how many titles it needs, or 0 for the usual number
	any    bool          // whether it may have titles that are rated low, or from another time
	known  map[Key]Again // what it's from, if not the candidates
	again  bool          // whether the user has seen some of it
	least  float64       // what a title has to score
	ranks  *ranker       // that picks for it, if it's not the one for the other rows
	series bool          // whether it's of series that the user has started
	soon   bool          // whether it's of titles that aren't out yet, of such a series or not
	leaves bool          // whether it leaves some for the other rows when there are few
	genre  string        // of the favourite that it's about, as the next one is about another
	person bool          // whether it's of titles by one person
	spread bool          // whether it's for finding something else: short, and not mostly of one genre or favourite
	holds  int           // the number that titles are kept for it under, or 0
}

// group is a kind of row.
type group struct {
	heading string // %s is what the row is about
	most    int    // rows
	kept    int    // how many of the best titles of each row the others leave alone
	needs   int    // how many candidates there have to be for that, and the most comes last
	lists   func(*ranker) []list
	last    bool // whether it chooses after the others, wherever it is on the page
}

// The rows that are for something other than what suits the user the most.
const (
	WatchAgain  = "Watch it again"
	FilmsToCome = "Films to come"
	ShowsToCome = "Shows to come"
)

// groups are the kinds of row, in the order of the page. One that comes first also chooses first, except for the
// genres, which have plenty and would leave too little for the rows about a favourite.
var groups = []group{
	{heading: "Shows for you", most: 1, lists: one((*ranker).forShows)},
	{heading: "Films for you", most: 1, lists: one((*ranker).films)},
	{heading: "New and popular", most: 1, kept: leastNew, lists: one((*ranker).newAndPopular)},
	{heading: "Next in series", most: 1, lists: one((*ranker).series)},
	{heading: "Ready to watch", most: 1, lists: one((*ranker).ready)},
	{heading: "Pick up again", most: 1, lists: one(func(r *ranker) list { return again(r.PickUp) })},
	{heading: WatchAgain, most: 1, lists: one(func(r *ranker) list { return again(r.Rewatch) })},
	{heading: "%s for you", most: topGenres, lists: (*ranker).favouriteGenres, last: true},
	{heading: "More like %s", most: 3, kept: keptLike, needs: plenty, lists: (*ranker).becauseWatched},
	{heading: "More from %s", most: 3, kept: keptFrom, lists: (*ranker).moreFrom},
	{heading: "Gems you missed", most: 1, lists: one((*ranker).gems)},
	{heading: "A bit different", most: 1, kept: 6, lists: one((*ranker).different)},
	{heading: FilmsToCome, most: 1, lists: one(func(r *ranker) list { return r.toCome(true) })},
	{heading: ShowsToCome, most: 1, lists: one(func(r *ranker) list { return r.toCome(false) })},
}

func one(f func(*ranker) list) func(*ranker) []list {
	return func(r *ranker) []list { return []list{f(r)} }
}

// Build makes the rows, of at most n titles each before they grow. A title is in one row at most. Rows with too
// little to show are left out.
func Build(in Input, n int) []Row { return newRanker(in).build(n, "") }

// GenreNames are the genres that the page can be filtered by. They are the same for everybody.
var GenreNames = []string{"Action", "Anime", "Comedy", "Crime", "Drama", "Fantasy", "Horror", "Romance", "Sci-Fi", "Thriller"}

// Genres makes the rows again for each genre, from every candidate and what was found of it, as the
// rows for all genres have too few of any one.
func Genres(in Input, n int) []Genre {
	var out []Genre
	for _, name := range GenreNames {
		out = append(out, Genre{name, newRanker(in.of(name)).build(n, name)})
	}
	return out
}

// of adds what was found of a genre to the candidates.
func (in Input) of(genre string) Input {
	in.Titles = maps.Clone(in.Titles)
	var popular []Key
	for _, t := range in.Found[genre] {
		if _, ok := in.Titles[t.Key]; !ok {
			in.Titles[t.Key] = t
		}
		popular = append(popular, t.Key)
	}
	in.Popular = append(popular, in.Popular...)
	return in
}

// build makes the rows, with only titles of a genre unless it's "". Then a row needs just one.
func (r *ranker) build(n int, genre string) []Row {
	r.only = genre
	used := map[Key]bool{}
	lists := make([][]list, len(groups))
	kept := map[Key]int{} // the list that a title is kept for
	keeps, holds := map[Key]bool{}, 0
	for i, g := range groups {
		lists[i] = g.lists(r)
	}
	order := make([]int, len(groups))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(groups[a].needs, groups[b].needs) })
	for _, i := range order {
		g, made := groups[i], 0
		byTurn(lists[i], func(l *list) bool {
			if genre != "" {
				l.fewest = 1
				other := func(k Key) bool {
					return !slices.Contains(r.Titles[k].Genres, genre) && !slices.Contains(l.known[k].Genres, genre)
				}
				l.keys, l.more = slices.DeleteFunc(l.keys, other), slices.DeleteFunc(l.more, other)
			}
			if g.kept == 0 || made == g.most || len(r.Titles) < g.needs {
				return false
			}
			least := cmp.Or(l.fewest, leastPicks)
			if l.person {
				least = leastPicks // for a genre too, as most people have one title in it
			}
			picks := r.pick(*l, keeps, g.kept)
			if short := g.kept - len(picks); short > 0 && len(l.more) > 0 && len(picks) >= leastAlike {
				picks = r.fill(*l, picks, keeps, short)
			}
			if len(picks) < least {
				return false // there won't be a row to keep them for
			}
			made++
			holds++
			l.holds = holds
			for _, p := range picks {
				kept[p.Key], keeps[p.Key] = holds, true
			}
			return true
		})
		// The rows that titles are kept for come before those that may have too few.
		slices.SortStableFunc(lists[i], func(a, b list) int { return cmp.Compare(min(b.holds, 1), min(a.holds, 1)) })
	}
	rows := make([][]Row, len(groups))
	var grow []growing
	slices.SortStableFunc(order, func(a, b int) int {
		turn := func(i int) int {
			if groups[i].last {
				return i + len(groups)
			}
			return i
		}
		return cmp.Compare(turn(a), turn(b))
	})
	for _, i := range order {
		g, made := groups[i], 0
		byTurn(lists[i], func(l *list) bool {
			if made == g.most {
				return false
			}
			others := func(k Key) bool {
				at, ok := kept[k]
				return ok && at != l.holds
			}
			l.keys, l.more = slices.DeleteFunc(l.keys, others), slices.DeleteFunc(l.more, others)
			whole, most := *l, n
			if l.leaves {
				most = min(n, max(len(l.keys)/3, fewestTop))
			}
			if l.spread && genre == "" {
				most = max(n/2, leastPicks) // as the more there are to choose from, the less the last ones fit
			}
			picks := cmp.Or(l.ranks, r).pick(*l, used, most)
			if short := min(leastLike, most) - len(picks); short > 0 && len(l.more) > 0 && len(picks) >= leastAlike {
				picks = r.fill(*l, picks, used, short)
			}
			if short := most - len(picks); short > 0 && genre != "" && l.leaves {
				// It was asked for, so one that is rated lower or liked less is better than a gap.
				l.any, l.more = true, l.keys
				picks = r.fill(*l, picks, used, short)
			}
			if len(picks) < cmp.Or(l.fewest, leastPicks) {
				return false
			}
			for _, p := range picks {
				used[p.Key] = true
			}
			rows[i] = append(rows[i], Row{strings.ReplaceAll(g.heading, "%s", l.about), picks})
			if !l.spread { // which is short on purpose
				grow = append(grow, growing{i, len(rows[i]) - 1, whole})
			}
			made++
			return true
		})
	}
	r.grow(rows, grow, used)
	return slices.Concat(rows...)
}

// growing is a row that can get longer, by its group and place in that, with what it's made from.
type growing struct {
	group, row int
	list
}

// grow adds what suits a row nearly as well as what it has. The rows take turns, or the first would have it all.
func (r *ranker) grow(rows [][]Row, grow []growing, used map[Key]bool) {
	more := make([][]Pick, len(grow))
	for i, g := range grow {
		more[i] = r.others(g.list, rows[g.group][g.row].Picks, used)
	}
	for left := true; left; {
		left = false
		for i, g := range grow {
			row := &rows[g.group][g.row]
			for len(more[i]) > 0 && used[more[i][0].Key] {
				more[i] = more[i][1:]
			}
			if len(more[i]) == 0 || len(row.Picks) >= r.Longest {
				continue
			}
			row.Picks, used[more[i][0].Key], more[i], left = append(row.Picks, more[i][0]), true, more[i][1:], true
		}
	}
}

// others returns what a row can get longer with, the best first.
func (r *ranker) others(l list, picks []Pick, used map[Key]bool) []Pick {
	if len(picks) >= r.Longest {
		return nil
	}
	var scores []float64
	for _, p := range picks {
		scores = append(scores, l.score(p.Title))
	}
	slices.Sort(scores)
	l.least = nearly * scores[len(scores)/2]
	l.more = l.keys
	return r.without(l, picks, used, len(l.keys))
}

// byTurn tries each list for a row. One about a favourite of a genre that has a row already comes after those of
// other genres, so that the rows have as many as the user likes.
func byTurn(lists []list, try func(*list) bool) {
	had := map[string]bool{}
	var later []*list
	for i := range lists {
		l := &lists[i]
		if had[l.genre] {
			later = append(later, l)
		} else if try(l) && l.genre != "" {
			had[l.genre] = true
		}
	}
	for _, l := range later {
		try(l)
	}
}

// fill adds up to n to the picks of a list.
func (r *ranker) fill(l list, picks []Pick, used map[Key]bool, n int) []Pick {
	return append(picks, r.without(l, picks, used, n)...)
}

// without picks up to n of what else a list has, next to what was picked.
func (r *ranker) without(l list, picks []Pick, used map[Key]bool, n int) []Pick {
	l.keys = slices.DeleteFunc(slices.Clone(l.more), func(k Key) bool {
		return slices.ContainsFunc(picks, func(p Pick) bool {
			return p.Key == k || p.Franchise != "" && p.Franchise == r.Titles[k].Franchise
		})
	})
	l.had = picks
	return cmp.Or(l.ranks, r).pick(l, used, n)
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

func (r *ranker) forShows() list {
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
	known := map[Key]Again{}
	for k, t := range r.Library {
		switch {
		case t.Franchise != "" && t.Released.After(first[t.Franchise]):
		case r.Listed[k]:
			known[k] = Again{t, "On your watchlist", r.score(t) + leadWeight, true}
		default:
			known[k] = Again{t, r.why(t), r.score(t), true}
		}
	}
	return ofKnown(known)
}

func again(known map[Key]Again) list {
	l := ofKnown(known)
	l.again = true
	return l
}

func ofKnown(known map[Key]Again) list {
	return list{
		keys: slices.SortedFunc(maps.Keys(known), byKey), any: true, known: known,
		score:  func(t Title) float64 { return known[t.Key].Value },
		reason: func(t Title) string { return known[t.Key].Reason },
	}
}

// vague are the genres that nearly everything has or that only say how it's made, the vaguest last.
var vague = []string{"Adventure", "Animation", "Drama"}

// genreOf returns the genre that a title is the most, or "" when it has none. Anime says more than what it's about,
// and otherwise it's the first that isn't vague.
func genreOf(t Title) string {
	if slices.Contains(t.Genres, "Anime") {
		return "Anime"
	}
	if i := slices.IndexFunc(t.Genres, func(g string) bool { return !slices.Contains(vague, g) }); i >= 0 {
		return t.Genres[i]
	}
	for _, g := range vague {
		if slices.Contains(t.Genres, g) {
			return g
		}
	}
	return ""
}

// TopGenres returns the genres that have a row of their own, the most watched first. They can be any.
func TopGenres(in Input) []string {
	tops := newRanker(in).topOnes()
	return tops[:min(len(tops), topGenres)]
}

// topOnes returns the genres that the user watches, the most first.
func (r *ranker) topOnes() []string {
	likes, titles := map[string]float64{}, map[string]map[string]bool{}
	for _, t := range r.Tastes {
		g := genreOf(t.Title)
		if g == "" || !t.played() {
			continue
		}
		likes[g] += t.Weight(r.Now)
		if titles[g] == nil {
			titles[g] = map[string]bool{}
		}
		titles[g][t.Name] = true
	}
	maps.DeleteFunc(likes, func(g string, _ float64) bool { return len(titles[g]) < leastWith })
	return slices.SortedFunc(maps.Keys(likes), func(a, b string) int {
		return cmp.Or(cmp.Compare(likes[b], likes[a]), cmp.Compare(a, b))
	})
}

// favouriteGenres is a list for each genre that the user watches the most, with what was found of it as well.
func (r *ranker) favouriteGenres() []list {
	if r.only != "" {
		return nil // the page has only that one
	}
	var out []list
	for _, g := range r.topOnes() {
		of := newRanker(r.of(g))
		of.only = g
		out = append(out, list{about: g, ranks: of, score: of.score, reason: of.why, keys: of.all(func(t Title) bool { return genreOf(t) == g })})
	}
	return out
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
	return list{spread: true, score: func(t Title) float64 { return r.score(t) - knownWeight*r.known(t) }, reason: r.why, keys: r.all(func(t Title) bool {
		h := r.habits(t)
		return t.Score >= h.gem && float64(t.Votes) >= h.minVotes && float64(t.Votes) <= h.gemVotes && (r.liked(t) >= leastWith || r.genre(t) >= usualGem)
	})}
}

// role says what a person did in a title.
func (p Person) role() string {
	if p.Maker {
		return "From " + p.Name
	}
	return "With " + p.Name
}

// moreFrom is a list for each person in what was liked, directors first and then the most liked.
func (r *ranker) moreFrom() []list {
	var names []string
	for name, liked := range r.people {
		if r.follows[name] && liked > 0 {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		if r.directs[a] != r.directs[b] {
			if r.directs[a] {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(r.people[b], r.people[a]), cmp.Compare(a, b))
	})
	var out []list
	for _, name := range names {
		has := func(p Person) bool { return p.Name == name && !p.Minor }
		out = append(out, list{
			about: name, person: true, score: r.score, keys: r.all(func(t Title) bool { return slices.ContainsFunc(t.People, has) }),
			reason: func(t Title) string { return t.People[slices.IndexFunc(t.People, has)].role() },
		})
	}
	return out
}

// becauseWatched is a list for each favourite, the most liked first. Two by one name, such as a show and its
// revival, share theirs.
func (r *ranker) becauseWatched() []list {
	var out []list
	at := map[string]int{}
	for _, taste := range r.favourites() {
		i, ok := at[taste.Name]
		if !ok {
			i = len(out)
			at[taste.Name] = i
			out = append(out, list{about: taste.Name, genre: genreOf(taste.Title), fewest: fewestLike, score: r.score, reason: func(t Title) string { return r.reason(t, taste) }})
		}
		l := &out[i]
		var more []Key
		for _, x := range taste.Leads {
			switch t := r.Titles[x.Key]; {
			case !x.Credits && r.like(t, taste):
				l.keys = append(l.keys, x.Key)
			case x.Credits && sameFormat(t, taste) && r.shared(t, taste) >= alike && slices.ContainsFunc(t.People, taste.sharesWith):
				more = append(more, x.Key)
			}
		}
		more = append(more, r.all(func(t Title) bool { return r.closeTo(t, taste) })...)
		// Of those that Plex doesn't call similar, only the ones by somebody the user follows surely are.
		for _, k := range more {
			if t := r.Titles[k]; r.shared(t, taste) >= alike && slices.ContainsFunc(t.People, func(p Person) bool { return r.follows[p.Name] && !p.Minor && taste.led(p) }) {
				l.keys = append(l.keys, k)
			}
		}
		l.more = append(l.more, more...)
	}
	return out
}

// formats are the genres that say what a show is rather than what it's about. Plex calls a talk show
// similar to a comedy.
var formats = []string{"Talk", "Game Show", "Reality", "News", "Variety", "Sketch"}

// like reports whether a title that Plex calls similar to one that was liked has more in common with
// it than a genre that most have, or than being on the same list. Plex also lists what is from long before.
func (r *ranker) like(t Title, to *Taste) bool {
	genres := both(t.Genres, to.Genres)
	if drawn(t) { // which says how it's made, and not what it's about
		genres = slices.DeleteFunc(genres, func(g string) bool { return slices.Contains(drawing, g) })
	}
	same := len(genres) > 1
	if len(r.Titles) >= plenty { // or there are too few to tell how many have a genre
		same = slices.ContainsFunc(genres, func(g string) bool { return r.share[g] < broad })
	}
	return sameFormat(t, to) && drawn(t) == drawn(to.Title) && r.tooFar(t) < longAgo && (same || r.liked(t) > 1 && len(genres) > 0 || slices.ContainsFunc(t.People, to.sharesWith))
}

var drawing = []string{"Animation", "Anime"}

func drawn(t Title) bool { return len(both(t.Genres, drawing)) > 0 }

func sameFormat(t Title, to *Taste) bool {
	of := both(t.Genres, formats)
	return len(of) == 0 || len(both(of, to.Genres)) > 0
}

// closeTo reports whether a title is well rated and shares its genres and somebody who made or led it with one that was liked,
// though Plex doesn't say that it's similar. It lists only about ten for each. A genre alone says too little.
func (r *ranker) closeTo(t Title, to *Taste) bool {
	if t.Kind != to.Kind || !sameFormat(t, to) || rating(t) <= min(average(t), r.habits(t).least) {
		return false
	}
	return drawn(t) == drawn(to.Title) && r.tooFar(t) < longAgo && r.shared(t, to) >= alike && slices.ContainsFunc(t.People, func(p Person) bool { return !p.Minor && to.led(p) && to.sharesWith(p) })
}

// shared is how much of their genres two titles share, up to 1. Rarer ones count for more.
func (r *ranker) shared(t Title, to *Taste) float64 {
	shared, all := 0.0, 0.0
	for _, g := range t.Genres {
		says := r.common[g]
		all += says
		if slices.Contains(to.Genres, g) {
			shared += says
		}
	}
	for _, g := range to.Genres {
		if !slices.Contains(t.Genres, g) {
			all += cmp.Or(r.common[g], 1)
		}
	}
	return shared / max(all, math.SmallestNonzeroFloat64)
}

// sharesWith reports whether a person being in both makes another title like this one. The same voice says nothing,
// so for what is drawn they have to have made both.
func (t Title) sharesWith(p Person) bool {
	return slices.ContainsFunc(t.People, func(o Person) bool { return o.Name == p.Name && (!drawn(t) || o.Maker && p.Maker) })
}

// led reports whether a person made a title or had a leading role in it.
func (t Title) led(p Person) bool {
	return slices.ContainsFunc(t.People, func(o Person) bool { return o.Name == p.Name && !o.Minor })
}

// followed reports whether the user liked several titles that somebody made or led, who did so here too.
func (r *ranker) followed(p Person) bool {
	return !p.Minor && r.follows[p.Name] && r.people[p.Name] > 0
}

// newAndPopular is the half of what is new and popular that suits the user the most, of the films and of the
// shows, as one would leave out the other.
func (r *ranker) newAndPopular() list {
	l := list{reason: r.why, score: func(t Title) float64 { return r.score(t) + r.popular[t.Key] }}
	for _, k := range r.Popular {
		if t := r.Titles[k]; r.out(t) && r.Now.Sub(t.Released) < newFor && float64(t.Votes) >= r.habits(t).minVotes && (r.genre(t) >= 0 || r.only != "") && r.fits(t) && !slices.Contains(l.keys, k) {
			l.keys = append(l.keys, k)
		}
	}
	slices.SortStableFunc(l.keys, func(a, b Key) int { return cmp.Compare(l.score(r.Titles[b]), l.score(r.Titles[a])) })
	left := map[string]int{}
	for _, k := range l.keys {
		left[k.Kind]++
	}
	for kind, n := range left {
		left[kind] = max((n+1)/2, leastNew/len(left))
	}
	l.keys = slices.DeleteFunc(l.keys, func(k Key) bool { left[k.Kind]--; return left[k.Kind] < 0 })
	return l
}

// toCome is the films or shows that aren't out yet and match the user's taste, as there are hardly any
// votes to go by.
func (r *ranker) toCome(films bool) list {
	of := func(t Title) float64 {
		if last := r.started[t.Franchise]; last != nil {
			return last.Weight(r.Now)
		}
		return 0
	}
	return list{
		soon: true, any: true, fewest: 1,
		keys: r.all(func(t Title) bool {
			known := slices.ContainsFunc(t.People, func(p Person) bool { return !p.Minor && r.leading[p.Name] && r.people[p.Name] > 0 })
			return t.film() == films && r.soon(t) && (of(t) > 0 || r.only != "" || r.genre(t) >= 0 && (r.lead(t) > 0 || known || r.genre(t) >= strong))
		}),
		score: func(t Title) float64 {
			return leadWeight*(of(t)+r.lead(t)) + 2*genreWeight*r.genre(t) + peopleWeight*r.person(t) - waitWeight*float64(t.Released.Sub(r.Now))/float64(soonFor)
		},
		reason: func(t Title) string {
			if last := r.started[t.Franchise]; last != nil {
				return "The same series as " + last.Name
			}
			return r.why(t)
		},
	}
}

// different is well-rated titles outside the favourite genres, which something liked still leads to.
func (r *ranker) different() list {
	tops := r.topOnes()
	tops = tops[:min(len(tops), topGenres)]
	return list{spread: true, reason: r.why, score: func(t Title) float64 { return review(t) + r.lead(t) - r.tooFar(t)/reviewWeight }, keys: r.all(func(t Title) bool {
		// Nearly everything is also a drama, so sharing a lesser genre is fine, but not the favourite.
		h := r.habits(t)
		return float64(t.Votes) >= h.minVotes && t.Score >= min(h.gem, gemScore) && !r.tooOld(t) && r.genre(t) >= 0 && r.linked(t) && !r.again(t) && !slices.Contains(tops, genreOf(t)) && !slices.Contains(r.usual, mainGenre(t)) && (len(r.usual) == 0 || r.share[r.usual[0]] > broad || !slices.Contains(t.Genres, r.usual[0]))
	})}
}

func newRanker(in Input) *ranker {
	r := &ranker{Input: in, genres: map[string]float64{}, people: map[string]float64{}, follows: map[string]bool{}, directs: map[string]bool{}, leading: map[string]bool{}, share: map[string]float64{}, common: map[string]float64{}, eras: map[int]float64{}, started: map[string]*Taste{}, first: map[string]time.Time{}, leads: map[Key][]link{}, nears: map[Key]float64{}, popular: map[Key]float64{}}
	// The names of the liked titles that each person led or made. A remake with the same name says nothing more.
	led, directed := map[string]map[string]bool{}, map[string]map[string]bool{}
	add := func(to map[string]map[string]bool, person, title string) int {
		if to[person] == nil {
			to[person] = map[string]bool{}
		}
		to[person][title] = true
		return len(to[person])
	}
	for i := range in.Tastes {
		t := &in.Tastes[i]
		w := t.Weight(in.Now)
		for _, g := range t.Genres {
			r.genres[g] += w
		}
		for _, p := range t.People {
			r.people[p.Name] += w
			if w > 0 && !p.Minor {
				r.leading[p.Name] = true
			}
			if t.played() && !p.Minor {
				r.follows[p.Name] = add(led, p.Name, t.Name) >= leastWith
				if p.Maker {
					r.directs[p.Name] = add(directed, p.Name, t.Name) >= leastWith
				}
			}
		}
		for _, l := range t.Leads {
			r.leads[l.Key] = append(r.leads[l.Key], link{t, w * l.Strength, l.Credits})
		}
		if t.played() && t.Year > 0 {
			if t.film() {
				r.years = append(r.years, t.Year)
			} else {
				r.shows++
				for y := t.Year - 5*eraWidth; y <= t.Year+5*eraWidth; y++ {
					apart := float64(y-t.Year) / eraWidth
					r.eras[y] += w * math.Exp(-apart*apart/2)
				}
			}
		}
		if last := r.started[t.Franchise]; t.Franchise != "" && t.played() && (last == nil || t.Released.After(last.Released)) {
			r.started[t.Franchise] = t
		}
	}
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
	for _, w := range r.eras {
		most = max(most, w)
	}
	for y := range r.eras {
		r.eras[y] /= most
	}
	most = 0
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
	r.learnHabits()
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
	genre := r.genre(t)
	if genre < 0 {
		genre *= 2 // what was turned down isn't part of near
	}
	return leadWeight*r.lead(t) + genreWeight*genre + nearWeight*r.near(t) + peopleWeight*r.person(t) + reviewWeight*review(t) + popularWeight*r.popular[t.Key] + knownWeight*r.known(t) - r.tooFar(t)
}

// enough brings a sum under 1, so that the first few that add to it count the most.
func enough(sum, half float64) float64 { return sum / (math.Abs(sum) + half) }

func (r *ranker) lead(t Title) float64 {
	sum := 0.0
	for _, l := range r.leads[t.Key] {
		sum += l.weight
	}
	return enough(sum, halfLeads)
}

// near is how much a title has the genres of the favourites that it's closest to.
func (r *ranker) near(t Title) float64 {
	if out, ok := r.nears[t.Key]; ok {
		return out
	}
	var best []float64
	for i := range r.Tastes {
		if x := &r.Tastes[i]; x.Like > 0 && x.Kind == t.Kind {
			best = append(best, r.shared(t, x)*x.Weight(r.Now))
		}
	}
	slices.SortFunc(best, func(a, b float64) int { return cmp.Compare(b, a) })
	sum := 0.0
	for _, v := range best[:min(len(best), nearest)] {
		sum += v
	}
	r.nears[t.Key] = enough(sum, 1)
	return r.nears[t.Key]
}

// genre is from -1 to 1. A genre that few titles have says more than one that most do.
func (r *ranker) genre(t Title) float64 {
	sum, most := 0.0, 0.0
	for _, g := range t.Genres {
		says := cmp.Or(r.common[g], 1)
		likes := r.genres[g]
		if g == r.only {
			likes = max(likes, 0) // it was asked for
		}
		sum += says * likes
		most += says
	}
	return sum / max(most, math.SmallestNonzeroFloat64)
}

// again reports whether a title is another version of one that was watched.
func (r *ranker) again(t Title) bool {
	return slices.ContainsFunc(r.Tastes, func(o Taste) bool { return o.played() && strings.EqualFold(o.Name, t.Name) })
}

// linked reports whether something that was watched and liked leads to a title.
func (r *ranker) linked(t Title) bool { return r.liked(t) > 0 }

func (r *ranker) liked(t Title) int {
	n := 0
	for _, l := range r.leads[t.Key] {
		if l.from.played() && !l.credits {
			n++
		}
	}
	return n
}

// out reports whether a title can be watched yet.
func (r *ranker) out(t Title) bool { return !t.Released.IsZero() && !t.Released.After(r.Now) }

// fits reports whether a title is good enough to suggest.
func (r *ranker) fits(t Title) bool {
	return !r.bad(t) && !r.tooOld(t) && (t.Score == 0 || t.Score >= r.habits(t).least || r.liked(t) >= leastLeads)
}

// bad reports whether a title is rated so low that nothing makes up for it.
func (r *ranker) bad(t Title) bool { return t.Score > 0 && t.Score < r.habits(t).worst }

// tooOld reports whether a title is for older people than what the user watches.
func (r *ranker) tooOld(t Title) bool { return r.oldest > 0 && t.Age > r.oldest+older }

// habits are what the user's own titles of a kind say to ask of others.
type habits struct {
	least, worst, gem  float64 // scores
	minVotes, gemVotes float64
	known              float64 // how widely known they are, up to 1
}

func (r *ranker) habits(t Title) habits {
	if t.film() {
		return r.ofFilms
	}
	return r.ofShows
}

// learnHabits never asks for more than what most people watch, as a taste for the best is no reason to hide what is good.
func (r *ranker) learnHabits() {
	var ages []int
	of := func(films bool, h habits) habits {
		var scores, votes, fame []float64
		for _, t := range r.Tastes {
			if !t.played() || t.film() != films {
				continue
			}
			if t.Age > 0 {
				ages = append(ages, t.Age)
			}
			if t.Score > 0 && t.Votes > 0 {
				scores, votes, fame = append(scores, t.Score), append(votes, math.Log(float64(t.Votes))), append(fame, known(t.Title))
			}
		}
		if len(scores) == 0 {
			return h
		}
		toward := func(usual float64, own []float64, part float64) float64 {
			slices.Sort(own)
			n := float64(len(own))
			return min(usual, (usual*sureHabits+own[int(part*(n-1))]*n)/(sureHabits+n))
		}
		return habits{
			least: toward(h.least, scores, 0.25), worst: toward(h.worst, scores, 0.1), gem: toward(h.gem, scores, 0.5),
			minVotes: math.Exp(toward(math.Log(h.minVotes), votes, 0.1)), gemVotes: math.Exp(toward(math.Log(h.gemVotes), votes, 0.25)),
			known: toward(h.known, fame, 0.5),
		}
	}
	r.ofFilms = of(true, habits{leastFilm, worstFilm, gemScore, minVotes, gemVotes, 1})
	r.ofShows = of(false, habits{leastShow, worstShow, gemShow, minVotes, gemVotes, 1})
	if len(ages) >= fewYears {
		slices.Sort(ages)
		r.oldest = ages[len(ages)-leastWith] // one may be a coincidence
	}
}

// tooFar is what a title loses for being from years that the user doesn't watch.
func (r *ranker) tooFar(t Title) float64 {
	if !t.film() {
		if t.Year == 0 || r.shows < fewYears {
			return 0
		}
		return eraWeight * (1 - r.eras[t.Year])
	}
	var apart []int
	for _, y := range r.years {
		apart = append(apart, max(y-t.Year, t.Year-y))
	}
	if t.Year == 0 || len(apart) < fewYears || t.Score >= classic && float64(t.Votes) >= r.habits(t).minVotes {
		return 0
	}
	slices.Sort(apart)
	return min(max(float64(apart[leastNear-1]-yearsApart), 0)/10*yearsWeight, mostYears)
}

// soon reports whether a title comes out within soonFor.
func (r *ranker) soon(t Title) bool {
	return t.Released.After(r.Now) && t.Released.Sub(r.Now) < soonFor
}

// inTurn reports whether a list may have a title, by which films of its franchise the user has seen.
func (r *ranker) inTurn(l list, t Title) bool {
	if l.soon {
		_, behind := r.first[t.Franchise]
		return t.Franchise == "" || !behind
	}
	return r.next(t) && l.series == (r.started[t.Franchise] != nil)
}

// next reports whether a title is the first of its franchise that the user hasn't seen.
func (r *ranker) next(t Title) bool {
	return t.Franchise == "" || !t.Released.After(r.first[t.Franchise])
}

func (r *ranker) person(t Title) float64 {
	sum := 0.0
	for _, p := range t.People {
		if likes := r.people[p.Name]; likes < 0 || r.followed(p) {
			sum += likes
		} else {
			sum += likes * once
		}
	}
	return enough(sum, 1)
}

// review is from 0 to 1.
func review(t Title) float64 { return min(max((rating(t)-5)/3.5, 0), 1) }

func average(t Title) float64 {
	if t.film() {
		return averageFilm
	}
	return averageShow
}

// rating is the score of a title, closer to the average the fewer votes there are.
func rating(t Title) float64 {
	votes := float64(t.Votes)
	if t.Score == 0 {
		votes = 0
	}
	return (t.Score*votes + average(t)*sureVotes) / (votes + sureVotes)
}

// known is from 0 to 1, for how many people know a title. Most of what people watch is well known.
func known(t Title) float64 {
	return min(max(math.Log(float64(max(t.Votes, 1))/fewVotes)/math.Log(mostVotes/fewVotes), 0), 1)
}

// known is from 0 to 1, for how close a title comes to being as widely known as what the user watches.
func (r *ranker) known(t Title) float64 { return min(known(t)/max(r.habits(t).known, 0.1), 1) }

// pick takes the best titles, one at a time so that each makes others like it less likely.
func (r *ranker) pick(l list, used map[Key]bool, n int) []Pick {
	type scored struct {
		Title
		score float64
	}
	var left []scored
	seen := map[Key]bool{}
	known := l.known != nil
	for _, k := range l.keys {
		t, ok := r.Titles[k]
		if known {
			t, ok = l.known[k].Title, true
		}
		if !ok || used[k] || seen[k] || l.soon != r.soon(t) || !l.soon && !r.out(t) || !known && !r.inTurn(l, t) || !l.any && !r.fits(t) && (!l.person || !t.film() || t.Score < r.ofFilms.least-leastFilm+leastBy) || !known && (r.tooOld(t) || !l.soon && r.bad(t)) {
			continue
		}
		seen[k] = true
		score := l.score(t)
		if at, ok := r.Shown[k]; ok && r.Now.Sub(at) > IgnoredAfter {
			score -= ignored
		}
		if score >= l.least || l.least <= 0 {
			left = append(left, scored{t, score})
		}
	}
	genres, kinds := map[string]int{}, map[string]int{}
	leads := map[*Taste]int{}
	alikes := max(int(mostAlike*float64(n)), leastWith)
	by := map[string]int{}
	count := func(t Title) {
		for _, p := range t.People {
			if !p.Minor {
				by[p.Name]++
			}
		}
	}
	for _, p := range l.had {
		count(p.Title)
	}
	enoughBy := func(t Title) bool {
		return !l.person && slices.ContainsFunc(t.People, func(p Person) bool { return !p.Minor && by[p.Name] >= mostBy })
	}
	left = slices.DeleteFunc(left, func(s scored) bool { return enoughBy(s.Title) })
	var out []Pick
	for len(out) < n && len(left) > 0 {
		value := func(s scored) float64 {
			out := s.score - sameGenre*float64(genres[mainGenre(s.Title)]) - sameLead*float64(leads[r.mainLead(s.Title)])
			if l.spread && (r.only == "" && kinds[genreOf(s.Title)] >= alikes || leads[r.mainLead(s.Title)] >= alikes) {
				out -= tooAlike
			}
			return out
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
		out = append(out, Pick{t, l.reason(t), l.known[t.Key].Ready, l.again})
		genres[mainGenre(t)]++
		if from := r.mainLead(t); from != nil {
			leads[from]++
		}
		count(t)
		kinds[genreOf(t)]++
		left = slices.DeleteFunc(left, func(s scored) bool {
			return s.Key == t.Key || enoughBy(s.Title) || t.Franchise != "" && s.Franchise == t.Franchise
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
	} else if also := r.likeBoth(t, row); also != "" {
		return also
	}
	if s := r.knownFor(t, row); s != "" {
		return s
	}
	if row != nil {
		return "Similar to " + row.Name
	}
	best := ""
	for _, g := range t.Genres {
		if r.genres[g] > 0.2 && r.genres[g]*r.common[g] > r.genres[best]*r.common[best] {
			best = g
		}
	}
	if r.genres[r.only] > 0 && slices.Contains(t.Genres, r.only) {
		best = r.only // the row is about that one
	}
	switch {
	case best != "":
		return "For your taste in " + strings.ToLower(best)
	case r.popular[t.Key] > 0:
		return "Popular right now"
	}
	return r.rated(t)
}

// likeBoth names the favourite that a row is about with another that leads to a title, if any.
func (r *ranker) likeBoth(t Title, row *Taste) string {
	for _, l := range r.leads[t.Key] {
		if !l.credits && l.weight > 0 && l.from.played() && l.from.Name != row.Name {
			return "Like " + and([]string{row.Name, l.from.Name})
		}
	}
	return ""
}

func (r *ranker) because(t Title) string {
	links := slices.DeleteFunc(slices.Clone(r.leads[t.Key]), func(l link) bool { return l.credits })
	if len(links) == 0 || links[0].weight <= 0 {
		return ""
	}
	first := links[0].from
	switch first.How {
	case Listed:
		return "Like " + first.Name + ", on your watchlist"
	case Kept:
		return "Like " + first.Name + ", in your library"
	}
	names := []string{first.Name}
	if first.Name == t.Name && first.Year > 0 {
		names[0] = fmt.Sprintf("%s (%d)", first.Name, first.Year)
	}
	// Two titles can have one name.
	for _, l := range links[1:] {
		if l.weight > 0 && !l.from.How.Unseen() && l.from.Name != first.Name {
			names = append(names, l.from.Name)
			break
		}
	}
	return "Because you watched " + and(names)
}

// knownFor names the person in it who the user has liked most, or anyone who made or was in row. It
// leaves out the small parts, as few people know who had those.
func (r *ranker) knownFor(t Title, row *Taste) string {
	var best Person
	for _, p := range t.People {
		if p.Minor || !r.leading[p.Name] {
			continue
		}
		if row != nil {
			if best.Name == "" && row.led(p) {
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

func (r *ranker) rated(t Title) string {
	if float64(t.Votes) < r.habits(t).minVotes || t.Score == 0 {
		return "Something you may have missed"
	}
	return fmt.Sprintf("Rated %.1f on TMDB", t.Score)
}

func both(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(x string) bool { return !slices.Contains(b, x) })
}

func and(names []string) string { return strings.Join(names, " and ") }
