package feed

import (
	"fmt"
	"slices"
	"testing"
)

func forPlex(in Input, n int) map[string][]string {
	rows := map[string][]string{}
	for _, r := range ForPlex(in, Build(in, 18), n) {
		rows[r.Heading] = ids(r.Picks)
	}
	return rows
}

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

func TestLongRowsForPlex(t *testing.T) {
	in := input([]Taste{watched("x", "Drama", 1, names(5, "l")...)})
	for i := range 90 {
		x := title(fmt.Sprintf("f%02d", i), []string{"Drama", "Crime", "Comedy"}[i%3])
		in.Titles[x.Key] = x
	}
	page := Build(in, 18)
	rows := ForPlex(in, page, 40)
	i := slices.IndexFunc(page, func(r Row) bool { return r.Heading == top })
	if got := ids(rows[0].Picks); len(got) != 40 || !slices.Equal(got[:len(page[i].Picks)], ids(page[i].Picks)) {
		t.Errorf("got %d, %v", len(got), got)
	}
	seen := map[string]bool{}
	for _, id := range ids(rows[0].Picks) {
		if seen[id] {
			t.Errorf("%s is there twice", id)
		}
		seen[id] = true
	}
	for _, r := range page {
		if len(r.Picks) > 18 || r.Heading == FilmsOutNow || r.Heading == ShowsOutNow {
			t.Errorf("the page has %s with %d", r.Heading, len(r.Picks))
		}
	}
	// What a row had lately leaves room for others.
	first := page[i].Picks[0].Key
	in.Passed = map[Key]bool{first: true}
	if got := ids(ForPlex(in, page, 40)[0].Picks); len(got) != 40 || slices.Contains(got, first.ID) {
		t.Errorf("got %v", got)
	}
	// Even one title is worth a place in Plex.
	if got := forPlex(input(nil, title("only", "Drama")), 40); !slices.Equal(got[FilmsForYou], []string{"only"}) || len(got) != 4 {
		t.Errorf("got %v", got)
	}
}

func TestOutNow(t *testing.T) {
	disliked := watched("no", "Horror", 1)
	disliked.How, disliked.Like = TurnedDown, -1
	unknown, low, linked, sequel := ago(title("unknown", "Drama"), 20), ago(title("low", "Drama"), 20), ago(title("linked", "Drama"), 200), ago(title("sequel", "Drama"), 30)
	unknown.Votes, linked.Votes, low.Score, sequel.Franchise = 40, 40, 5, "saga"
	saga := watched("saga1", "Drama", 40)
	saga.Franchise = "saga"
	third, second := ago(title("third", "Drama"), 10), ago(title("second", "Drama"), 900)
	third.Franchise, second.Franchise = "trio", "trio"
	in := input([]Taste{watched("x", "Drama", 1, "linked"), saga, disliked},
		ago(title("fresh", "Drama"), 10), ago(title("older", "Drama"), 400), ago(title("old", "Drama"), 700), ago(title("soon", "Drama"), -10),
		ago(title("scary", "Horror"), 10), unknown, low, linked, sequel, third, second,
		show(ago(title("series", "Drama"), 50)), show(ago(title("oldseries", "Drama"), 900)))
	got := forPlex(in, 40)
	order(t, got, FilmsOutNow, "linked", "fresh", "sequel", "older")
	order(t, got, ShowsOutNow, "series") // and no old one to fill it up
}

func TestShare(t *testing.T) {
	picks := func(names string) []Pick {
		var out []Pick
		for _, n := range names {
			out = append(out, Pick{Title: title(string(n), "Drama")})
		}
		return out
	}
	for name, tc := range map[string]struct {
		you, fresh    string
		wants, least  int
		you2, lately2 string
	}{
		"nothing in common":           {"abc", "xyz", 2, 2, "abc", "xyz"},
		"the one for the user first":  {"abcd", "bxd", 2, 0, "abc", "xd"},
		"it wants none":               {"abc", "ab", 0, 0, "c", "ab"},
		"or fewer than none":          {"abc", "ab", -3, -2, "c", "ab"},
		"it would empty the other":    {"abcd", "abc", 4, 2, "cd", "ab"},
		"what is left counts":         {"abcd", "axbyc", 4, 3, "bcd", "axy"},
		"the best of both when short": {"abcd", "xab", 4, 2, "bcd", "xa"},
		"more than there are":         {"ab", "ab", 25, 6, "", "ab"},
		"only a new row":              {"", "ab", 5, 1, "", "ab"},
		"nothing new":                 {"ab", "", 5, 6, "ab", ""},
	} {
		you, lately := Share(picks(tc.you), picks(tc.fresh), tc.wants, tc.least)
		if !slices.Equal(ids(you), ids(picks(tc.you2))) || !slices.Equal(ids(lately), ids(picks(tc.lately2))) {
			t.Errorf("%s: got %v and %v", name, ids(you), ids(lately))
		}
	}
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
	for heading, titles := range forPlex(in, 40) {
		for _, id := range titles {
			if in.Titles[key(id)].Released.After(now) {
				t.Errorf("%s has %s, which isn't out yet", heading, id)
			}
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
	if i := slices.Index(got, "New and popular"); !slices.Equal(got[i+1:i+3], []string{"Films to come", "Shows to come"}) {
		t.Errorf("got %q", got)
	}
}
