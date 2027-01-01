package feed

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

func key(id string) Key { return Key{Kind: "movie", ID: id} }

// title is a good film from years ago, in one genre.
func title(id, genre string) Title {
	return Title{Key: key(id), Name: id, Year: 2021, Released: now.AddDate(-5, 0, 0), Genres: []string{genre}, Score: 7.5, Votes: 5000}
}

func watched(id, genre string, daysAgo int, leads ...string) Taste {
	t := Taste{Title: title(id, genre), How: Watched, Like: 1, At: now.AddDate(0, 0, -daysAgo)}
	for _, l := range leads {
		t.Leads = append(t.Leads, Lead{Key: key(l), Strength: 1})
	}
	return t
}

func build(tastes []Taste, popular []string, titles ...Title) map[string][]string {
	in := input(tastes, titles...)
	for _, p := range popular {
		in.Popular = append(in.Popular, key(p))
	}
	return made(in, 4)
}

func input(tastes []Taste, titles ...Title) Input {
	in := Input{Now: now, Tastes: tastes, Titles: map[Key]Title{}}
	for _, t := range titles {
		in.Titles[t.Key] = t
	}
	return in
}

func made(in Input, n int) map[string][]string {
	rows := map[string][]string{}
	for _, r := range Build(in, n) {
		for _, p := range r.Picks {
			rows[r.Heading] = append(rows[r.Heading], p.ID)
			rows["reason "+p.ID] = []string{p.Reason}
		}
	}
	return rows
}

func order(t *testing.T, rows map[string][]string, heading string, want ...string) {
	t.Helper()
	if !slices.Equal(rows[heading], want) {
		t.Errorf("%s: got %v, want %v", heading, rows[heading], want)
	}
}

const top = "Films for you"

func by(name string, t Taste) Taste {
	t.People = append(t.People, Person{Name: name, Maker: true})
	return t
}

func TestRanks(t *testing.T) {
	change := func(x Title, f func(*Title)) Title { f(&x); return x }
	for name, tc := range map[string]struct {
		tastes []Taste
		titles []Title
		want   []string
	}{
		"more liked titles lead to it": {
			[]Taste{watched("x", "Drama", 1, "a", "b"), watched("y", "Drama", 1, "b", "c"), watched("z", "Drama", 1, "b", "c")},
			[]Title{title("a", "Drama"), title("b", "Drama"), title("c", "Drama")},
			[]string{"b", "c", "a"},
		},
		"recent ones count for more": {
			[]Taste{watched("x", "Drama", 700, "a"), watched("y", "Drama", 200, "b"), watched("z", "Drama", 1, "c")},
			[]Title{title("a", "Drama"), title("b", "Drama"), title("c", "Drama")},
			[]string{"c", "b", "a"},
		},
		"few votes say little": {
			[]Taste{watched("x", "Drama", 1, "a", "b", "c")},
			[]Title{change(title("a", "Drama"), func(x *Title) { x.Score, x.Votes = 10, 3 }), title("b", "Drama"), change(title("c", "Drama"), func(x *Title) { x.Score = 6.8 })},
			[]string{"b", "c", "a"},
		},
		"shared people": {
			[]Taste{by("Marsh", watched("x", "Drama", 1, "a", "b", "c")), by("Marsh", watched("y", "Drama", 1)), by("Moss", watched("z", "Drama", 1))},
			[]Title{title("a", "Drama"), change(title("b", "Drama"), func(x *Title) { x.People = []Person{{Name: "Moss", Maker: true}} }), change(title("c", "Drama"), func(x *Title) { x.People = []Person{{Name: "Marsh", Maker: true}} })},
			[]string{"c", "b", "a"},
		},
		"like one that was turned down": {
			[]Taste{watched("x", "Drama", 1, "a", "b", "c", "d"), {Title: title("no", "Horror"), How: TurnedDown, Like: -1, At: now, Leads: []Lead{{Key: key("a"), Strength: 1}}}},
			[]Title{title("a", "Horror"), title("b", "Drama"), title("c", "Drama"), title("d", "Drama")},
			[]string{"b", "c", "d"},
		},
		"one of a franchise, and none that isn't out": {
			[]Taste{watched("x", "Drama", 1, "a", "b", "c", "d", "e")},
			[]Title{
				change(title("a", "Drama"), func(x *Title) { x.Franchise = "f" }), change(title("b", "Drama"), func(x *Title) { x.Franchise = "f" }),
				title("c", "Drama"), title("d", "Drama"), change(title("e", "Drama"), func(x *Title) { x.Released = now.AddDate(0, 1, 0) }),
			},
			[]string{"a", "c", "d"},
		},
		"one genre doesn't fill the row": {
			[]Taste{watched("x", "Drama", 1, "a", "b", "c", "d", "e"), watched("y", "Crime", 20)},
			[]Title{title("a", "Drama"), title("b", "Drama"), title("c", "Drama"), title("d", "Drama"), title("e", "Crime")},
			[]string{"a", "e", "b", "c"},
		},
	} {
		t.Run(name, func(t *testing.T) { order(t, build(tc.tastes, nil, tc.titles...), top, tc.want...) })
	}
}

func TestRows(t *testing.T) {
	var titles []Title
	var leads, popular []string
	for i := range 12 {
		id := fmt.Sprintf("l%02d", i)
		leads = append(leads, id)
		x := title(id, "Drama")
		x.Genres = append(x.Genres, "War")
		titles = append(titles, x)
	}
	for i := range 4 {
		fresh, other := title(fmt.Sprintf("n%d", i), "Drama"), title(fmt.Sprintf("o%d", i), "Western")
		fresh.Released, fresh.Score, other.Score = now.AddDate(0, -2, 0), 6.9, 8.2
		other.Votes = 1e6 // so that it isn't a hidden gem
		titles = append(titles, fresh, other)
		popular = append(popular, fresh.ID, other.ID)
	}
	little := watched("Kelp", "Crime", 1, "o0", "o1", "o2", "o3", "n0", "n1", "n2", "n3")
	little.Like = 0.3 // so that it has no row
	heat := watched("Haze", "Drama", 1, leads...)
	heat.Genres = append(heat.Genres, "War")
	rows := build([]Taste{heat, little}, popular, titles...)
	order(t, rows, top, "l00", "l01", "l02", "l03") // and leaves the others for their rows
	order(t, rows, "More like Haze", "l04", "l05", "l06", "l07")
	order(t, rows, "New and popular", "n0", "n1", "n2", "n3")
	order(t, rows, "A bit different", "o0", "o1", "o2") // which is at most half a row
	for id, want := range map[string]string{
		"l00": "Because you watched Haze", "l04": "Similar to Haze", "n0": "Because you watched Kelp",
		"o1": "Because you watched Kelp",
	} {
		order(t, rows, "reason "+id, want)
	}
}

func TestNoHistoryStillHasSuggestions(t *testing.T) {
	rows := build(nil, []string{"a", "b", "c"}, title("a", "Drama"), title("b", "Crime"), title("c", "Comedy"))
	order(t, rows, top, "a", "b", "c")
	order(t, rows, "reason a", "Popular right now")
	if len(build(nil, nil)) != 0 {
		t.Error("made rows of nothing")
	}
}

func TestTopPicksLeaveSomeForOtherRows(t *testing.T) {
	in := Input{Now: now, Tastes: []Taste{watched("Haze", "Drama", 1), watched("Dusk", "Drama", 40)}, Titles: map[Key]Title{}}
	for i := range 20 {
		x := title(fmt.Sprintf("t%02d", i), "Drama")
		in.Titles[x.Key] = x
		in.Tastes[0].Leads = append(in.Tastes[0].Leads, Lead{Key: x.Key, Strength: 1})
		in.Tastes[1].Leads = in.Tastes[0].Leads
	}
	rows := Build(in, 20)
	if len(rows) != 2 || len(rows[0].Picks) != 10 || len(rows[1].Picks) != 10 {
		t.Errorf("got %d rows", len(rows))
	}
}

func TestOneTitleDoesNotFillARow(t *testing.T) {
	in := Input{Now: now, Tastes: []Taste{watched("Haze", "Drama", 1), watched("Dusk", "Drama", 40)}, Titles: map[Key]Title{}}
	for i := range 40 {
		x := title(fmt.Sprintf("t%02d", i), "Drama")
		in.Titles[x.Key] = x
		in.Tastes[i/20].Leads = append(in.Tastes[i/20].Leads, Lead{Key: x.Key, Strength: 1})
	}
	from := map[string]int{}
	for _, p := range Build(in, 10)[0].Picks {
		from[p.Reason]++
	}
	if from["Because you watched Dusk"] < 4 {
		t.Errorf("got %v", from)
	}
}

func TestDifferentMayShareALesserGenre(t *testing.T) {
	tastes := []Taste{watched("Haze", "Comedy", 1), watched("Dusk", "Comedy", 1), watched("Up", "Drama", 1)}
	var titles []Title
	for i, genres := range [][]string{{"Crime", "Drama"}, {"Western"}, {"Crime", "Drama"}, {"Drama", "Crime"}, {"Crime", "Comedy"}, {"War"}} {
		x := title(fmt.Sprintf("t%d", i), "")
		x.Genres, x.Score = genres, 8.5-float64(i)/10
		titles = append(titles, x)
		if i < 5 { // nothing leads to the last
			tastes[0].Leads = append(tastes[0].Leads, Lead{Key: x.Key, Strength: 1})
		}
	}
	different := func(in Input) []string {
		r := newRanker(in)
		var ids []string
		for _, p := range r.pick(r.different(), map[Key]bool{}, 9) {
			ids = append(ids, p.ID)
		}
		return ids
	}
	if ids := different(input(tastes, titles...)); !slices.Equal(ids, []string{"t0", "t1", "t2"}) {
		t.Errorf("a change from comedy: %v", ids)
	}
	// Nearly everything is a drama as well, so liking that the most doesn't rule the others out.
	drama := slices.Clone(titles)
	for i := range 20 {
		drama = append(drama, title(fmt.Sprintf("drama%d", i), "Drama"))
	}
	if ids := different(input([]Taste{watched("d", "Drama", 1, "t0", "t2", "t3"), watched("e", "Drama", 1)}, drama...)); !slices.Equal(ids, []string{"t0", "t2"}) {
		t.Errorf("a change from drama: %v", ids)
	}
	for i := range tastes {
		tastes[i].Like = 0.1 // too little for any to stand out
	}
	if ids := different(input(tastes, titles...)); len(ids) != 5 {
		t.Errorf("without a favourite: %v", ids)
	}
}

func many(n int, prefix string) []Person {
	var out []Person
	for _, name := range names(n, prefix) {
		out = append(out, Person{Name: name})
	}
	return out
}

func names(n int, prefix string) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("%s%d", prefix, i))
	}
	return out
}

func TestLeavesOutWhatDoesNotFit(t *testing.T) {
	a, b, c, d := title("a", "Drama"), title("b", "Drama"), title("c", "Drama"), title("d", "Drama")
	bad, old, show := title("bad", "Drama"), title("old", "Drama"), title("show", "Drama")
	bad.Score, old.Year, show.Kind, show.Score = 6, 1960, "series", 7
	all := []Title{a, b, c, d, bad, old, show}
	leads := []string{"a", "b", "c", "bad", "old"}
	tastes := []Taste{watched("v", "Drama", 1, leads...), watched("w", "Drama", 1, leads...), watched("x", "Drama", 1), watched("y", "Drama", 1)}
	// There is too little to tell what time the user watches.
	order(t, build(tastes, nil, all...), top, "a", "b", "c", "old")
	tastes = append(tastes, watched("z", "Drama", 1))
	order(t, build(tastes, nil, all...), top, "a", "b", "c", "d")
	// Enough liked titles lead to it.
	tastes[2].Leads = []Lead{{Key: key("bad"), Strength: 1}}
	order(t, build(tastes, nil, a, b, bad), top, "bad", "a", "b")
	// Nothing makes up for this.
	bad.Score = 5.9
	order(t, build(tastes, nil, a, b, c, bad), top, "a", "b", "c")
}

func TestARareGenreSaysMore(t *testing.T) {
	// Everything is a drama, and only one is a heist too.
	tastes := []Taste{watched("x", "Drama", 1), watched("y", "Heist", 1)}
	titles := []Title{title("z", "Drama")}
	titles[0].Genres = []string{"Drama", "Heist"}
	for _, id := range names(6, "a") {
		x := title(id, "Drama")
		x.Genres = append(x.Genres, "War")
		titles = append(titles, x)
	}
	r := newRanker(input(tastes, titles...))
	if both, plain := r.genre(titles[0]), r.genre(titles[1]); both <= plain || r.common["Heist"] <= r.common["Drama"] {
		t.Errorf("got %v for the heist and %v for the others", both, plain)
	}
}

func TestIgnoredTitlesFade(t *testing.T) {
	in := input([]Taste{watched("x", "Drama", 1)}, title("a", "Drama"), title("b", "Drama"), title("c", "Drama"), title("d", "Drama"))
	in.Shown = map[Key]time.Time{key("a"): now.Add(-IgnoredAfter - time.Hour), key("b"): now.Add(-IgnoredAfter + time.Hour)}
	order(t, made(in, 4), top, "b", "c", "d", "a")
}

func TestSeries(t *testing.T) {
	part := func(id string, year int) Title {
		x := title(id, "Drama")
		x.Franchise, x.Released, x.Year = "f", time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC), year
		return x
	}
	first := watched("one", "Drama", 1, "three", "two")
	first.Franchise, first.Released = "f", part("", 2015).Released
	in := input([]Taste{first}, part("three", 2019), part("two", 2017))
	order(t, made(in, 4), "Next in series", "two")
	order(t, made(in, 4), "reason two", "The same series as one")
	// The user has the second and hasn't seen it, so the third has to wait.
	delete(in.Titles, key("two"))
	in.Waiting = map[string]time.Time{"f": part("", 2017).Released}
	order(t, made(in, 4), "Next in series")
}

func TestReady(t *testing.T) {
	in := input([]Taste{watched("x", "Drama", 1, "a", "b")})
	in.Library, in.Listed = map[Key]Title{}, map[Key]bool{key("c"): true}
	for _, id := range []string{"a", "b", "c", "sequel"} {
		in.Library[key(id)] = title(id, "Drama")
	}
	prequel, sequel := in.Library[key("b")], in.Library[key("sequel")]
	prequel.Franchise, sequel.Franchise, sequel.Released = "f", "f", now.AddDate(-1, 0, 0)
	prequel.Score = 4 // the user has it, so its rating doesn't matter
	in.Library[key("b")], in.Library[key("sequel")] = prequel, sequel
	rows := Build(in, 4)
	if len(rows) != 1 || !rows[0].Picks[0].Ready {
		t.Fatalf("got %+v", rows)
	}
	order(t, made(in, 4), "Ready to watch", "c", "a", "b")
	order(t, made(in, 4), "reason c", "On your watchlist")
}

func TestSmallerRows(t *testing.T) {
	// The rows that choose first take these.
	liked := watched("x", "Drama", 1, names(8, "l")...)
	liked.People = []Person{{Name: "Marsh", Maker: true}, {Name: "Moss"}}
	also := watched("y", "Drama", 9, names(3, "gem")...)
	also.People = append([]Person{{Name: "Few"}}, liked.People...)
	also.Like = 0.5
	another := watched("z", "Drama", 9, names(3, "gem")...)
	another.Like = 0.5
	var titles []Title
	for _, id := range names(8, "l") {
		x := title(id, "Drama")
		x.Votes = 1e6
		titles = append(titles, x)
	}
	for _, id := range names(3, "gem") {
		x := title(id, "Drama")
		x.Genres = append(x.Genres, "Crime", "Heist") // not much like x, and not a bit different either
		titles = append(titles, x)
	}
	for i, id := range names(6, "p") {
		x := title(id, "War")
		x.Votes, x.People = 1e6, []Person{liked.People[i/3]}
		titles = append(titles, x)
	}
	// Four for the films and four because of x leave the others.
	rows := build([]Taste{liked, also, another}, nil, titles...)
	for heading, want := range map[string][]string{
		"Gems you missed": names(3, "gem"), "More from Marsh": {"p0", "p1", "p2"}, "More from Moss": {"p3", "p4", "p5"},
		"reason p0": {"From Marsh"}, "reason p3": {"With Moss"},
	} {
		order(t, rows, heading, want...)
	}
}

func TestOrderOfRows(t *testing.T) {
	in := input([]Taste{watched("x", "Drama", 1, names(20, "l")...), watched("y", "Drama", 900, names(20, "l")...)})
	in.Tastes[1].Like = 0.5
	in.Library = map[Key]Title{}
	for _, id := range names(20, "l") {
		x := title(id, "Drama")
		in.Titles[x.Key] = x
		x.Kind = "series"
		x.ID = "s" + id
		in.Titles[x.Key] = x
	}
	for _, id := range names(3, "r") {
		in.Library[key(id)] = title(id, "Drama")
	}
	var got []string
	seen := map[Key]bool{}
	for _, row := range Build(in, 4) {
		got = append(got, row.Heading)
		for _, p := range row.Picks {
			if seen[p.Key] {
				t.Errorf("%s is there twice", p.ID)
			}
			seen[p.Key] = true
		}
	}
	if want := []string{"Shows for you", top, "Ready to watch", "Drama for you", "More like x", "Gems you missed"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestGenres(t *testing.T) {
	liked := watched("x", "Drama", 1)
	turnedDown := watched("y", "Horror", 1)
	turnedDown.How, turnedDown.Like = TurnedDown, -1
	in := input([]Taste{liked, turnedDown, watched("z", "Crime", 9)})
	in.Library = map[Key]Title{}
	for genre, n := range map[string]int{"Drama": 40, "Crime": 5, "Horror": 9, "War": 5} {
		for i := range n {
			x := title(fmt.Sprintf("%s%d", genre, i), genre)
			in.Titles[x.Key] = x
		}
	}
	// A crime film that is a war film first counts for both.
	both := title("both", "War")
	both.Genres = append(both.Genres, "Crime")
	in.Titles[both.Key] = both
	owned := title("owned", "Crime")
	in.Library[owned.Key] = owned

	got := map[string][]string{}
	var names []string
	for _, g := range Genres(in, 10) {
		names = append(names, g.Name)
		seen := map[Key]bool{}
		for _, row := range g.Rows {
			for _, p := range row.Picks {
				if seen[p.Key] || !slices.Contains(p.Genres, g.Name) {
					t.Errorf("%s: %s is there twice, or isn't one", g.Name, p.ID)
				}
				seen[p.Key] = true
				got[g.Name] = append(got[g.Name], p.ID)
			}
		}
	}
	// They are the same whatever the user likes.
	if !slices.Equal(names, GenreNames) || len(got["Crime"]) != 7 || !slices.Contains(got["Crime"], "both") || !slices.Contains(got["Crime"], "owned") {
		t.Errorf("got %v, with %v for crime", names, got["Crime"])
	}
}

// Few are rated well enough for the page of all genres, and the user turned one down.
func TestAGenreIsFilledUp(t *testing.T) {
	in := input([]Taste{watched("x", "Drama", 1), {Title: title("y", "Horror"), How: TurnedDown, Like: -1, At: now}})
	for i := range 20 {
		x := title(fmt.Sprintf("horror%02d", i), "Horror")
		if i >= 3 {
			x.Score = 6.2
		}
		if i == 19 {
			x.Score = 4
		}
		in.Titles[x.Key] = x
	}
	for _, row := range Build(in, 20) {
		if slices.ContainsFunc(row.Picks, func(p Pick) bool { return p.Score < leastFilm }) {
			t.Errorf("%s has one that is rated low", row.Heading)
		}
	}
	genres := Genres(in, 20)
	rows := genres[slices.IndexFunc(genres, func(g Genre) bool { return g.Name == "Horror" })].Rows
	if len(rows) != 1 || rows[0].Heading != top || len(rows[0].Picks) != 10 {
		t.Fatalf("got %v", rows)
	}
	for i, p := range rows[0].Picks {
		if p.Score == 4 || (i < 3) != (p.Score == 7.5) {
			t.Errorf("%s is number %d", p.ID, i)
		}
	}
}

func TestAGenreHasWhatWasFoundOfIt(t *testing.T) {
	in := input([]Taste{watched("x", "Drama", 1), {Title: title("y", "Anime"), How: TurnedDown, Like: -1, At: now}})
	for i := range 40 {
		x := title(fmt.Sprintf("drama%d", i), "Drama")
		in.Titles[x.Key] = x
	}
	fresh, soon, other := ago(title("fresh", "Anime"), 30), ago(title("soon", "Anime"), -20), title("other", "Horror")
	in.Found = map[string][]Title{"Anime": {fresh, soon, other}}
	for i := range 8 {
		in.Found["Anime"] = append(in.Found["Anime"], title(fmt.Sprintf("anime%d", i), "Anime"))
	}
	before := len(in.Titles)
	for _, row := range Build(in, 10) {
		if slices.ContainsFunc(row.Picks, func(p Pick) bool { return !slices.Contains(p.Genres, "Drama") }) {
			t.Errorf("%s has what was found of a genre", row.Heading)
		}
	}
	genres := Genres(in, 18)
	i := slices.IndexFunc(genres, func(g Genre) bool { return g.Name == "Anime" })
	var got []string
	for _, row := range genres[i].Rows {
		got = append(got, ids(row.Picks)...)
		if row.Heading == FilmsToCome && !slices.Equal(ids(row.Picks), []string{"soon"}) {
			t.Errorf("to come: %v", ids(row.Picks))
		}
		for _, p := range row.Picks {
			if strings.Contains(p.Reason, "taste") {
				t.Errorf("%s: %q, of a genre that was turned down", p.ID, p.Reason)
			}
		}
	}
	if len(got) != 10 || !slices.Contains(got, "fresh") || !slices.Contains(got, "soon") || slices.Contains(got, "other") {
		t.Errorf("got %v", got)
	}
	if len(in.Titles) != before {
		t.Error("adds them to the candidates for the other rows")
	}
}

func TestTimeIsJudgedByKindAndByMoreThanOneTitle(t *testing.T) {
	show := func(x Title) Title {
		x.Kind = "series"
		return x
	}
	from := func(year int) Title {
		x := title("x", "Drama")
		x.Year = year
		return x
	}
	tastes := []Taste{watched("show", "Drama", 1), watched("another", "Drama", 1)}
	for i, year := range []int{1980, 1981} {
		tastes[i].Title = show(from(year))
	}
	for i, year := range []int{1995, 2010, 2012, 2015, 2020} {
		x := watched(fmt.Sprintf("f%d", i), "Drama", 1)
		x.Year = year
		tastes = append(tastes, x)
	}
	r := newRanker(input(tastes))
	// 1995 and 2010 are the nearest two at first.
	for year, want := range map[int]float64{1960: mostYears, 1983: 1.5, 1993: 0.5, 2000: 0, 2024: 0, 0: 0} {
		if got := r.tooFar(from(year)); math.Abs(got-want) > 0.01 {
			t.Errorf("a film from %d loses %v, want %v", year, got, want)
		}
	}
	if r.tooFar(show(from(1940))) != 0 {
		t.Error("judges a show by the films, or by two shows")
	}
	great := from(1960)
	great.Score = 8.1
	if r.tooFar(great) != 0 {
		t.Error("takes off for a classic")
	}
}

func TestShowsAreFromTheYearsThatTheUserWatches(t *testing.T) {
	from := func(year int) Title {
		x := title("x", "Drama")
		x.Kind, x.Year, x.Score = "series", year, 9
		return x
	}
	var tastes []Taste
	for _, year := range []int{2016, 2017, 2018, 2018, 2019, 2020} {
		tastes = append(tastes, Taste{Title: from(year), How: Watched, Like: 1, At: now})
	}
	for range 20 { // which weren't watched
		tastes = append(tastes, Taste{Title: from(1995), How: Listed, Like: 0.3, At: now})
	}
	r := newRanker(input(tastes))
	last := -1.0
	for _, year := range []int{2018, 2014, 2009, 1995} {
		got := r.tooFar(from(year))
		if got <= last {
			t.Errorf("a show from %d loses %v, and a later one %v", year, got, last)
		}
		last = got
	}
	if got := r.tooFar(from(2018)); got != 0 {
		t.Errorf("one from the usual time loses %v", got)
	}
	if math.Abs(last-eraWeight) > 0.01 || r.tooFar(from(0)) != 0 {
		t.Errorf("one from long ago loses %v", last)
	}
}

func TestPopularIsTheHalfThatSuitsTheMost(t *testing.T) {
	var titles []Title
	in := input([]Taste{watched("x", "Drama", 1, "n03"), {Title: title("no", "Horror"), How: TurnedDown, Like: -1, At: now}})
	for i := range 20 {
		x := title(fmt.Sprintf("n%02d", i), "Drama")
		x.Released, x.Score = now.AddDate(0, -1, 0), 8-float64(i)/20
		switch i {
		case 1:
			x.Genres = []string{"Horror"}
		case 2:
			x.Released = now.AddDate(-3, 0, 0)
		}
		titles, in.Popular = append(titles, x), append(in.Popular, x.Key)
		in.Titles[x.Key] = x
	}
	keys := newRanker(in).newAndPopular().keys
	if len(keys) != 9 || keys[0].ID != "n03" || slices.Contains(keys, titles[1].Key) || slices.Contains(keys, titles[2].Key) || slices.Contains(keys, titles[19].Key) {
		t.Errorf("got %v", keys)
	}
	// Of a few it keeps more than half.
	in.Popular = in.Popular[:9]
	if keys = newRanker(in).newAndPopular().keys; len(keys) != leastNew {
		t.Errorf("got %d of a few", len(keys))
	}
}

func TestMoreLikeIsMoreThanTheSameGenre(t *testing.T) {
	seed := by("Moss", watched("x", "Comedy", 1, "genre", "talk", "both", "person", "genres"))
	seed.Genres = append(seed.Genres, "Crime")
	other := watched("y", "Drama", 1, "both", "talk")
	person, genres, talk := title("person", "Drama"), title("genres", "Comedy"), title("talk", "Comedy")
	person.People, genres.Genres, talk.Genres = seed.People, seed.Genres, append(talk.Genres, "Talk")
	in := input([]Taste{seed, other}, title("genre", "Comedy"), title("both", "Comedy"), person, genres, talk)
	like := func() []string {
		var got []string
		for _, k := range newRanker(in).becauseWatched()[0].keys {
			got = append(got, k.ID)
		}
		return got
	}
	if got, want := like(), []string{"both", "person", "genres"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	in.Tastes[0].Genres = append(in.Tastes[0].Genres, "Talk")
	if got := like(); !slices.Contains(got, "talk") {
		t.Errorf("got %v, without a talk show that is like another", got)
	}
}

func TestTwoTitlesWithOneName(t *testing.T) {
	again := by("Moss", watched("Haze", "Drama", 1, "a"))
	again.ID = "other"
	x := title("a", "Drama")
	x.People = again.People
	r := newRanker(input([]Taste{by("Moss", watched("Haze", "Drama", 1, "a")), again, watched("Dusk", "Drama", 9, "a")}, x))
	if why := r.why(x); why != "Because you watched Haze and Dusk" {
		t.Error(why)
	}
	if r.person(x) <= 0 || len(r.moreFrom()) != 0 {
		t.Error("one title is enough for the score, and a remake isn't a second one")
	}
}

func TestVotesSayHowMuchAScoreIsWorth(t *testing.T) {
	x := func(score float64, votes int) Title {
		x := title("x", "Drama")
		x.Score, x.Votes = score, votes
		return x
	}
	// Each is better than the next.
	steps := []Title{x(8, 1e6), x(8, 30000), x(9, 500), x(0, 0), x(6.2, 1e6)}
	for i := range steps[1:] {
		if review(steps[i]) <= review(steps[i+1]) {
			t.Errorf("%v of %d votes isn't better than %v of %d", steps[i].Score, steps[i].Votes, steps[i+1].Score, steps[i+1].Votes)
		}
	}
	for votes, want := range map[int]float64{0: 0, 1000: 0, 31623: 0.5, 5e6: 1} {
		if got := known(x(7, votes)); math.Abs(got-want) > 0.01 {
			t.Errorf("%d votes: known %v, want %v", votes, got, want)
		}
	}
}

func TestKnownTitlesComeFirstExceptForGems(t *testing.T) {
	little, well := title("little", "Drama"), title("well", "Drama")
	// So that only how well they are known differs.
	little.Score, little.Votes, well.Score, well.Votes = 0, 2000, 0, 50000
	r := newRanker(input([]Taste{watched("x", "Drama", 1)}, little, well))
	if r.score(well) <= r.score(little) || r.gems().score(well) != r.gems().score(little) {
		t.Errorf("got %v and %v", r.score(well), r.score(little))
	}
}

func TestFavouritesAreFilledInOrder(t *testing.T) {
	seed := func(id string, daysAgo int, genres []string, leads ...string) Taste {
		x := watched(id, "", daysAgo, leads...)
		x.Genres = genres
		return x
	}
	// The first has one similar title, and the second has many.
	first, second := seed("First", 1, []string{"Comedy", "Crime"}, "similar"), seed("Second", 90, []string{"War", "Drama"}, names(6, "w")...)
	first.People = many(6, "Moss")
	var titles []Title
	add := func(ids []string, score float64, genres ...string) {
		for i, id := range ids {
			x := title(id, "")
			x.Genres, x.Score = genres, score
			if id != "genre" {
				x.People = first.People[i : i+1]
			}
			titles = append(titles, x)
		}
	}
	add([]string{"similar"}, 7, "Comedy", "Crime")
	add(names(5, "near"), 8, "Comedy", "Crime")
	add(names(6, "w"), 8, "War", "Drama")
	add([]string{"weak"}, 6.5, "Comedy", "Crime")
	add([]string{"talk"}, 8, "Comedy", "Crime", "Talk")
	add([]string{"genre"}, 9, "Comedy", "Crime")
	r := newRanker(input([]Taste{first, second}, titles...))
	l := r.becauseWatched()[0]
	var got []string
	for _, p := range r.fill(l, r.pick(l, nil, 10), nil, 9) {
		got = append(got, p.ID)
	}
	if want := []string{"similar", "near0", "near1", "near2", "near3", "near4"}; l.about != "First" || !slices.Equal(got[:min(len(got), 6)], want) || slices.Contains(got, "talk") || slices.Contains(got, "genre") {
		t.Errorf("%s: got %v, want %v first", l.about, got, want)
	}
}

func TestTheSamePeopleIsAWeakerLead(t *testing.T) {
	x := by("Marsh", watched("x", "Drama", 1, "similar"))
	x.Genres = append(x.Genres, "Crime")
	for _, id := range []string{"his", "crew", "other"} {
		x.Leads = append(x.Leads, Lead{Key: key(id), Strength: 0.5, Credits: true})
	}
	same := func(id string, genres ...string) Title {
		t := title(id, "")
		t.Genres = genres
		return t
	}
	his := same("his", "Drama", "Crime")
	his.People = x.People
	// Someone in one liked title may be there by chance, so it takes two for that to say it's alike.
	also := by("Marsh", watched("y", "War", 900))
	r := newRanker(input([]Taste{x, also}, same("similar", "Drama", "Crime"), his, same("crew", "Drama", "Crime"), same("other", "Drama", "Romance", "Music")))
	for id, want := range map[string]string{"similar": "Because you watched x", "his": "From Marsh", "crew": "For your taste in crime"} {
		if got := r.why(r.Titles[key(id)]); got != want {
			t.Errorf("%s: %s", id, got)
		}
	}
	if similar, crew := r.lead(r.Titles[key("similar")]), r.lead(r.Titles[key("crew")]); crew <= 0 || crew >= similar || r.linked(r.Titles[key("crew")]) {
		t.Errorf("counts for %v, and similar for %v", crew, similar)
	}
	// Those by the same people have to share the genres too, and somebody the user follows.
	if got := r.becauseWatched()[0].keys; !slices.Contains(got, key("his")) || slices.Contains(got, key("crew")) || slices.Contains(got, key("other")) {
		t.Errorf("got %v", got)
	}
}

func TestKeepsNothingForARowThatIsTooShort(t *testing.T) {
	x := watched("x", "Drama", 1, "a", "b")
	x.Like = 0.3 // so that no genre is a usual one, and what x leads to could be a bit different
	rows := build([]Taste{x}, nil, title("a", "Drama"), title("b", "Drama"), title("c", "Drama"))
	order(t, rows, top, "a", "b", "c")
}

func with(x Title, people ...Person) Title {
	x.People = people
	return x
}

func TestFollowedPeopleKeepTheirTitles(t *testing.T) {
	mann, moss := Person{Name: "Marsh", Maker: true}, Person{Name: "Moss"}
	x, y := watched("x", "Drama", 1), watched("y", "Drama", 2)
	x.People, y.People = []Person{mann, moss}, []Person{mann, moss}
	var titles []Title
	for _, id := range names(4, "m") {
		titles = append(titles, with(title(id, "Drama"), mann))
	}
	for _, id := range names(4, "o") {
		best := with(title(id, "Drama"), moss)
		best.Votes = 1e6
		titles = append(titles, best)
	}
	for _, id := range names(4, "z") {
		titles = append(titles, title(id, "Drama"))
	}
	in := input([]Taste{x, y}, titles...)
	rows := made(in, 12)
	order(t, rows, "More from Marsh", names(4, "m")...)
	order(t, rows, "More from Moss", names(4, "o")...)
	order(t, rows, top, names(4, "z")...)
	var headings []string
	for _, row := range Build(in, 12) {
		headings = append(headings, row.Heading)
	}
	if want := []string{top, "More from Marsh", "More from Moss"}; !slices.Equal(headings, want) {
		t.Errorf("got %q, want %q", headings, want)
	}
	// With two there is no row, so nothing is kept.
	in = input([]Taste{x, y}, append(titles[:2:2], titles[8:]...)...)
	if rows := made(in, 12); len(rows[top]) != 6 {
		t.Errorf("got %v", rows[top])
	}
}

func TestNobodyFillsAnotherRow(t *testing.T) {
	x := watched("x", "Drama", 1, names(5, "a")...)
	x.People = []Person{{Name: "Moss"}}
	var titles []Title
	for i, id := range names(5, "a") {
		titles = append(titles, with(title(id, "Drama"), Person{Name: "Moss", Minor: i > 2}))
	}
	// Two with a leading role, and those with a small part as before.
	order(t, made(input([]Taste{x}, titles...), 12), top, "a0", "a1", "a3", "a4")
}

func TestOnlyNamesLeadingRoles(t *testing.T) {
	x := watched("x", "Drama", 1)
	x.People = []Person{{Name: "Moss"}, {Name: "Extra", Minor: true}}
	r := newRanker(input([]Taste{x}, with(title("lead", "Drama"), Person{Name: "Moss"}),
		with(title("small", "Drama"), Person{Name: "Moss", Minor: true}), with(title("extra", "Drama"), Person{Name: "Extra"})))
	for id, want := range map[string]string{"lead": "With Moss", "small": "For your taste in drama", "extra": "For your taste in drama"} {
		if got := r.why(r.Titles[key(id)]); got != want {
			t.Errorf("%s: got %q, want %q", id, got, want)
		}
	}
}

func TestOneAlikeTitleIsNotFilledUp(t *testing.T) {
	x := watched("x", "Comedy", 1, "one")
	y := watched("y", "War", 2, "w0", "w1")
	var titles []Title
	for id, genres := range map[string][]string{"one": {"Comedy", "Crime"}, "w0": {"War", "Crime"}, "w1": {"War", "Crime"}} {
		full := title(id, "")
		full.Genres = genres
		titles = append(titles, full)
	}
	x.Genres, y.Genres = []string{"Comedy", "Crime"}, []string{"War", "Crime"}
	x.People, y.People = many(30, "Moss"), many(30, "Marsh")
	for i, id := range names(30, "c") {
		near := title(id, "")
		near.Genres, near.Score = []string{"Comedy", "Crime"}, 8
		near.People = x.People[i : i+1]
		titles = append(titles, near)
	}
	for i, id := range names(30, "v") {
		near := title(id, "")
		near.Genres, near.Score = []string{"War", "Crime"}, 8
		near.People = y.People[i : i+1]
		titles = append(titles, near)
	}
	r := newRanker(input([]Taste{x, y}, titles...))
	saved := groups
	defer func() { groups = saved }()
	groups = slices.DeleteFunc(slices.Clone(groups), func(g group) bool { return g.heading != "More like %s" })
	rows := r.build(12, "")
	if len(rows) != 1 || rows[0].Heading != "More like y" || len(rows[0].Picks) != leastLike {
		t.Errorf("got %+v", rows)
	}
}

func TestFavouritesKeepWhatIsLikeThem(t *testing.T) {
	like := names(9, "like")
	other := names(plenty, "z")
	titles := make([]Title, 0, plenty+len(like))
	for _, id := range like {
		both := title(id, "Drama")
		both.Genres = []string{"Drama", "War"} // which few have, so it makes them really alike
		titles = append(titles, both)
	}
	for _, id := range other {
		titles = append(titles, title(id, "Drama"))
	}
	x := watched("x", "Drama", 1, like...)
	x.Genres = []string{"Drama", "War"}
	in := input([]Taste{x}, titles...)
	rows := made(in, 4)
	order(t, rows, "More like x", like[:4]...)
	order(t, rows, top, like[keptLike:]...)

	// With few candidates the first rows come first.
	in = input([]Taste{x}, titles[:6]...)
	order(t, made(in, 3), top, like[:3]...)
}

func TestThreePeopleHaveRows(t *testing.T) {
	var people []Person
	var titles []Title
	for _, name := range []string{"Ames", "Bell", "Cole", "Dunn"} {
		p := Person{Name: name, Maker: true}
		people = append(people, p)
		for _, id := range names(3, name) {
			titles = append(titles, with(title(id, "Drama"), p))
		}
	}
	x, y := watched("x", "Drama", 1), watched("y", "Drama", 2)
	x.People, y.People = people, people
	rows := made(input([]Taste{x, y}, titles...), 12)
	for _, name := range []string{"Ames", "Bell", "Cole"} {
		order(t, rows, "More from "+name, names(3, name)...)
	}
	if got := rows["More from Dunn"]; got != nil {
		t.Errorf("a fourth person has a row: %v", got)
	}
}

func TestAShowAndItsRevivalShareARow(t *testing.T) {
	old, again := watched("Haze", "Drama", 1, names(3, "a")...), watched("Haze", "Drama", 2, names(3, "b")...)
	again.ID = "other"
	var titles []Title
	for _, id := range slices.Concat(names(3, "a"), names(3, "b")) {
		x := title(id, "Drama")
		x.Genres = append(x.Genres, "War") // two in common make them really alike
		titles = append(titles, x)
	}
	old.Genres, again.Genres = titles[0].Genres, titles[0].Genres
	lists := newRanker(input([]Taste{old, again, watched("Dusk", "Drama", 9, "a0")}, titles...)).becauseWatched()
	if len(lists) != 2 || lists[0].about != "Haze" || len(lists[0].keys) != 6 {
		t.Fatalf("got %+v", lists)
	}
	for id, want := range map[string]string{"a0": "Like Haze and Dusk", "b1": "Similar to Haze"} {
		if got := lists[0].reason(title(id, "Drama")); got != want {
			t.Errorf("%s: got %q, want %q", id, got, want)
		}
	}
}

func TestFavouriteGenres(t *testing.T) {
	var tastes []Taste
	watch := func(genre string, daysAgo int, n int) {
		for _, id := range names(n, genre) {
			x := watched(id, genre, daysAgo)
			x.Genres = append(x.Genres, "Drama") // as nearly everything is
			tastes = append(tastes, x)
		}
	}
	watch("War", 1, 9) // has no page
	watch("Crime", 1500, 5)
	watch("Comedy", 1, 4)
	watch("Anime", 1, 3)
	watch("Horror", 1, 1)
	tastes[len(tastes)-2].Genres = []string{"Action", "Anime"}
	in := input(tastes)
	in.Found = map[string][]Title{}
	for _, g := range []string{"Comedy", "Anime", "Crime", "Horror"} {
		for _, id := range names(4, "new"+g) {
			x := title(id, g)
			in.Found[g] = append(in.Found[g], x)
		}
	}
	var got []string
	for _, row := range Build(in, 3) {
		if g, ok := strings.CutSuffix(row.Heading, " for you"); ok && slices.Contains(GenreNames, g) {
			got = append(got, g)
			for _, p := range row.Picks {
				if p.Genres[0] != g {
					t.Errorf("%s has %s", row.Heading, p.Name)
				}
			}
		}
	}
	if want := []string{"Comedy", "Anime", "Crime"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	for _, g := range Genres(in, 3) {
		if slices.ContainsFunc(g.Rows, func(r Row) bool { return strings.TrimSuffix(r.Heading, " for you") == g.Name }) {
			t.Errorf("the page for %s has a row for it", g.Name)
		}
	}
}

func TestWhatTheUserKnows(t *testing.T) {
	in := input([]Taste{watched("x", "Drama", 1)})
	half := func(id string, value float64, ready bool) Again {
		x := title(id, "Comedy")
		x.Score = 3 // the user knows better
		return Again{x, "Stopped", value, ready}
	}
	in.PickUp, in.Rewatch = map[Key]Again{}, map[Key]Again{}
	for i, id := range names(4, "half") {
		in.PickUp[key(id)] = half(id, float64(i), i == 3)
		in.Rewatch[key(id)] = in.PickUp[key(id)] // is only there once
	}
	in.Rewatch[key("done")] = half("done", 1, true)
	for _, id := range names(2, "done") {
		in.Rewatch[key(id)] = half(id, 0, true)
	}
	rows := Build(in, 4)
	order(t, made(in, 4), "Pick up again", "half3", "half2", "half1", "half0")
	order(t, made(in, 4), "Watch it again", "done", "done0", "done1")
	if p := rows[0].Picks; !p[0].Ready || p[1].Ready || !p[0].Again || p[0].Reason != "Stopped" {
		t.Errorf("got %+v", p[:2])
	}
}

func TestGenreOf(t *testing.T) {
	t.Parallel()
	for genres, want := range map[string]string{
		"Drama": "Drama", "Drama,Comedy": "Comedy", "Comedy,Action": "Comedy", "Action,Anime": "Anime", "Drama,Crime": "Crime",
		"Animation,Family,Comedy": "Family", "Animation,Comedy": "Comedy", "Animation,Drama": "Animation", "Adventure,Drama,War": "War", "War": "War", "": "",
	} {
		if got := genreOf(Title{Genres: strings.Split(genres, ",")}); got != want {
			t.Errorf("%s: got %q, want %q", genres, got, want)
		}
	}
}

func TestPlexCallsTooMuchAlike(t *testing.T) {
	t.Parallel()
	titles := make([]Title, 0, plenty+4)
	for _, id := range names(plenty, "z") {
		z := title(id, "Comedy")
		z.Genres = append(z.Genres, "Drama")
		titles = append(titles, show(z))
	}
	of := func(id string, year int, genres ...string) Title {
		x := show(title(id, ""))
		x.Genres, x.Year = genres, year
		return x
	}
	now := title("", "").Year
	titles = append(titles, of("broad", now, "Comedy", "Drama"), of("rare", now, "Comedy", "Heist"), of("old", now-50, "Comedy", "Heist"), with(of("cast", now, "Comedy"), Person{Name: "Ann"}), with(of("maker", now, "Comedy"), Person{Name: "Ben", Maker: true}))
	tastes := make([]Taste, 0, fewYears+1)
	for _, id := range names(fewYears, "w") {
		w := watched(id, "Comedy", 1)
		w.Title = show(w.Title)
		w.Name, w.Year = id, now
		tastes = append(tastes, w)
	}
	x := watched("x", "Comedy", 1)
	x.Title = with(show(x.Title), Person{Name: "Ann"}, Person{Name: "Ben", Maker: true})
	x.Genres, x.Year = []string{"Comedy", "Drama", "Heist"}, now
	r := newRanker(input(append(tastes, x), titles...))
	for id, want := range map[string]bool{"broad": false, "rare": true, "old": false, "cast": true, "maker": true} {
		i := slices.IndexFunc(titles, func(t Title) bool { return t.ID == id })
		if got := r.like(titles[i], &x); got != want {
			t.Errorf("%s: got %t", id, got)
		}
	}
}

func TestShowsAndFilmsAreBothNewAndPopular(t *testing.T) {
	t.Parallel()
	var titles []Title
	for _, id := range names(20, "f") {
		x := title(id, "Drama")
		x.Released, x.Score = now.AddDate(0, -2, 0), 9
		titles = append(titles, x)
	}
	for _, id := range names(4, "s") {
		x := show(title(id, "Drama"))
		x.Released = now.AddDate(0, -2, 0)
		titles = append(titles, x)
	}
	in := input([]Taste{watched("x", "Drama", 1)}, titles...)
	for _, x := range titles {
		in.Popular = append(in.Popular, x.Key)
	}
	shows := 0
	for _, k := range newRanker(in).newAndPopular().keys {
		if k.Kind == "series" {
			shows++
		}
	}
	if shows != 3 {
		t.Errorf("%d shows", shows)
	}
}

func TestFilmsByTheSamePersonMayBeRatedLower(t *testing.T) {
	t.Parallel()
	marsh := Person{Name: "Marsh", Maker: true}
	var titles []Title
	for id, score := range map[string]float64{"a": 6.5, "b": 6.6, "c": 7, "d": 6.4} {
		x := with(title(id, "Drama"), marsh)
		x.Score = score
		titles = append(titles, x)
	}
	rows := build([]Taste{by("Marsh", watched("x", "Drama", 1)), by("Marsh", watched("y", "Drama", 1))}, nil, titles...)
	order(t, rows, "More from Marsh", "c", "b", "a")
}

func TestCartoonsAreOnlyLikeCartoons(t *testing.T) {
	t.Parallel()
	x := watched("x", "Comedy", 1)
	x.Genres = append(x.Genres, "Crime")
	acted, drawn := title("a", "Comedy"), title("b", "Comedy")
	acted.Genres, drawn.Genres = append(acted.Genres, "Crime"), append(drawn.Genres, "Crime", "Animation")
	r := newRanker(input([]Taste{x}, acted, drawn))
	if !r.like(acted, &x) || r.like(drawn, &x) {
		t.Error("mixes them")
	}
}

func TestBeingDrawnIsNotAlike(t *testing.T) {
	t.Parallel()
	x := watched("x", "Drama", 1)
	x.Genres = append(x.Genres, "Anime", "Animation")
	other, same := title("a", "Action"), title("b", "Drama")
	other.Genres, same.Genres = append(other.Genres, "Anime", "Animation"), append(same.Genres, "Mystery", "Anime")
	x.Genres = append(x.Genres, "Mystery")
	r := newRanker(input([]Taste{x}, other, same))
	if r.like(other, &x) || !r.like(same, &x) {
		t.Error("goes by how it's made")
	}
	x.People, other.People = []Person{{Name: "Ann"}, {Name: "Ben", Maker: true}}, []Person{{Name: "Ann"}}
	if r.like(other, &x) {
		t.Error("goes by a voice")
	}
	other.People = []Person{{Name: "Ben", Maker: true}}
	if !r.like(other, &x) {
		t.Error("leaves out the same maker")
	}
}

func TestEachFavouriteIsOfAnotherGenre(t *testing.T) {
	t.Parallel()
	var titles []Title
	var tastes []Taste
	favourite := func(id string, age int, genres ...string) {
		w := watched(id, "Drama", age, names(10, id)...)
		w.Name, w.Genres = id, genres
		tastes = append(tastes, w)
		for _, k := range names(10, id) {
			x := title(k, "")
			x.Genres = genres
			titles = append(titles, x)
		}
	}
	favourite("k", 1, "Magic", "Animation", "Family")
	favourite("p", 1, "Heist", "Anime")
	favourite("q", 2, "War", "Anime")
	favourite("r", 3, "Legal")
	for _, id := range names(plenty, "z") {
		titles = append(titles, title(id, "Comedy"))
	}
	about := func(tastes []Taste) []string {
		var out []string
		for _, row := range Build(input(tastes, titles...), 12) {
			if name, ok := strings.CutPrefix(row.Heading, "More like "); ok {
				out = append(out, name)
			}
		}
		return out
	}
	favourite("s", 4, "Spy")
	favourite("t", 5, "Medical")
	if got := about(tastes); !slices.Equal(got, []string{"k", "p", "r"}) {
		t.Errorf("got %v", got)
	}
	if got := about(tastes[:3]); !slices.Equal(got, []string{"k", "p", "q"}) {
		t.Errorf("with nothing else: got %v", got)
	}
}

// fan is somebody who watched 30 titles like one.
func fan(like func(*Title)) []Taste {
	var out []Taste
	for i, id := range names(30, "w") {
		t := watched(id, "Drama", i)
		like(&t.Title)
		out = append(out, t)
	}
	return out
}

func TestAsksForWhatTheUserWatches(t *testing.T) {
	t.Parallel()
	like := func(change func(*Title)) func(*Title) {
		return func(x *Title) { x.Genres, x.Score, x.Votes = []string{"Horror"}, 7.5, 60000; change(x) }
	}
	usual := like(func(*Title) {})
	for name, c := range map[string]struct {
		watches, title func(*Title)
		want, usually  bool
	}{
		"low ratings":          {like(func(x *Title) { x.Score = 5.8 }), like(func(x *Title) { x.Score = 6.2 }), true, false},
		"worse than they like": {like(func(x *Title) { x.Score = 5.8 }), like(func(x *Title) { x.Score = 4 }), false, false},
		"only the best":        {like(func(x *Title) { x.Score = 8.8 }), like(func(x *Title) { x.Score = 7 }), true, true},
		"for all ages":         {like(func(x *Title) { x.Age = 8 }), like(func(x *Title) { x.Age = 17 }), false, true},
		"a little older":       {like(func(x *Title) { x.Age = 13 }), like(func(x *Title) { x.Age = 15 }), true, true},
		"for adults":           {like(func(x *Title) { x.Age = 17 }), like(func(x *Title) { x.Age = 18 }), true, true},
		"not rated for an age": {like(func(x *Title) { x.Age = 8 }), usual, true, true},
	} {
		x := title("x", "")
		c.title(&x)
		shown := func(tastes []Taste) bool { return newRanker(input(tastes, x)).fits(x) }
		if got := shown(fan(c.watches)); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
		if got := shown(fan(usual)); got != c.usually {
			t.Errorf("%s, for most people: got %v", name, got)
		}
	}
}

func TestLittleKnownIsFineForWhoWatchesThat(t *testing.T) {
	t.Parallel()
	famous, obscure := title("f", ""), title("o", "")
	famous.Votes, obscure.Votes = 900000, 1500
	ahead := func(votes int) float64 {
		r := newRanker(input(fan(func(x *Title) { x.Votes = votes }), famous, obscure))
		return r.known(famous) - r.known(obscure)
	}
	if niche, most := ahead(1200), ahead(900000); niche >= most {
		t.Errorf("being famous is worth %.2f to who watches what few know, and %.2f to who doesn't", niche, most)
	}
	gem := title("g", "Drama")
	gem.Votes, gem.Score = 900, 7.8
	has := func(votes int) bool {
		r := newRanker(input(fan(func(x *Title) { x.Votes = votes }), gem))
		return slices.Contains(r.gems().keys, gem.Key)
	}
	if !has(600) || has(900000) {
		t.Error("the same gems for everybody")
	}
}

func TestAnyGenreCanBeAFavourite(t *testing.T) {
	t.Parallel()
	for _, genres := range [][]string{{"Documentary", "Drama"}, {"Western"}, {"Animation", "Children"}} {
		in := input(fan(func(x *Title) { x.Genres = genres }))
		for _, id := range names(20, "x") {
			x := title(id, "")
			x.Genres = genres
			in.Titles[x.Key] = x
		}
		want := genres[0]
		if want == "Animation" {
			want = genres[1]
		}
		if got := TopGenres(in); !slices.Equal(got, []string{want}) {
			t.Errorf("%v: got %v", genres, got)
		}
		if made(in, 6)[want+" for you"] == nil {
			t.Errorf("%v has no row", genres)
		}
	}
}

func TestSomebodyNewStartsFromWhatMostWatch(t *testing.T) {
	t.Parallel()
	r := newRanker(input(nil))
	if want := (habits{leastFilm, worstFilm, gemScore, minVotes, gemVotes, 1}); r.habits(title("x", "")) != want || r.oldest != 0 {
		t.Errorf("got %+v", r.habits(title("x", "")))
	}
	one := r.habits(title("x", ""))
	few := newRanker(input(fan(func(x *Title) { x.Score = 5 })[:2])).habits(title("x", ""))
	lots := newRanker(input(fan(func(x *Title) { x.Score = 5 }))).habits(title("x", ""))
	if !(one.least > few.least && few.least > lots.least) {
		t.Errorf("asks for %.1f, %.1f and %.1f", one.least, few.least, lots.least)
	}
}

// A row grows with what suits nearly as well, and no row takes all of it.
func TestRowsGrow(t *testing.T) {
	in := input([]Taste{watched("w1", "Crime", 1), watched("w2", "Crime", 2)})
	add := func(genre string, n int, score float64) {
		for i := range n {
			x := title(fmt.Sprintf("%s %02d", genre, i), genre)
			x.Score, x.Votes = score, 50000
			in.Titles[x.Key] = x
		}
	}
	add("Crime", 40, 8.5)
	add("Western", 5, 6.9)
	lengths := func() map[string]int {
		out, had := map[string]int{}, map[Key]bool{}
		for _, row := range Build(in, 5) {
			out[row.Heading] = len(row.Picks)
			for _, p := range row.Picks {
				if had[p.Key] {
					t.Errorf("%s is there twice", p.ID)
				}
				had[p.Key] = true
			}
		}
		return out
	}
	if got := lengths(); got[top] != 5 {
		t.Errorf("%d titles before it can grow", got[top])
	}
	before := Build(in, 5)
	in.Longest = 12
	if got := lengths(); got[top] != 12 || got["Crime for you"] != 12 {
		t.Errorf("rows didn't grow: %v", got)
	}
	for i, row := range Build(in, 5) { // what was there stays first
		for j, p := range before[i].Picks {
			if row.Picks[j].Key != p.Key {
				t.Errorf("%s has %s in the place of %s", row.Heading, row.Picks[j].ID, p.ID)
			}
		}
	}
	in.Longest = 100
	for _, row := range Build(in, 5) {
		if row.Heading != top {
			continue
		}
		for _, p := range row.Picks {
			if p.Score < 7 {
				t.Errorf("%s grew with %s, which suits less", row.Heading, p.ID)
			}
		}
	}
}
