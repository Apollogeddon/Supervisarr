package feed

import (
	"fmt"
	"testing"
)

// Somebody who likes two kinds of title doesn't want both in one.
func TestLikeOneFavouriteRatherThanABitOfEach(t *testing.T) {
	of := func(id string, genres ...string) Title {
		x := title(id, genres[0])
		x.Genres = genres
		return x
	}
	var tastes []Taste
	for _, id := range []string{"1", "2", "3"} {
		dark, light := watched("dark"+id, "Crime", 1), watched("light"+id, "Comedy", 1)
		dark.Genres, light.Genres = []string{"Crime", "Mystery"}, []string{"Comedy", "Family"}
		tastes = append(tastes, dark, light)
	}
	both, one := of("both", "Crime", "Comedy"), of("one", "Crime", "Mystery")
	r := newRanker(input(tastes, both, one, of("other", "War", "Family")))
	if r.near(one) <= r.near(both) {
		t.Errorf("one %.2f, both %.2f", r.near(one), r.near(both))
	}
	if other := show(of("show", "Crime", "Mystery")); r.near(other) != 0 {
		t.Errorf("a show is like films: %.2f", r.near(other))
	}
}

func TestWhyWhenItIsLikeOneInTheLibrary(t *testing.T) {
	kept := watched("shelf", "Drama", 0, "a")
	kept.How, kept.Like = Kept, 0.2
	for want, tastes := range map[string][]Taste{
		"Like shelf, in your library": {kept},
		"Because you watched seen":    {kept, watched("seen", "Drama", 1, "a")},
	} {
		in := input(tastes, title("a", "Drama"))
		if got := newRanker(in).why(in.Titles[key("a")]); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestReasonsFitTheirRow(t *testing.T) {
	again := watched("old", "Drama", 1, "new")
	again.Name, again.Year = "One Name", 2010
	remake, other := title("new", "Drama"), title("other", "Comedy")
	remake.Name = again.Name
	other.Genres = []string{"Comedy", "Drama"}
	r := newRanker(input([]Taste{again, watched("x", "Drama", 1), watched("y", "Comedy", 100)}, remake, other, title("rare", "War")))
	if got := r.why(remake); got != "Because you watched One Name (2010)" {
		t.Error(got)
	}
	if got := r.why(other); got != "For your taste in drama" {
		t.Error(got)
	}
	r.only = "Comedy"
	if got := r.why(other); got != "For your taste in comedy" {
		t.Error(got)
	}
}

func TestOneGenreOrFavouriteDoesNotLeadADiscoveryRow(t *testing.T) {
	var titles []Title
	a, b := watched("a", "Horror", 1), watched("b", "War", 200)
	for i := range 24 {
		x := title(fmt.Sprintf("x%02d", i), "Horror")
		x.Score, x.Votes = 8.5, 9000
		to := &a
		if i >= 12 {
			x.Genres, x.Score, to = []string{[]string{"War", "Western", "Crime"}[i%3]}, 7.9, &b
		}
		to.Leads = append(to.Leads, Lead{Key: x.Key, Strength: 1})
		titles = append(titles, x)
	}
	count := func(l list, r *ranker, n, first int) (horror, of int) {
		picks := r.pick(l, map[Key]bool{}, n)
		for _, p := range picks[:min(len(picks), first)] {
			if p.Genres[0] == "Horror" {
				horror++
			}
		}
		return horror, len(picks)
	}
	r := newRanker(input([]Taste{a, b}, titles...))
	l := list{keys: r.all(Title.film), score: r.score, reason: r.why}
	if horror, _ := count(l, r, 16, 8); horror < 5 {
		t.Errorf("without a limit there are only %d, so this shows nothing", horror)
	}
	l.spread = true
	if horror, of := count(l, r, 16, 8); horror != 4 || of != 16 {
		t.Errorf("%d of the first 8 are horror, and the row has %d", horror, of)
	}
	l.keys = l.keys[:12] // with nothing else there is still a row
	if _, of := count(l, r, 16, 8); of != 12 {
		t.Errorf("only %d are left", of)
	}
}

func TestDiscoveryRowsHaveOnlyTheBestFew(t *testing.T) {
	a, b := watched("Far Shore", "Drama", 1), watched("Low Tide", "Drama", 9)
	var titles []Title
	for i := range 20 {
		x := title(fmt.Sprintf("w%02d", i), []string{"War", "Western", "Crime", "Mystery", "Music"}[i%5])
		x.Score, x.Votes = 9-float64(i)/20, 1e6
		titles = append(titles, x)
		a.Leads = append(a.Leads, Lead{Key: x.Key, Strength: 1})
	}
	titles[0].Name = "low tide" // a remake of one that was watched
	in := input([]Taste{a, b}, titles...)
	r := newRanker(in)
	for _, k := range r.different().keys {
		if k == titles[0].Key {
			t.Error("a remake of what was watched is something else")
		}
	}
	found := false
	for _, row := range Build(in, 12) {
		if row.Heading == "A bit different" {
			found = true
			if len(row.Picks) != 6 {
				t.Errorf("it has %d", len(row.Picks))
			}
		}
	}
	if !found {
		t.Error("there is no such row")
	}
}
