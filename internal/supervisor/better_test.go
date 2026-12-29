package supervisor

import (
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// newCompared is a show that Sonarr looks after, with two episodes of each season, and a list of better copies.
func newCompared(t *testing.T, film bool) *living {
	t.Helper()
	have := map[int]string{101: "a", 102: "a", 201: "b", 202: "b"}
	if film {
		have = map[int]string{0: "a"}
	}
	seasons := []obj{{"seasonNumber": 0, "statistics": obj{"episodeFileCount": 1, "sizeOnDisk": 5}}}
	for _, n := range []int{1, 2} {
		seasons = append(seasons, obj{"seasonNumber": n, "statistics": obj{"episodeFileCount": 2, "sizeOnDisk": 10}})
	}
	return livingWith(t, film, false, have, obj{"tags": []int{}, "path": "/tv/One", "sizeOnDisk": 10, "seasons": seasons}, func(l *living, c *config.Config) {
		c.BetterCopies, c.DryRun = true, false
	})
}

// scored gives every file that there is a score.
func (l *living) scored(quality int, scores ...int) {
	l.files = nil
	for i, score := range scores {
		l.files = append(l.files, obj{"id": 101 + i, "size": 5, "customFormatScore": score, "releaseGroup": "GRP", "quality": obj{"quality": obj{"id": quality, "name": "WEBDL-1080p"}}})
	}
}

func scoredPack(name string, score int, seeders any, episodes ...int) obj {
	return with(pack(name, seeders, episodes...), obj{"qualityWeight": 200, "customFormatScore": score, "size": 30})
}

// looks has a search go by, and returns the list.
func (l *living) looks(t *testing.T, times int) BetterCopies {
	t.Helper()
	for range times {
		if err := l.lookForBetter(t.Context()); err != nil {
			t.Fatal(err)
		}
		l.clock = l.clock.Add(betterEvery)
	}
	out, err := l.BetterCopies(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestListsBetterCopies(t *testing.T) {
	t.Parallel()
	l := newCompared(t, false)
	l.scored(3, 50, 0, 50, 100)
	l.seasons = map[string][]obj{
		"1": {scoredPack("few", 300, 1, 101, 102), scoredPack("one", 250, 50, 101, 102), scoredPack("half", 400, 50, 101)},
		"2": {scoredPack("two", 80, 50, 201, 202)}, // no better than its second episode
	}
	first := l.looks(t, 1)
	if first.Of != 2 || first.Looked != 1 || first.Left != betterEvery || len(l.searches) != 1 {
		t.Errorf("after one look: %+v, searched %v", first, l.searches)
	}
	got := l.looks(t, 3)
	if got.Looked != 2 || len(got.Copies) != 1 || len(l.searches) != 2 {
		t.Fatalf("got %+v, searched %v", got, l.searches)
	}
	c := got.Copies[0]
	if c.Season != 1 || c.Better.Title != "one" || c.Score != 250 || c.HadScore != 0 || c.NewSize != 30 || c.OldSize != 10 || c.Episodes != 2 || c.Guess {
		t.Errorf("copy %+v", c)
	}
	if len(l.grabs) != 0 || len(l.writes) != 0 {
		t.Errorf("looking did something: grabbed %v, wrote %v", l.grabs, l.writes)
	}
	// It's only looked at again after a while, or once its files change.
	l.clock = l.clock.Add(betterAgain - time.Hour)
	if l.looks(t, 1); len(l.searches) != 2 {
		t.Errorf("searched again too soon: %v", l.searches)
	}
	l.titles[0]["seasons"].([]obj)[1]["statistics"].(obj)["sizeOnDisk"] = 11
	if now, err := l.BetterCopies(t.Context()); err != nil || len(now.Copies) != 0 || now.Looked != 1 {
		t.Errorf("after a change: %+v, %v", now, err)
	}
	if l.looks(t, 1); len(l.searches) != 3 {
		t.Errorf("not searched for after a change: %v", l.searches)
	}
	l.titles = nil
	l.looks(t, 1)
	if left, err := l.store.Better(t.Context()); err != nil || len(left) != 0 {
		t.Errorf("kept looks at titles that are gone: %v, %v", left, err)
	}
}

// The apps rate the quality of a release by an order of their own, and not by the profile.
func TestComparesByTheProfile(t *testing.T) {
	t.Parallel()
	const full, upgrade = "Existing file and the Quality profile does not allow upgrades", "Season pack does not meet the upgrade criteria. Upgradable: 0/2 (0%), Mode: All, Threshold: 100%"
	for name, tc := range map[string]struct {
		quality, weight int
		listed          bool
	}{
		"as good, and low in theirs":  {3, 100, true},
		"worse, and high in theirs":   {7, 900, false},
		"as good, and high in theirs": {3, 900, true},
	} {
		l := newCompared(t, false)
		l.scored(3, 0, 0, 0, 0)
		p := with(scoredPack("one", 230, 50, 101, 102), obj{"qualityWeight": tc.weight, "quality": obj{"quality": obj{"id": tc.quality}}, "rejections": []string{full, upgrade}})
		l.seasons = map[string][]obj{"1": {p}}
		if got := l.looks(t, 2); got.Looked != 2 || (len(got.Copies) == 1) != tc.listed {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestComparesAFilm(t *testing.T) {
	t.Parallel()
	l := newCompared(t, true)
	l.scored(3, 0)
	delete(l.files[0], "releaseGroup")
	l.single = map[string][]obj{"movie": {with(release("new", 50), obj{"qualityWeight": 200, "customFormatScore": 10, "size": 30})}}
	got := l.looks(t, 1)
	if len(got.Copies) != 1 || got.Copies[0].Season != 0 || !got.Copies[0].Guess {
		t.Errorf("got %+v", got)
	}
}

func TestComparesStreams(t *testing.T) {
	t.Parallel()
	l := newCompared(t, false)
	l.titles[0]["tags"] = []int{7}
	l.scored(3, 0, 0, 0, 0)
	l.seasons = map[string][]obj{"2": {scoredPack("two", 80, 50, 201, 202)}}
	if err := l.store.SetPlace(t.Context(), l.key(t.Context(), kindShow, 1), store.Place{Season: 2, Episode: 1}); err != nil {
		t.Fatal(err)
	}
	got := l.looks(t, 2)
	if got.Of != 1 || len(got.Copies) != 1 || got.Copies[0].Season != 2 || !got.Copies[0].Stream || len(l.searches) != 1 {
		t.Errorf("got %+v, searched %v", got, l.searches)
	}
}

func TestComparesAgainOnceAnIndexerIsBack(t *testing.T) {
	t.Parallel()
	l := newCompared(t, true)
	l.scored(3, 0)
	l.off = "Two"
	if got := l.looks(t, 1); got.Partly != 1 || len(got.Copies) != 0 || len(l.searches) != 1 {
		t.Fatalf("got %+v, searched %v", got, l.searches)
	}
	l.clock = l.clock.Add(betterBack)
	if l.looks(t, 1); len(l.searches) != 1 {
		t.Errorf("searched while it's still off: %v", l.searches)
	}
	l.off = ""
	l.single = map[string][]obj{"movie": {with(release("new", 50), obj{"qualityWeight": 200, "customFormatScore": 10, "size": 30})}}
	if got := l.looks(t, 1); got.Partly != 0 || len(got.Copies) != 1 || len(l.searches) != 2 {
		t.Errorf("once it's back: %+v, searched %v", got, l.searches)
	}
}

// What was found by other rules may be worse by these, so it isn't listed until it was looked for again.
func TestComparesAgainOnceTheRulesChange(t *testing.T) {
	t.Parallel()
	l := newCompared(t, true)
	l.scored(3, 0)
	l.single = map[string][]obj{"movie": {with(release("new", 50), obj{"qualityWeight": 200, "customFormatScore": 10, "size": 30})}}
	if got := l.looks(t, 1); len(got.Copies) != 1 || len(l.searches) != 1 {
		t.Fatalf("got %+v, searched %v", got, l.searches)
	}
	listed := func() BetterCopies {
		out, err := l.BetterCopies(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	l.extra = []obj{{"format": 9, "score": 0}}
	if got := l.looks(t, 1); len(got.Copies) != 1 || len(l.searches) != 1 {
		t.Errorf("a format without a score: %+v, searched %v", got, l.searches)
	}
	l.extra = []obj{{"format": 9, "score": -400}}
	if got := listed(); len(got.Copies) != 0 || got.Looked != 0 {
		t.Errorf("after the scores changed: %+v", got)
	}
	l.single["movie"][0]["customFormatScore"] = -390
	if got := l.looks(t, 1); len(got.Copies) != 0 || got.Looked != 1 || len(l.searches) != 2 {
		t.Errorf("looked for again: %+v, searched %v", got, l.searches)
	}
	l.cfg.Languages.Audio = config.Values{"English"}
	if got := listed(); got.Looked != 0 {
		t.Errorf("after the languages changed: %+v", got)
	}
}

func TestGoalIsMet(t *testing.T) {
	t.Parallel()
	g := arr.Goal{Weight: 2, Score: 150}
	for _, c := range []struct {
		weight, score int
		met           bool
	}{{201, 150, true}, {300, 200, true}, {201, 149, false}, {111, 900, false}} {
		if g.Met(c.weight, c.score) != c.met {
			t.Errorf("%d with score %d: met %v", c.weight, c.score, !c.met)
		}
	}
}
