package feed

import "testing"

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
