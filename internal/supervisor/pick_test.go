package supervisor

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// toPick waits for the searches of a pick.
func toPick(t *testing.T, s *Supervisor, kind string, scope Scope, episode int) Offered {
	t.Helper()
	for range 500 {
		o, err := s.OfferPick(t.Context(), kind, 1, scope, episode)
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

func not(why ...string) obj { return obj{"approved": false, "rejections": why} }

func TestPicksACopyThatTheRulesTurnDown(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "", 102: "", 103: "", 201: ""})
	unknown := with(seriesPack("odd", 60, []int{101, 102, 103, 201}, "Unknown v1 is not wanted in profile"), obj{"infoHash": "odd"})
	unknown["rejections"] = []string{"Unknown v1 is not wanted in profile"}
	l.season = []obj{
		unknown,
		with(pack("small", 80, 101, 102, 103), with(not("SDTV v1 is not wanted in profile"), obj{"infoHash": "small"})),
		with(pack("other show", 80, 101), not("Unknown Series")),
	}
	if err := l.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(l.grabs) > 0 {
		t.Fatalf("the rules took %v", l.grabs)
	}
	if _, err := l.OfferSwap(t.Context(), kindShow, 1, "", 0); !errors.Is(err, ErrNothingToSwap) {
		t.Errorf("a swap of nothing: %v", err)
	}
	o := toPick(t, l.Supervisor, kindShow, "", 0)
	if len(o.Choices) > 0 || !o.Fresh || len(o.Have) != 4 {
		t.Errorf("offers %+v of %+v", o.Choices, o.Have)
	}
	names := ids(o.TurnedDown)
	slices.Sort(names)
	equal(t, "turned down", names, []string{"odd", "small"})
	i := slices.IndexFunc(o.TurnedDown, func(c Choice) bool { return c.Parts[0].Title == "odd" })
	for _, id := range []int{101, 102, 103, 201} {
		l.names[strconv.Itoa(id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}}
	}
	l.sends("odd", 0.5, []int{101, 102, 103, 201}, "odd/101.mkv", "odd/102.mkv", "odd/103.mkv", "odd/201.mkv")
	if err := l.Pick(t.Context(), kindShow, 1, Picked{Choice: o.TurnedDown[i].ID}); err != nil {
		t.Fatal(err)
	}
	if err := l.Pick(t.Context(), kindShow, 1, Picked{Choice: o.TurnedDown[i].ID}); !errors.Is(err, ErrNothingToSwap) {
		t.Errorf("twice: %v", err)
	}
	l.goOn(time.Minute)
	if err := l.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	equal(t, "grabs", l.grabs, []string{"odd"})
	if st, err := l.swapState(t.Context(), kindShow, 1); err != nil || st == nil || !st.Fresh || len(st.Rows) != 4 || st.Rows[0].Percent != 50 || st.Rows[0].Queued {
		t.Errorf("state %+v, %v", st, err)
	}
	// the client has it wait for something else
	for _, q := range l.queue {
		q["status"] = "queued"
	}
	if err := l.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, err := l.swapState(t.Context(), kindShow, 1); err != nil || !st.Rows[0].Queued || st.Rows[0].Percent != 50 {
		t.Errorf("waiting: %+v, %v", st, err)
	}
	l.arrives("odd")
	l.goOn(2 * time.Minute)
	for _, id := range []int{101, 102, 103, 201} {
		if from := l.from(t, id); from != "odd" {
			t.Errorf("%d is from %q", id, from)
		}
	}
	if _, there := l.pending(t, kindShow+"/1"); there {
		t.Error("it's still going on")
	}
	if told := l.told(t); !slices.ContainsFunc(told, func(s string) bool { return strings.HasPrefix(s, "get picked S") }) {
		t.Errorf("told %q", told)
	}
}

func TestPicksAFilm(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: ""})
	l.single = map[string][]obj{"movie": {with(release("bad", 60), with(not("SDTV is not wanted in profile"), obj{"infoHash": "bad", "mappedMovieId": 1}))}}
	o := toPick(t, l.Supervisor, kindFilm, "", 0)
	equal(t, "turned down", ids(o.TurnedDown), []string{"bad"})
	l.names["setup"] = obj{"title": "setup"}
	l.sends("bad", 1, []int{0}, "bad/setup.exe")
	if err := l.Pick(t.Context(), kindFilm, 1, Picked{Choice: o.TurnedDown[0].ID}); err != nil {
		t.Fatal(err)
	}
	l.goOn(5 * time.Minute)
	// It didn't work, so the search goes on as before.
	st, err := l.swapState(t.Context(), kindFilm, 1)
	if err != nil || st == nil || !st.Over || !st.Fresh || st.Rows[0].Had {
		t.Fatalf("state %+v, %v", st, err)
	}
	if _, there := l.client.more["bad"]; there {
		t.Error("the bad download is still there")
	}
	if o := toPick(t, l.Supervisor, kindFilm, "", 0); !o.Fresh {
		t.Error("another can't be picked")
	}
}

func TestPicksNothingInADryRun(t *testing.T) {
	t.Parallel()
	l := livingWith(t, true, true, map[int]string{0: ""}, nil, func(_ *living, c *config.Config) { c.DryRun = true })
	l.single = map[string][]obj{"movie": {with(release("one", 60), obj{"infoHash": "one", "mappedMovieId": 1})}}
	o := toPick(t, l.Supervisor, kindFilm, "", 0)
	if err := l.Pick(t.Context(), kindFilm, 1, Picked{Choice: o.Choices[0].ID}); err != nil {
		t.Fatal(err)
	}
	l.goOn(time.Minute)
	if len(l.grabs) > 0 || len(l.writes) > 0 {
		t.Errorf("grabbed %v, wrote %v", l.grabs, l.writes)
	}
}

// A season that airs has hardly any packs, so its episodes are picked one by one.
func TestPicksEpisodesOneByOne(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "old", 102: "", 103: ""})
	l.episodes = append(l.episodes, obj{"id": 104, "seasonNumber": 1, "episodeNumber": 4, "airDateUtc": "2199-01-01T00:00:00Z"})
	one := func(name string, seeders, id int, more obj) obj {
		return with(release(name, seeders, id), with(obj{"infoHash": name}, more))
	}
	l.single = map[string][]obj{
		"102": {one("a2", 60, 102, nil), one("b2", 50, 102, nil), one("c2", 90, 102, not("SDTV is not wanted in profile"))},
		"103": {one("a3", 60, 103, not("SDTV is not wanted in profile"))},
	}
	o := toPick(t, l.Supervisor, kindShow, "", 0)
	if len(o.Have) != 2 || o.Of != 3 {
		t.Errorf("%d searches for %+v", o.Of, o.Have)
	}
	equal(t, "good", ids(o.Choices), []string{"a2", "b2"})
	if m := o.Choices[0].Missing; len(m) != 1 || m[0].ID != 103 {
		t.Errorf("missing %+v", m)
	}
	// All at once, with what the rules turn down where there is nothing else.
	all := o.TurnedDown[0]
	if !all.Episodes() || len(all.Parts) != 2 || all.Parts[0].Title != "a2" || all.Parts[1].Title != "a3" || len(all.Against) != 1 || len(all.Others[102]) != 3 {
		t.Fatalf("each %+v", all)
	}
	for _, name := range []string{"b2", "a3"} {
		id := 100 + int(name[1]-'0')
		l.names[name] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}}
		l.sends(name, 1, []int{id}, name+"/"+name+".mkv")
	}
	i := slices.IndexFunc(all.Others[102], func(c Copy) bool { return c.Title == "b2" })
	if err := l.Pick(t.Context(), kindShow, 1, Picked{Choice: all.ID, Seasons: map[int]string{102: all.Others[102][i].ID}}); err != nil {
		t.Fatal(err)
	}
	l.arrives("b2")
	l.goOn(time.Minute)
	l.arrives("b2")
	l.arrives("a3")
	l.goOn(2 * time.Minute)
	if a, b, c := l.from(t, 101), l.from(t, 102), l.from(t, 103); a != "old" || b != "b2" || c != "a3" {
		t.Errorf("from %q, %q and %q", a, b, c)
	}
	if _, err := l.OfferPick(t.Context(), kindShow, 1, "", 0); !errors.Is(err, ErrNothingToSwap) {
		t.Errorf("with nothing left: %v", err)
	}
}

func TestPicksForOneEpisode(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "", 102: ""})
	l.single = map[string][]obj{"102": {with(release("a2", 60, 102), obj{"infoHash": "a2"})}}
	o := toPick(t, l.Supervisor, kindShow, "", 102)
	equal(t, "for it", ids(o.Choices), []string{"a2"})
	if o.Scope != ScopeEpisode(102) || len(o.About) != 1 || len(o.Have) != 2 {
		t.Errorf("scope %q about %+v", o.Scope, o.About)
	}
	if _, err := l.OfferPick(t.Context(), kindShow, 1, "", 999); !errors.Is(err, ErrNothingToSwap) {
		t.Errorf("an episode that isn't there: %v", err)
	}
}

func TestPicksForATitleThatIsKept(t *testing.T) {
	t.Parallel()
	l := livingWith(t, true, true, map[int]string{0: ""}, obj{"tags": []int{}, "monitored": true, "path": "/movies/Film"}, func(*living, *config.Config) {})
	l.single = map[string][]obj{"movie": {with(release("low", 60), with(not("SDTV is not wanted in profile"), obj{"infoHash": "low", "mappedMovieId": 1}))}}
	o := toPick(t, l.Supervisor, kindFilm, "", 0)
	l.names["low"] = obj{"title": "low", "movie": obj{"id": 1}}
	l.sends("low", 1, []int{0}, "low/low.mkv")
	if err := l.Pick(t.Context(), kindFilm, 1, Picked{Choice: o.TurnedDown[0].ID}); err != nil {
		t.Fatal(err)
	}
	l.goOn(time.Minute)
	l.arrives("low")
	l.goOn(2 * time.Minute)
	if from := l.from(t, 0); from != "low" {
		t.Errorf("from %q", from)
	}
}
