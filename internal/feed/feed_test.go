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
	return Title{Key: key(id), Name: id, Released: now.AddDate(-5, 0, 0), Genres: []string{genre}, Score: 7.5, Votes: 5000}
}

func watched(id, genre string, daysAgo int, leads ...string) Taste {
	t := Taste{Title: title(id, genre), How: Watched, Like: 1, At: now.AddDate(0, 0, -daysAgo)}
	for _, l := range leads {
		t.Leads = append(t.Leads, Lead{key(l), 1})
	}
	return t
}

func build(tastes []Taste, popular []string, titles ...Title) map[string][]string {
	in := Input{Now: now, Tastes: tastes, Titles: map[Key]Title{}}
	for _, t := range titles {
		in.Titles[t.Key] = t
	}
	for _, p := range popular {
		in.Popular = append(in.Popular, key(p))
	}
	rows := map[string][]string{}
	for _, r := range Build(in, Sizes{Top: 4, Row: 4}) {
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

const top = "Top picks for you"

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
			[]Title{change(title("a", "Drama"), func(x *Title) { x.Score, x.Votes = 10, 3 }), title("b", "Drama"), change(title("c", "Drama"), func(x *Title) { x.Score = 5 })},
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
		fresh.Released, fresh.Score, other.Score = now.AddDate(0, -2, 0), 6, 8.2
		titles = append(titles, fresh, other)
		popular = append(popular, fresh.ID, other.ID)
	}
	rows := build([]Taste{watched("Heat", "Drama", 1, leads...)}, popular, titles...)
	order(t, rows, "Because you watched Heat", "l04", "l05", "l06", "l07")
	order(t, rows, "New and popular, for your taste", "n0", "n1", "n2", "n3")
	order(t, rows, "Something different", "o0", "o1", "o2", "o3")
	for id, want := range map[string]string{
		"l00": "Because you watched Heat", "l04": "More drama", "n0": "For your taste in drama",
		"o0": "Rated 8.2 on TMDB, and a change from drama",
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
	rows := Build(in, Sizes{Top: 20, Row: 12})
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
	for _, p := range Build(in, Sizes{Top: 10, Row: 5})[0].Picks {
		from[p.Reason]++
	}
	if from["Because you watched Dark"] < 4 {
		t.Errorf("got %v", from)
	}
}

func TestDifferentMayShareALesserGenre(t *testing.T) {
	tastes := []Taste{watched("Heat", "Comedy", 1), watched("Dark", "Comedy", 1), watched("Up", "Drama", 1)}
	var titles []Title
	var ids []string
	for i, genres := range [][]string{{"Crime", "Drama"}, {"Western"}, {"Crime", "Drama"}, {"Drama", "Crime"}, {"Crime", "Comedy"}} {
		x := title(fmt.Sprintf("t%d", i), "")
		x.Genres, x.Score = genres, 8.5-float64(i)/10
		titles = append(titles, x)
		ids = append(ids, x.ID)
	}
	// Enough others that these aren't all top picks.
	for i := range 12 {
		x := title(fmt.Sprintf("c%02d", i), "Comedy")
		tastes[0].Leads = append(tastes[0].Leads, Lead{x.Key, 1})
		titles = append(titles, x)
	}
	order(t, build(tastes, nil, titles...), "Something different", ids[0], ids[1], ids[2])
}
