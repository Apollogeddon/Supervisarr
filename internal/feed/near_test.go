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
