package feed

import (
	"fmt"
	"testing"
)

func TestRowsByMatch(t *testing.T) {
	a, b := watched("a", "Drama", 1), watched("b", "Comedy", 60)
	var titles []Title
	for i := range 120 { // a few like each, and many like neither, as a genre that most have says nothing
		x := title(fmt.Sprintf("x%d", i), "Romance")
		x.Votes = 500000
		switch {
		case i < 5:
			x.Score, x.Genres = 7, []string{"Drama", "Mystery"}
			a.Leads = append(a.Leads, Lead{Key: x.Key, Strength: 1})
		case i < 10:
			x.Score, x.Genres = 9, []string{"Comedy", "Crime"}
			b.Leads = append(b.Leads, Lead{Key: x.Key, Strength: 1})
		}
		titles = append(titles, x)
	}
	a.Genres, b.Genres = []string{"Drama", "Mystery"}, []string{"Comedy", "Crime"}
	in := input([]Taste{a, b}, titles...)
	first := func() string { return newRanker(in).becauseWatched()[0].about }
	was := first()
	Try.ByMatch = true
	defer func() { Try = Now }()
	if was == first() {
		t.Errorf("the first is %s either way", was)
	}
}
