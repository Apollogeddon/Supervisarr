package feed

import (
	"fmt"
	"slices"
	"testing"
)

func ids(picks []Pick) []string {
	var out []string
	for _, p := range picks {
		out = append(out, p.ID)
	}
	return out
}

func ago(t Title, days int) Title {
	t.Released, t.Year = now.AddDate(0, 0, -days), now.AddDate(0, 0, -days).Year()
	return t
}

func show(t Title) Title {
	t.Kind = "series"
	return t
}

func TestToCome(t *testing.T) {
	soon := func(id, genre string, days int) Title {
		x := ago(title(id, genre), -days)
		x.Votes, x.Score = 0, 0
		return x
	}
	next, behind, starring, disputed, listed := soon("next", "War", 300), soon("behind", "Drama", 9), soon("starring", "War", 30), soon("disputed", "Drama", 40), soon("listed", "War", 50)
	next.Franchise, behind.Franchise = "saga", "trio"
	starring.People = []Person{{Name: "Ann"}}
	disputed.Score, disputed.Votes = 2, 3 // of people who can't have seen it
	saga, trio := watched("saga1", "Drama", 2), title("trio2", "Drama")
	saga.Franchise, trio.Franchise = "saga", "trio"
	saga.People = []Person{{Name: "Ann", Maker: true}}
	no := watched("no", "Horror", 1)
	no.How, no.Like = TurnedDown, -1
	in := input([]Taste{saga, watched("x", "Drama", 1, "alike", "far"), no},
		next, behind, starring, disputed, trio, soon("alike", "Drama", 100), soon("far", "Drama", 500), soon("sooner", "Drama", 5), soon("later", "Drama", 250),
		soon("scary", "Horror", 5), soon("other", "War", 5), show(soon("series", "Drama", 20)), listed)
	in.Tastes[1].Leads = append(in.Tastes[1].Leads, Lead{Key: Key{Kind: "series", ID: "series"}, Strength: 1})
	got := made(in, 12)
	order(t, got, FilmsToCome, "alike", "next", "sooner", "disputed", "starring", "later")
	order(t, got, ShowsToCome, "series")
	order(t, got, "reason next", "The same series as saga1")
	order(t, got, "reason alike", "Because you watched x")
	for heading, titles := range got {
		if heading != FilmsToCome && slices.ContainsFunc(titles, func(id string) bool { return id == "alike" || id == "next" || id == "sooner" }) {
			t.Errorf("%s has what isn't out yet", heading)
		}
	}
}

func TestToComeByGenre(t *testing.T) {
	in := input([]Taste{watched("x", "Drama", 1), watched("y", "Crime", 1)})
	for i := range 8 {
		for _, genre := range []string{"Drama", "Crime"} {
			x := title(fmt.Sprint(genre, i), genre)
			in.Titles[x.Key] = x
		}
	}
	for _, genre := range []string{"Drama", "Crime"} {
		x := ago(title("soon"+genre, genre), -20)
		in.Titles[x.Key] = x
	}
	for _, g := range Genres(in, 18) {
		if g.Name != "Drama" && g.Name != "Crime" {
			continue
		}
		i := slices.IndexFunc(g.Rows, func(r Row) bool { return r.Heading == FilmsToCome })
		if i < 0 || !slices.Equal(ids(g.Rows[i].Picks), []string{"soon" + g.Name}) {
			t.Errorf("%s has %v", g.Name, g.Rows)
		}
	}
}

func TestToComeIsWellPlaced(t *testing.T) {
	var got []string
	for _, g := range groups {
		got = append(got, g.heading)
	}
	if !slices.Equal(got[len(got)-2:], []string{"Films to come", "Shows to come"}) {
		t.Errorf("got %q", got)
	}
}
