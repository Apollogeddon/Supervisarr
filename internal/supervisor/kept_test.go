package supervisor

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func TestTheLibraryCountsForLessThanWhatWasWatched(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, nil, nil, nil)
	l := &learner{Supervisor: h.Supervisor, seen: map[feed.Key]*viewing{}, wanted: map[feed.Key]int{}, held: map[feed.Key]bool{}, kept: map[feed.Key]bool{}}
	add := func(kind string, n int) {
		for i := range n {
			key := feed.Key{Kind: kind, ID: fmt.Sprintf("%s%d", kind, i)}
			l.seen[key], l.held[key], l.kept[key] = &viewing{}, true, true
		}
	}
	sum := func() (all float64, kinds map[string]int) {
		kinds = map[string]int{}
		for _, x := range l.tastes() {
			if x.How == feed.Kept {
				all += x.Weight(testNow)
				kinds[x.Kind]++
			}
		}
		return all, kinds
	}
	l.seen[feed.Key{Kind: kindFilm, ID: "streamed"}], l.held[feed.Key{Kind: kindFilm, ID: "streamed"}] = &viewing{}, true
	add(kindFilm, 3)
	if all, kinds := sum(); math.Abs(all-3*likeKept) > 0.001 || kinds[kindFilm] != 3 {
		t.Errorf("a few count for %.2f: %v", all, kinds)
	}
	add(kindFilm, 400)
	add(kindShow, 100)
	if all, kinds := sum(); math.Abs(all-keptShare*fewWatched) > 0.001 || kinds[kindFilm] != maxKept/2 || kinds[kindShow] != maxKept/2 {
		t.Errorf("hundreds count for %.2f: %v", all, kinds)
	}
	for i := range 20 {
		l.seen[feed.Key{Kind: kindFilm, ID: fmt.Sprintf("seen%d", i)}] = &viewing{watched: true, at: testNow}
	}
	if all, _ := sum(); math.Abs(all-keptShare*20) > 0.001 {
		t.Errorf("next to 20 that were watched they count for %.2f", all)
	}
	l.seen, l.kept = map[feed.Key]*viewing{}, map[feed.Key]bool{}
	add(kindFilm, 1)
	l.marks = []store.Marked{{Kind: kindFilm, ID: kindFilm + "0", Mark: store.NotInterested}}
	if all, kinds := sum(); all != 0 {
		t.Errorf("one that isn't wanted counts: %v", kinds)
	}
}

func TestWhatListsAFavouriteLeadsBackToIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, nil, nil, nil)
	l := &learner{Supervisor: h.Supervisor}
	like := func(kind, id string) map[string]any {
		return map[string]any{"title": id, "type": kind, "Similar": []map[string]string{{"guid": "plex://movie/aa"}}}
	}
	for key, a := range map[string]any{"about aa": like("movie", "aa"), "about bb": like("movie", "bb"), "about cc": like("show", "cc"), "about dd": "broken", "name ee": like("movie", "ee")} {
		body, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.store.Cache(t.Context(), key, body, testNow); err != nil {
			t.Fatal(err)
		}
	}
	bb := feed.Lead{Key: feed.Key{Kind: kindFilm, ID: "bb"}, Strength: 1}
	tastes := []feed.Taste{{Title: feed.Title{Key: feed.Key{Kind: kindFilm, ID: "aa"}}, Leads: []feed.Lead{bb}}}
	if err := l.fromKnown(t.Context(), tastes); err != nil {
		t.Fatal(err)
	}
	// What the favourite lists itself stays as it is.
	if got := fmt.Sprint(tastes[0].Leads); got != fmt.Sprint([]feed.Lead{bb, {Key: feed.Key{Kind: kindShow, ID: "cc"}, Strength: backStrength}}) {
		t.Errorf("got %v", got)
	}
}
