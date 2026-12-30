package supervisor

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/lang"
)

const (
	web  = 100
	disc = 200
)

// has builds what there is of a show: the torrent and weight of each season, each with two episodes.
func ofSeasons(seasons ...string) copies {
	o := copies{kind: kindShow, id: 1}
	for i, s := range seasons {
		name, weight, _ := strings.Cut(s, ":")
		for e := 1; e <= 2; e++ {
			h := held{file: 100*(i+1) + e, names: []string{name}, from: arr.Origin{Hash: name}, weight: 100 * map[string]int{"web": web, "disc": disc}[weight]}
			h.ID, h.Season, h.Number = 100*(i+1)+e, i+1, e
			o.have = append(o.have, h)
		}
	}
	return o
}

func rel(name string, weight int, episodes ...int) Copy {
	r := arr.Release{GUID: name, Title: name, Hash: name, Seeders: 50, Weight: 100 * weight, FullSeason: len(episodes) > 1}
	for _, e := range episodes {
		r.Episodes = append(r.Episodes, struct {
			ID int `json:"id"`
		}{e})
	}
	return Copy{Release: r, ID: copyID(r)}
}

func eps(seasons ...int) (out []int) {
	for _, n := range seasons {
		out = append(out, 100*n+1, 100*n+2)
	}
	return out
}

func pick(o copies, scope Scope, from int, releases ...Copy) picker {
	around, _ := o.of(from)
	p := picker{copies: o, scope: scope, around: around, first: o.about(scope, around), min: 10, partly: true}
	for _, c := range releases {
		if c.Replaces, _ = p.takes(c.Release); len(c.Replaces) > 0 {
			p.releases = append(p.releases, c)
		}
	}
	return p
}

// says is a choice in short: its releases, and the episodes that each replaces.
func listed(choices []Choice) (out []string) {
	for _, c := range choices {
		var parts []string
		for _, p := range c.Parts {
			ids := []int{}
			for _, h := range p.Replaces {
				ids = append(ids, h.ID)
			}
			parts = append(parts, fmt.Sprint(p.Title, ids))
		}
		out = append(out, strings.Join(parts, " + "))
	}
	return out
}

func TestWidensASwapOnlyToWorseCopies(t *testing.T) {
	t.Parallel()
	// Seasons 1 and 2 are from one torrent. The new pack is better than what there is of season 3, and as
	// good as what there is of season 4.
	have := ofSeasons("a:web", "a:web", "b:web", "c:disc")
	all := rel("all", disc, eps(1, 2, 3, 4)...)
	good, _ := pick(have, "", 101, all).choices()
	equal(t, "suggested", listed(good), []string{"all[101 102 201 202 301 302]"})
	if stays := good[0].Stays; len(stays) != 2 || stays[0].Season != 4 {
		t.Errorf("stays %+v", stays)
	}
	// The one that it's opened from goes whatever its rating is.
	good, _ = pick(have, "", 401, rel("worse", web, eps(1, 2, 3, 4)...)).choices()
	equal(t, "from the best", listed(good), []string{"worse[401 402]"})
	for scope, want := range map[Scope]string{
		ScopeShow: "all[101 102 201 202 301 302 401 402]", ScopeSeason(4): "all[401 402]", ScopeSeasons([]int{2, 3}): "all[201 202 301 302]", ScopeEpisode(402): "all[402]",
	} {
		good, _ = pick(have, scope, 101, all).choices()
		equal(t, string(scope), listed(good), []string{want})
	}
	// A better score counts when the quality is the same.
	have.have[6].score, have.have[7].score = 5, 0
	all.Score = 3
	good, _ = pick(have, "", 101, all).choices()
	equal(t, "by score", listed(good), []string{"all[101 102 201 202 301 302 402]"})
}

func TestTellsWhetherTheBestBeatsWhatThereIs(t *testing.T) {
	t.Parallel()
	scored := func(name string, weight, score int) Copy {
		c := rel(name, weight, eps(1)...)
		c.Score = score
		return c
	}
	loses := scored("loses", disc, 0)
	loses.Changes = []lang.Change{{Effect: lang.Loses}}
	for name, x := range map[string]struct {
		copy Copy
		had  [2]int // the scores of both episodes
		want bool
	}{
		"better quality":      {scored("a", disc, 0), [2]int{200, 200}, true},
		"better score":        {scored("a", web, 80), [2]int{30, 30}, true},
		"worse score":         {scored("a", web, 80), [2]int{200, 200}, false},
		"the same":            {scored("a", web, 80), [2]int{80, 80}, false},
		"better for one":      {scored("a", web, 80), [2]int{80, 30}, true},
		"worse for one":       {scored("a", web, 80), [2]int{200, 30}, false},
		"loses your language": {loses, [2]int{0, 0}, false},
	} {
		have := ofSeasons("mine:web")
		have.have[0].score, have.have[1].score = x.had[0], x.had[1]
		p := pick(have, ScopeShow, 101, x.copy)
		if got := p.beats(Choice{ID: x.copy.ID, Parts: p.releases}); got != x.want {
			t.Errorf("%s: %v", name, got)
		}
		have.have[0].download, have.have[1].download = true, true
		if p := pick(have, ScopeShow, 101, x.copy); name != "loses your language" && !p.beats(Choice{Parts: p.releases}) {
			t.Errorf("%s: doesn't beat a download", name)
		}
	}
}

func TestOffersPacksAndMixes(t *testing.T) {
	t.Parallel()
	six := ofSeasons("a:web", "b:web", "c:web", "d:web", "e:web", "f:web")
	one := ofSeasons("x:web", "x:web", "x:web")
	each := []Copy{rel("s1", disc, eps(1)...), rel("s2", disc, eps(2)...), rel("s3", disc, eps(3)...)}
	for name, c := range map[string]struct {
		have     copies
		scope    Scope
		releases []Copy
		want     []string
	}{
		"six packs to one":   {six, ScopeShow, []Copy{rel("all", disc, eps(1, 2, 3, 4, 5, 6)...), rel("best", disc+1, eps(1)...)}, []string{"all" + fmt.Sprint(eps(1, 2, 3, 4, 5, 6))}},
		"one to a pack each": {one, "", each, []string{"s1[101 102] + s2[201 202] + s3[301 302]"}},
		"one is as good as a pack each": {
			one, "", append(each, rel("all", disc, eps(1, 2, 3)...)),
			[]string{"all[101 102 201 202 301 302]", "s1[101 102] + s2[201 202] + s3[301 302]"},
		},
		"a pack each is better": {
			one, "", append(each, rel("all", web+1, eps(1, 2, 3)...)),
			[]string{"s1[101 102] + s2[201 202] + s3[301 302]", "all[101 102 201 202 301 302]"},
		},
		"a mix":                        {one, "", []Copy{rel("s1-2", web, eps(1, 2)...), each[0], each[2]}, []string{"s1-2[101 102 201 202] + s3[301 302]"}},
		"a mix with something missing": {one, "", []Copy{each[0], rel("e1", web, 301)}, []string{"s1[101 102] + e1[301]"}},
		"separate episodes":            {one, ScopeSeason(1), []Copy{rel("e1", web, 101), rel("better", disc, 101), rel("e2", web, 102)}, []string{"better[101] + e2[102]"}},
		"the current copy":             {one, "", []Copy{rel("x", disc, eps(1, 2, 3)...)}, nil},
		"one episode from a pack":      {one, ScopeEpisode(201), []Copy{rel("e", disc, 201), rel("s2", disc, eps(2)...)}, []string{"s2[201]", "e[201]"}},
	} {
		good, _ := pick(c.have, c.scope, 101, c.releases...).choices()
		equal(t, name, listed(good), c.want)
		if name == "a mix with something missing" {
			if m := good[0].Missing; len(m) != 3 || m[0].ID != 201 || m[2].ID != 302 {
				t.Errorf("missing %+v", m)
			}
		}
	}
}

// offered waits for the searches of a swap.
func offered(t *testing.T, s *Supervisor, kind string, scope Scope, episode int) Offered {
	t.Helper()
	for range 500 {
		o, err := s.OfferSwap(t.Context(), kind, 1, scope, episode)
		if err != nil {
			t.Fatal(err)
		}
		if !o.Searching {
			return o
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("still searching")
	return Offered{}
}

func ids(choices []Choice) (out []string) {
	for _, c := range choices {
		out = append(out, c.Parts[0].Title)
	}
	return out
}

func TestOffersOtherCopiesOfAFilm(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	r := func(name string, more obj) obj {
		return with(obj{"guid": name, "indexerId": 1, "title": name, "infoHash": name, "seeders": 50, "mappedMovieId": 1}, more)
	}
	no := func(why ...string) obj { return obj{"approved": false, "rejections": why} }
	l.single = map[string][]obj{"movie": {
		r("good", no("Existing file on disk meets cutoff: Bluray-1080p", "Movie is not monitored")),
		r("weak", obj{"approved": true, "seeders": 2}),
		r("other", obj{"approved": true}),
		r("Old.OLD", obj{"approved": true}), // by its name
		r("big", no("30 GB is too big, maximum size is 20 GB")),
		r("Film 2020 HDCAM", obj{"approved": true}),
		r("Film 2020 TS", obj{"approved": true, "quality": obj{"quality": obj{"name": "TELESYNC"}}}),
		r("another film", obj{"approved": true, "mappedMovieId": 2}),
		r("unknown", no("Unknown Movie. Unable to match to correct movie using release title.")),
		r("fake", obj{"approved": true}),
	}}
	ctx := serverWide(t.Context())
	if err := l.noteFake(ctx, grabbed{kind: kindFilm, id: 1, name: "fake"}); err != nil {
		t.Fatal(err)
	}
	if err := l.Swap(ctx, kindFilm, 1, Picked{}); !errors.Is(err, ErrNotSearched) {
		t.Errorf("before a search: %v", err)
	}
	o := offered(t, l.Supervisor, kindFilm, "", 0)
	equal(t, "choices", ids(o.Choices), []string{"good", "other", "weak"})
	equal(t, "turned down", ids(o.TurnedDown), []string{"big"})
	offered(t, l.Supervisor, kindFilm, "", 0)
	if len(l.searches) != 1 {
		t.Errorf("opening it again searched again: %v", l.searches)
	}
	for _, id := range []string{"", "good", copyID(arr.Release{GUID: "Old.OLD", IndexerID: 1})} {
		if err := l.Swap(ctx, kindFilm, 1, Picked{Choice: id}); !errors.Is(err, ErrOldChoice) {
			t.Errorf("picked %q: %v", id, err)
		}
	}
	// One that the rules turn down can still be had, and the old copy only goes on the list when asked.
	l.names["big"] = obj{"title": "big", "movie": obj{"id": 1}}
	l.sends("big", 1, []int{0}, "big/big.mkv")
	if err := l.Swap(ctx, kindFilm, 1, Picked{Choice: o.TurnedDown[0].ID}); err != nil {
		t.Fatal(err)
	}
	if err := l.Swap(ctx, kindFilm, 1, Picked{Choice: o.TurnedDown[0].ID}); !errors.Is(err, ErrSwapping) {
		t.Errorf("twice: %v", err)
	}
	l.goOn(time.Minute)
	if l.from(t, 0) != "big" {
		t.Errorf("file from %q", l.from(t, 0))
	}
	if never, _ := l.store.SwappedOut(ctx, "movie/1"); len(never) != 0 {
		t.Errorf("won't pick %v again", never)
	}
}

func TestNeverPicksASwappedCopyAgainWhenAsked(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "a", 201: "b"})
	for _, id := range []int{101, 201} {
		l.names[fmt.Sprint(id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}}
	}
	l.season = []obj{with(seriesPack("new", 50, []int{101, 201}), obj{"infoHash": "new"})}
	l.sends("new", 1, []int{101, 201}, "new/101.mkv", "new/201.mkv")
	o := offered(t, l.Supervisor, kindShow, ScopeShow, 0)
	if err := l.Swap(t.Context(), kindShow, 1, Picked{Scope: ScopeShow, Choice: o.Choices[0].ID, Never: true}); err != nil {
		t.Fatal(err)
	}
	l.goOn(time.Minute)
	never, _ := l.store.SwappedOut(t.Context(), "series/1")
	slices.Sort(never)
	equal(t, "never", never, []string{"Old a", "Old b"})
	if fmt.Sprint(l.wanted) != "[[101 201]]" {
		t.Errorf("grabbed for %v", l.wanted)
	}
}

func TestSwapsWithAPackPickedForASeason(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "x", 102: "x", 201: "x", 202: "x"})
	p := func(name string, episodes ...int) obj {
		return with(pack(name, 50, episodes...), obj{"infoHash": name})
	}
	l.seasons = map[string][]obj{"1": {p("s1", 101, 102), p("other1", 101, 102)}, "2": {p("s2", 201, 202)}}
	o := offered(t, l.Supervisor, kindShow, "", 0)
	if o.Of != 2 || o.Done != 2 || !o.Choices[0].Each() {
		t.Fatalf("offered %+v", o)
	}
	if torrents, goes := o.Old(o.Choices[0]); torrents != 1 || !goes {
		t.Errorf("replaces %d torrents, which go: %v", torrents, goes)
	}
	other := o.Choices[0].Others[1][1].ID
	if err := l.Swap(t.Context(), kindShow, 1, Picked{Choice: eachSeason, Seasons: map[int]string{2: other}}); !errors.Is(err, ErrOldChoice) {
		t.Errorf("a pack of another season: %v", err)
	}
	if err := l.Swap(t.Context(), kindShow, 1, Picked{Choice: eachSeason, Seasons: map[int]string{1: other}}); err != nil {
		t.Fatal(err)
	}
	r, _ := l.pending(t, "series/1")
	if len(r.Parts) != 2 || r.Parts[0].Release.Title != "other1" || r.Parts[1].Release.Title != "s2" || r.Parts[1].Season != 2 {
		t.Errorf("parts %+v", r.Parts)
	}
}

func TestKeepsLookingForAnotherCopy(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
	l.sends("new", 1, []int{0}, "new/new.mkv")
	if err := l.KeepLooking(t.Context(), kindFilm, 1, Picked{}); err != nil {
		t.Fatal(err)
	}
	l.single = map[string][]obj{"movie": {
		with(release("Old old", 50), obj{"infoHash": "old"}), with(release("big", 50), obj{"approved": false, "rejections": []string{"too big"}}),
	}}
	l.pass(t)
	if len(l.searches) != 0 {
		t.Error("searched at once, though the dialog just had")
	}
	l.clock = l.clock.Add(retryAfter)
	l.pass(t)
	if len(l.searches) != 1 || len(l.grabs) != 0 {
		t.Fatalf("searched %v, grabbed %v", l.searches, l.grabs)
	}
	d, err := l.Details(t.Context(), kindFilm, 1)
	if err != nil || d.Swap == nil || !d.Swap.Looking || !d.Swap.Next.After(l.clock) {
		t.Errorf("state %+v, %v", d.Swap, err)
	}
	l.single["movie"] = append(l.single["movie"], with(release("new", 50), obj{"infoHash": "new"}))
	l.clock = l.clock.Add(retryAfter)
	l.pass(t)
	l.goOn(time.Minute)
	if l.from(t, 0) != "new" {
		t.Errorf("file from %q, grabbed %v", l.from(t, 0), l.grabs)
	}
	if err := l.StopSwap(t.Context(), kindFilm, 1); !errors.Is(err, ErrNothingToSwap) {
		t.Errorf("stopping nothing: %v", err)
	}
}

func TestADryRunOnlySaysWhatItWouldSwap(t *testing.T) {
	t.Parallel()
	r := &fakeArr{
		titles: []obj{movie(1, obj{"hasFile": true, "movieFile": obj{"id": 5}})}, single: map[string][]obj{"movie": {release("good", 50)}},
	}
	h := newHarness(t, r, nil, []string{"m1"}, func(c *config.Config) { c.DryRun = true })
	o := offered(t, h.Supervisor, kindFilm, "", 0)
	if err := h.Swap(t.Context(), kindFilm, 1, Picked{Choice: o.Choices[0].ID}); err != nil {
		t.Fatal(err)
	}
	h.Swaps(t.Context())
	d, _ := h.Decisions(t.Context(), 9)
	if len(r.writes)+len(r.grabs) > 0 || len(d) != 1 || !d[0].DryRun || d[0].Reason != "you chose good" {
		t.Errorf("wrote %v, grabbed %v, decided %+v", r.writes, r.grabs, d)
	}
}

// Without a history nobody knows which episodes came together.
func TestSwapsTheSeasonOfWhatIsNotKnown(t *testing.T) {
	t.Parallel()
	all := map[int]string{101: "a", 102: "b", 201: "c", 202: "d"}
	for name, c := range map[string]struct {
		unknown bool
		scope   Scope
		episode int
		want    []int
	}{
		"from the title":               {true, "", 0, []int{101, 102}},
		"from an episode":              {true, "", 102, []int{102}},
		"one episode":                  {true, ScopeEpisode(101), 0, []int{101}},
		"another season":               {true, ScopeSeason(2), 0, []int{201, 202}},
		"from the title, but is known": {false, "", 0, []int{101}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLiving(t, false, true, all)
			if c.unknown {
				l.history = nil
			}
			p, _, err := l.picker(t.Context(), kindShow, 1, c.scope, c.episode)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Sorted(maps.Keys(p.first)); !slices.Equal(got, c.want) {
				t.Errorf("replaces %v, want %v", got, c.want)
			}
		})
	}
}
