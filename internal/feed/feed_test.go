package feed

import (
	"fmt"
	"slices"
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
		t.Leads = append(t.Leads, Lead{key(l), 1})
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
			[]Title{change(title("a", "Drama"), func(x *Title) { x.Score, x.Votes = 10, 3 }), title("b", "Drama"), change(title("c", "Drama"), func(x *Title) { x.Score = 6.5 })},
			[]string{"b", "a", "c"},
		},
		"shared people": {
			[]Taste{func() Taste {
				x := watched("x", "Drama", 1, "a", "b", "c")
				x.People = []Person{{Name: "Mann", Maker: true}}
				return x
			}()},
			[]Title{title("a", "Drama"), title("b", "Drama"), change(title("c", "Drama"), func(x *Title) { x.People = []Person{{Name: "Mann", Maker: true}} })},
			[]string{"c", "a", "b"},
		},
		"like one that was turned down": {
			[]Taste{watched("x", "Drama", 1, "a", "b", "c", "d"), {Title: title("no", "Horror"), How: TurnedDown, Like: -1, At: now, Leads: []Lead{{key("a"), 1}}}},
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
		titles = append(titles, title(id, "Drama"))
	}
	for i := range 4 {
		fresh, other := title(fmt.Sprintf("n%d", i), "Drama"), title(fmt.Sprintf("o%d", i), "Western")
		fresh.Released, fresh.Score, other.Score = now.AddDate(0, -2, 0), 6.6, 8.2
		other.Votes = 1e6 // so that it isn't a hidden gem
		titles = append(titles, fresh, other)
		popular = append(popular, fresh.ID, other.ID)
	}
	little := watched("Jaws", "Crime", 1, "o0", "o1", "o2", "o3")
	little.Like = 0.3 // so that it has no row
	rows := build([]Taste{watched("Heat", "Drama", 1, leads...), little}, popular, titles...)
	order(t, rows, top, "l00", "l01", "l02", "o0")
	order(t, rows, "More like Heat", "l03", "l04", "l05", "l06")
	order(t, rows, "New and popular", "n0", "n1", "n2", "n3")
	order(t, rows, "A bit different", "o1", "o2", "o3")
	for id, want := range map[string]string{
		"l00": "Because you watched Heat", "l04": "More drama", "n0": "For your taste in drama",
		"o1": "Because you watched Jaws",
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
	in := Input{Now: now, Tastes: []Taste{watched("Heat", "Drama", 1)}, Titles: map[Key]Title{}}
	for i := range 20 {
		x := title(fmt.Sprintf("t%02d", i), "Drama")
		in.Titles[x.Key] = x
		in.Tastes[0].Leads = append(in.Tastes[0].Leads, Lead{x.Key, 1})
	}
	rows := Build(in, 20)
	if len(rows) != 2 || len(rows[0].Picks) != 10 || len(rows[1].Picks) != 10 {
		t.Errorf("got %d rows", len(rows))
	}
}

func TestOneTitleDoesNotFillARow(t *testing.T) {
	in := Input{Now: now, Tastes: []Taste{watched("Heat", "Drama", 1), watched("Dark", "Drama", 40)}, Titles: map[Key]Title{}}
	for i := range 40 {
		x := title(fmt.Sprintf("t%02d", i), "Drama")
		in.Titles[x.Key] = x
		in.Tastes[i/20].Leads = append(in.Tastes[i/20].Leads, Lead{x.Key, 1})
	}
	from := map[string]int{}
	for _, p := range Build(in, 10)[0].Picks {
		from[p.Reason]++
	}
	if from["Because you watched Dark"] < 4 {
		t.Errorf("got %v", from)
	}
}

func TestDifferentMayShareALesserGenre(t *testing.T) {
	tastes := []Taste{watched("Heat", "Comedy", 1), watched("Dark", "Comedy", 1), watched("Up", "Drama", 1)}
	var titles []Title
	for i, genres := range [][]string{{"Crime", "Drama"}, {"Western"}, {"Crime", "Drama"}, {"Drama", "Crime"}, {"Crime", "Comedy"}, {"War"}} {
		x := title(fmt.Sprintf("t%d", i), "")
		x.Genres, x.Score = genres, 8.5-float64(i)/10
		titles = append(titles, x)
		if i < 5 { // nothing leads to the last
			tastes[0].Leads = append(tastes[0].Leads, Lead{x.Key, 1})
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
	for i := range tastes {
		tastes[i].Like = 0.1 // too little for any to stand out
	}
	if ids := different(input(tastes, titles...)); len(ids) != 5 {
		t.Errorf("without a favourite: %v", ids)
	}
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
	tastes[2].Leads = []Lead{{key("bad"), 1}}
	order(t, build(tastes, nil, a, b, bad), top, "a", "b", "bad")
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
	order(t, made(in, 4), "Next in a series", "two")
	order(t, made(in, 4), "reason two", "The same series as one")
	// The user has the second and hasn't seen it, so the third has to wait.
	delete(in.Titles, key("two"))
	in.Waiting = map[string]time.Time{"f": part("", 2017).Released}
	order(t, made(in, 4), "Next in a series")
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
	if len(rows) != 1 || !rows[0].Ready {
		t.Fatalf("got %+v", rows)
	}
	order(t, made(in, 4), "Ready to watch", "c", "a", "b")
	order(t, made(in, 4), "reason c", "On your watchlist")
}

func TestSmallerRows(t *testing.T) {
	// The rows that choose first take these.
	liked := watched("x", "Drama", 1, names(8, "l")...)
	liked.People = []Person{{Name: "Mann", Maker: true}, {Name: "Moss"}}
	var titles []Title
	for _, id := range names(8, "l") {
		x := title(id, "Drama")
		x.Votes = 1e6
		titles = append(titles, x)
	}
	for _, id := range names(3, "gem") {
		titles = append(titles, title(id, "Drama"))
	}
	for i, id := range names(6, "p") {
		x := title(id, "War")
		x.Votes, x.People = 1e6, []Person{liked.People[i/3]}
		titles = append(titles, x)
	}
	// Four for the films and four because of x leave the others.
	rows := build([]Taste{liked}, nil, titles...)
	for heading, want := range map[string][]string{
		"Hidden gems": names(3, "gem"), "More from Mann": {"p0", "p1", "p2"}, "More from Moss": {"p3", "p4", "p5"},
	} {
		order(t, rows, heading, want...)
	}
}

func TestOrderOfRows(t *testing.T) {
	in := input([]Taste{watched("x", "Drama", 1, names(20, "l")...)})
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
	if want := []string{"Shows for you", top, "More like x", "Ready to watch", "Hidden gems"}; !slices.Equal(got, want) {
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
	// Horror was turned down.
	if !slices.Equal(names, []string{"Drama", "Crime", "War"}) || len(got["Crime"]) != 7 || !slices.Contains(got["Crime"], "both") || !slices.Contains(got["Crime"], "owned") {
		t.Errorf("got %v, with %v for crime", names, got["Crime"])
	}
}
