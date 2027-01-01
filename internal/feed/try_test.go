package feed

import (
	"fmt"
	"testing"
)

func TestRowsByMatch(t *testing.T) {
	a, b := watched("a", "Drama", 1), watched("b", "Comedy", 60)
	var titles []Title
	for i := range 120 {
		x := title(fmt.Sprintf("x%d", i), "Drama")
		x.Score, x.Genres = 7, []string{"Drama", "Mystery"}
		if i >= 60 {
			x = title(fmt.Sprintf("x%d", i), "Comedy")
			x.Score, x.Genres = 9, []string{"Comedy", "Crime"}
		}
		titles = append(titles, x)
		if to := &a; i < 5 || i >= 60 && i < 65 {
			if i >= 60 {
				to = &b
			}
			to.Leads = append(to.Leads, Lead{Key: x.Key, Strength: 1})
		}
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
