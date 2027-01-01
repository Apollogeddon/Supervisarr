package supervisor

import (
	"fmt"
	"slices"
	"sync/atomic"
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
		c.BetterCopies, c.BetterCopiesGain, c.DryRun = true, 0, false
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
	for _, f := range l.files {
		f["sceneName"] = "One.1080p.WEB-DL-GRP"
	}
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
	if c.Season != 1 || c.Better.Title != "one" || c.Score != 250 || c.HadScore != 0 || c.Gain != 225 || c.NewSize != 30 || c.OldSize != 10 || c.Episodes != 2 || c.Guess {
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

// A search that fails each time would ask every indexer all day.
func TestWaitsLongerEachTimeALookFails(t *testing.T) {
	t.Parallel()
	l := newCompared(t, true)
	l.scored(3, 0)
	l.broken = map[string]bool{"GET release": true}
	for i, wait := range []time.Duration{retryFailed, time.Hour, 4 * time.Hour, 16 * time.Hour, betterBack, betterBack} {
		if err := l.lookForBetter(t.Context()); err != nil {
			t.Fatal(err)
		}
		looks, err := l.store.Better(t.Context())
		if err != nil || len(looks) != 1 {
			t.Fatalf("looks %v, %v", looks, err)
		}
		for _, look := range looks {
			if got := (betterOf{size: look.Size, rules: look.Rules}).again(look, nil).Sub(l.clock); !look.Failed || got != wait {
				t.Errorf("try %d: failed %v, again after %s, want %s", i+1, look.Failed, got, wait)
			}
		}
		l.clock = l.clock.Add(wait)
	}
	l.broken = nil
	if got := l.looks(t, 1); got.Failed != 0 || got.Looked != 1 {
		t.Errorf("once it works: %+v", got)
	}
}

func TestLeavesALookThatIsTooSlowForADay(t *testing.T) {
	t.Parallel()
	l := newCompared(t, false)
	l.scored(3, 0, 0, 0, 0)
	l.slow, l.Supervisor.sonarr.SearchTimeout = true, 30*time.Millisecond
	var searches atomic.Int32
	l.onSearch = func() { searches.Add(1) }
	if got := l.looks(t, 2); got.Failed != 2 { // each season once
		t.Fatalf("got %+v", got)
	}
	before := searches.Load()
	l.clock = l.clock.Add(betterBack - 3*betterEvery)
	if l.looks(t, 1); searches.Load() != before {
		t.Error("searched again within a day")
	}
	l.clock = l.clock.Add(2 * betterEvery)
	if l.looks(t, 1); searches.Load() != before+1 {
		t.Error("not searched for again after a day")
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

// A changed score only has what was found rated again, as another search would find the same.
func TestRatesWhatWasFoundAgain(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change   func(l *living)
		searches int
		title    string
	}{
		"another score":       {func(l *living) { l.extra = []obj{{"format": 9, "score": 500}} }, 1, "other"},
		"too low a score":     {func(l *living) { l.extra = []obj{{"format": 8, "score": -9000}, {"format": 9, "score": 5}} }, 1, "other"},
		"a language":          {func(l *living) { l.cfg.Languages.Audio = config.Values{"English"} }, 1, "new"},
		"what a format takes": {func(l *living) { l.extra, l.formats = []obj{{"format": 9, "score": 500}}, []obj{{"id": 9}} }, 2, "other"},
		"after a month": {func(l *living) {
			l.extra = []obj{{"format": 9, "score": 500}}
			l.clock = l.clock.Add(betterAgain)
		}, 2, "other"},
		"other files": {func(l *living) {
			l.extra = []obj{{"format": 9, "score": 500}}
			l.titles[0]["sizeOnDisk"] = 11
		}, 2, "other"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newCompared(t, true)
			l.scored(3, 0)
			l.extra = []obj{{"format": 8, "score": 100}, {"format": 9, "score": 50}}
			found := func(title string, format, score int) obj {
				return with(release(title, 50), obj{"qualityWeight": 200, "size": 30, "customFormatScore": score, "customFormats": []obj{{"id": format, "name": title}}})
			}
			l.single = map[string][]obj{"movie": {found("new", 8, 100), found("other", 9, 50)}}
			first := l.looks(t, 1)
			if len(first.Copies) != 1 || first.Copies[0].Better.Title != "new" {
				t.Fatalf("got %+v", first)
			}
			c.change(l)
			l.single = map[string][]obj{"movie": {found("new", 8, 100), found("other", 9, 500)}}
			got := l.looks(t, 1)
			if len(l.searches) != c.searches || len(got.Copies) != 1 || got.Copies[0].Better.Title != c.title {
				t.Fatalf("searched %v, got %+v", l.searches, got)
			}
			if at := got.Copies[0].At; c.searches == 1 && !at.Equal(first.Copies[0].At) {
				t.Errorf("counts as a search at %s", at)
			}
		})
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

func TestOffersAPackForTheSeasonsThatItHas(t *testing.T) {
	t.Parallel()
	four := []int{101, 102, 201, 202}
	wide := func(name string, score, size int) obj {
		return with(seriesPack(name, 50, four), obj{"qualityWeight": 200, "customFormatScore": score, "size": size})
	}
	both := func(more ...obj) map[string][]obj {
		return map[string][]obj{"1": append([]obj{wide("all", 100, 24)}, more...), "2": {wide("all", 100, 24)}}
	}
	for name, tc := range map[string]struct {
		scores []int
		found  map[string][]obj
		want   []string
	}{
		"once, for both":                {[]int{0, 0, 0, 0}, both(), []string{"all [1 2]"}},
		"not when a season is as good":  {[]int{0, 0, 100, 0}, both(), nil},
		"a season of its own is better": {[]int{0, 0, 0, 0}, both(scoredPack("one", 250, 50, 101, 102)), []string{"one []"}},
		"a season of its own is worse":  {[]int{0, 0, 0, 0}, both(scoredPack("one", 60, 50, 101, 102)), []string{"all [1 2]"}},
	} {
		l := newCompared(t, false)
		l.scored(3, tc.scores...)
		l.seasons = tc.found
		got := l.looks(t, 3)
		var listed []string
		for _, c := range got.Copies {
			listed = append(listed, fmt.Sprint(c.Better.Title, " ", c.Seasons))
		}
		if !slices.Equal(listed, tc.want) {
			t.Errorf("%s: listed %v", name, listed)
			continue
		}
		if len(listed) == 1 && got.Copies[0].Seasons != nil {
			if c := got.Copies[0]; !c.Whole || c.OldSize != 20 || c.NewSize != 24 || c.Gain != 100 || c.Episodes != 4 {
				t.Errorf("%s: %+v", name, c)
			}
			// It's of no use once one of its seasons is something else.
			l.titles[0]["seasons"].([]obj)[2]["statistics"].(obj)["sizeOnDisk"] = 11
			if now, err := l.BetterCopies(t.Context()); err != nil || slices.ContainsFunc(now.Copies, func(c BetterCopy) bool { return c.Seasons != nil }) {
				t.Errorf("%s: after a change: %+v, %v", name, now, err)
			}
		}
	}
}

func TestListsWhatIsWorthIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		had, score, size int
		stream, listed   bool
	}{
		"few points":                      {100, 140, 5, false, false},
		"enough":                          {100, 150, 5, false, true},
		"enough, but twice the size":      {100, 150, 10, false, false},
		"twice as many and the size":      {100, 200, 10, false, true},
		"a stream takes no space":         {100, 150, 90, true, true},
		"few points for a stream":         {100, 140, 5, true, false},
		"what the app refuses goes first": {-10000, 0, 9, false, true},
	} {
		l := newCompared(t, true)
		l.cfg.BetterCopiesGain = 50
		if tc.stream {
			l.titles[0]["tags"] = []int{7}
		}
		l.scored(3, tc.had)
		l.single = map[string][]obj{"movie": {with(release("new", 50), obj{"qualityWeight": 200, "customFormatScore": tc.score, "size": tc.size})}}
		if got := l.looks(t, 1); got.Looked != 1 || (len(got.Copies) == 1) != tc.listed {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// The app rates a file at 0 once it lost the name of its release, so the same one looks better.
func TestKnowsWhatItCannotRate(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		file          obj
		title         string
		size          int
		listed, guess bool
	}{
		"the same one":       {obj{}, "One.S01.1080p.x265-GRP [Site]", 10, false, false},
		"of another size":    {obj{}, "One.S01.1080p.x265-GRP", 14, true, true},
		"by another group":   {obj{}, "One.S01.1080p.x265-OTHER", 10, true, true},
		"rated by its name":  {obj{"sceneName": "One.S01E01.1080p-GRP"}, "One.S01.1080p.x265-GRP", 10, true, false},
		"rated by its group": {obj{"customFormats": []obj{{"id": 4}}}, "One.S01.1080p.x265-OTHER", 10, true, false},
	} {
		l := newCompared(t, false)
		l.scored(3, 0, 0, 0, 0)
		for _, f := range l.files {
			with(f, tc.file)
		}
		l.seasons = map[string][]obj{"1": {with(scoredPack(tc.title, 230, 50, 101, 102), obj{"size": tc.size})}}
		got := l.looks(t, 2)
		if (len(got.Copies) == 1) != tc.listed || tc.listed && got.Copies[0].Guess != tc.guess {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A better quality is one whatever the score should be.
	l := newCompared(t, false)
	l.scored(3, 0, 0, 0, 0)
	l.seasons = map[string][]obj{"1": {with(scoredPack("One.S01.1080p.x265-OTHER", 0, 50, 101, 102), obj{"qualityWeight": 300})}}
	if got := l.looks(t, 2); len(got.Copies) != 1 || got.Copies[0].Guess {
		t.Errorf("by quality: %+v", got)
	}
}
