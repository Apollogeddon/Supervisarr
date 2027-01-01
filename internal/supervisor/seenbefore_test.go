package supervisor

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// someEpisodes are n episodes in seasons of three, which Plex has by names such as s2e4, with a special and one to come.
func someEpisodes(show string, n int) []obj {
	out := []obj{with(episodeOf(0, 1, "2020-01-01"), obj{"ratingKey": show + "special"})}
	for i := range n {
		out = append(out, with(episodeOf(1+i/3, 1+i%3, "2020-01-01"), obj{"ratingKey": fmt.Sprintf("%se%d", show, i+1)}))
	}
	return append(out, with(episodeOf(1+n/3, 9, "2099-01-01"), obj{"ratingKey": show + "soon"}))
}

func (f *fakeCatalogue) has() []string {
	var out []string
	for id, on := range f.ticked {
		if on {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func TestMarksATitleThatNoAppHas(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{episodes: map[string][]obj{"s2": someEpisodes("s2", 6)}, ticked: map[string]bool{"s2e1": true}}
	h := f.harness(t, &fakeArr{}, &fakeArr{}, nil)
	ctx := t.Context()
	tell := func() {
		t.Helper()
		if err := h.tellSeen(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	for part, want := range map[Part][]string{{}: {"s2e1", "s2e2", "s2e3", "s2e4", "s2e5", "s2e6"}, {Season: 2}: {"s2e1", "s2e4", "s2e5", "s2e6"}, {Season: 2, Episode: 1}: {"s2e1", "s2e2", "s2e3", "s2e4"}} {
		if err := h.SeeTitle(ctx, kindShow, "s2", part); err != nil {
			t.Fatal(err)
		}
		tell()
		equal(t, part.named(), f.has(), want)
		if err := h.UnseeTitle(ctx, kindShow, "s2"); err != nil {
			t.Fatal(err)
		}
		tell()
		equal(t, "what was there before stays", f.has(), []string{"s2e1"})
	}

	f.broken = "/actions"
	if err := h.SeeTitle(ctx, kindFilm, "f3", Part{}); err != nil {
		t.Fatal(err)
	}
	if h.tellSeen(ctx, nil) == nil {
		t.Error("no error while Plex is down")
	}
	f.broken = ""
	tell()
	equal(t, "tried again", f.has(), []string{"f3", "s2e1"})

	for _, err := range []error{h.SeeTitle(ctx, kindShow, "f3", Part{}), h.SeeTitle(ctx, kindFilm, "f404", Part{}), h.UnseeTitle(ctx, kindShow, "s2")} {
		if !errors.Is(err, ErrUnknownTitle) {
			t.Errorf("got %v", err)
		}
	}
	if err := h.SeeTitle(ctx, kindShow, "s2", Part{Season: 7}); !errors.Is(err, ErrNoSeason) {
		t.Errorf("got %v", err)
	}
}

func TestTellsTheServerAsWell(t *testing.T) {
	t.Parallel()
	var told []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/library/metadata/90/allLeaves" {
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"91","parentIndex":1,"index":1},{"ratingKey":"94","parentIndex":2,"index":1}]}}`))
			return
		}
		told = append(told, r.URL.Path+" "+r.URL.Query().Get("key"))
	}))
	t.Cleanup(server.Close)
	f := &fakeCatalogue{episodes: map[string][]obj{"s2": someEpisodes("s2", 4)}}
	h := f.harness(t, &fakeArr{}, &fakeArr{}, nil)
	h.cfg.Plex.URL = server.URL
	held := map[string][]plex.Held{
		kindFilm: {{RatingKey: "80", GUID: "plex://movie/f1"}, {RatingKey: "81", GUID: "plex://movie/f7"}},
		kindShow: {{RatingKey: "90", GUID: "plex://show/s2"}},
	}
	ctx := t.Context()
	if err := errors.Join(h.SeeTitle(ctx, kindFilm, "f1", Part{}), h.SeeTitle(ctx, kindShow, "s2", Part{Season: 1}), h.tellSeen(ctx, held)); err != nil {
		t.Fatal(err)
	}
	slices.Sort(told)
	equal(t, "the server", told, []string{"/:/scrobble 80", "/:/scrobble 91"})
	equal(t, "the account", f.has(), []string{"f1", "s2e1", "s2e2", "s2e3"})
}

func TestTellsPlexOfOlderMarks(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{episodes: map[string][]obj{"s2": someEpisodes("s2", 2)}}
	h := f.harness(t, &fakeArr{}, &fakeArr{}, nil)
	for _, m := range []store.Marked{{Kind: kindFilm, ID: "f1", Mark: store.Seen}, {Kind: kindShow, ID: "s2", Mark: store.Seen}, {Kind: kindShow, ID: "s3", Mark: store.Seen}, {Kind: kindFilm, ID: "f4", Mark: store.Had}} {
		if err := h.store.SetMark(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.tellSeen(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	equal(t, "told", f.has(), []string{"f1", "s2e1", "s2e2"})
}

func TestADryRunKeepsTitlesFromPlex(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{}
	h := f.harness(t, &fakeArr{}, nil, func(c *config.Config) { c.DryRun = true })
	if err := h.SeeTitle(t.Context(), kindFilm, "f1", Part{}); !errors.Is(err, ErrDryRun) {
		t.Errorf("got %v", err)
	}
	// Nor is Plex told once the dry run is over.
	h.cfg.DryRun = false
	if err := h.tellSeen(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	equal(t, "told", f.has(), nil)
}

func TestMarksTeachTheSuggestions(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{similar: map[string][]string{"f1": {"f2", "f3", "f4", "f5"}, "f2": {"f6", "f7"}}, watchlist: []string{"f1"}}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	equal(t, "at first", h.suggested(t), []string{"f2", "f3", "f4", "f5"})
	if err := h.SeeTitle(t.Context(), kindFilm, "f2", Part{}); err != nil {
		t.Fatal(err)
	}
	if err := h.tellSeen(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	equal(t, "hidden", h.suggested(t), []string{"f3", "f4", "f5"})
	h.refresh(t)
	equal(t, "and leads on", h.suggested(t), []string{"f3", "f4", "f5", "f6", "f7"})

	// Unticking it in Plex takes the mark back.
	f.ticked["f2"] = false
	h.now = func() time.Time { return testNow.Add(feedEvery) }
	h.refresh(t)
	equal(t, "taken back", h.suggested(t), []string{"f2", "f3", "f4", "f5"})
}

func TestLeavesOutWhatTheAccountHasAsWatched(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{similar: map[string][]string{"f1": {"f2", "f3", "f4", "f5"}}, watchlist: []string{"f1"}, ticked: map[string]bool{"f3": true}}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	equal(t, "suggested", h.suggested(t), []string{"f2", "f4", "f5"})
}

func TestRowsOfWhatTheUserKnows(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{episodes: map[string][]obj{}, ticked: map[string]bool{}}
	h := f.harness(t, &fakeArr{}, &fakeArr{}, nil)
	ctx := t.Context()
	l := &learner{Supervisor: h.Supervisor, seen: map[feed.Key]*viewing{}, wanted: map[feed.Key]int{}, held: map[feed.Key]bool{{Kind: kindShow, ID: "s1"}: true}}
	watch := func(id string, seen, daysAgo int, change func(*viewing)) {
		kind := kindShow
		if id[0] == 'f' {
			kind = kindFilm
		}
		f.episodes[id] = someEpisodes(id, 10)
		v := l.view(kind, id, "Title "+id, 2020)
		v.watched, v.played, v.at = true, true, testNow.AddDate(0, 0, -daysAgo)
		for i := range seen {
			v.episodes[spot{1 + i/3, 1 + i%3}] = true
		}
		if change != nil {
			change(v)
		}
	}
	watch("s1", 6, 250, nil)
	watch("s2", 5, 30, nil)  // is still being watched
	watch("s3", 3, 250, nil) // wasn't for the user
	watch("s4", 10, 400, nil)
	watch("s5", 10, 100, nil) // not that long ago
	watch("s6", 5, 1, func(v *viewing) { v.played, v.marked = false, true })
	watch("s7", 6, 250, nil)
	watch("s8", 6, 250, func(v *viewing) { v.rating = 4 })
	watch("f9", 0, 800, nil)
	l.wanted[feed.Key{Kind: kindShow, ID: "s7"}] = 1
	watch("f8", 0, 800, nil)
	l.marks = []store.Marked{{Kind: kindFilm, ID: "f8", Mark: store.NotInterested}}
	var in feed.Input
	if err := l.again(ctx, &in); err != nil {
		t.Fatal(err)
	}
	reasons := func(of map[feed.Key]feed.Again) map[string]string {
		out := map[string]string{}
		for k, a := range of {
			out[k.ID] = a.Reason
		}
		return out
	}
	if got, want := fmt.Sprint(reasons(in.PickUp)), "map[s1:You stopped 8 months ago, 6 episodes in s6:You stopped 5 episodes in]"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got, want := fmt.Sprint(reasons(in.Rewatch)), "map[f9:You finished it a while ago s4:You finished it a while ago]"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	for _, taste := range l.tastes() {
		if taste.ID == "f8" && taste.Like < 0 {
			t.Error("skipping what was liked counts against it")
		}
	}
	if !in.PickUp[feed.Key{Kind: kindShow, ID: "s1"}].Ready || in.PickUp[feed.Key{Kind: kindShow, ID: "s6"}].Ready {
		t.Error("only one is in the library")
	}
}

// Many long shows that were finished don't take the places of the ones that weren't.
func TestFinishedShowsLeaveRoomForThoseThatWereNot(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{episodes: map[string][]obj{}, ticked: map[string]bool{}}
	h := f.harness(t, &fakeArr{}, &fakeArr{}, nil)
	l := &learner{Supervisor: h.Supervisor, seen: map[feed.Key]*viewing{}, wanted: map[feed.Key]int{}, held: map[feed.Key]bool{}}
	watch := func(id string, seen int) {
		f.episodes[id] = someEpisodes(id, 10)
		v := l.view(kindShow, id, "Title "+id, 2020)
		v.watched, v.played, v.at, v.viewed = true, true, testNow.AddDate(-1, -2, 0), seen
	}
	for i := range maxAgain + 5 {
		watch(fmt.Sprintf("s%d", 100+i), 10)
	}
	watch("s1", 5)
	if err := l.measure(t.Context()); err != nil {
		t.Fatal(err)
	}
	var in feed.Input
	if err := l.again(t.Context(), &in); err != nil {
		t.Fatal(err)
	}
	if _, ok := in.PickUp[feed.Key{Kind: kindShow, ID: "s1"}]; !ok || len(in.PickUp) != 1 || len(in.Rewatch) != maxAgain {
		t.Errorf("got %d to pick up and %d to watch again", len(in.PickUp), len(in.Rewatch))
	}
}

func TestRoughly(t *testing.T) {
	for days, want := range map[int]string{61: "2 months", 250: "8 months", 700: "23 months", 800: "2 years"} {
		if got := roughly(time.Duration(days) * 24 * time.Hour); got != want {
			t.Errorf("%d days: got %s, want %s", days, got, want)
		}
	}
}

func TestMarksAfterTheFeedHideWhatIsKnown(t *testing.T) {
	made := testNow
	pick := func(id string) feed.Pick {
		return feed.Pick{Title: feed.Title{Key: feed.Key{Kind: kindShow, ID: id}}, Again: true}
	}
	rows := []feed.Row{{Heading: "Pick up again", Picks: []feed.Pick{pick("before"), pick("after"), pick("skipped"), pick("had")}}}
	marks := map[feed.Key]store.Marked{}
	for id, m := range map[string]store.Marked{"before": {Mark: store.Seen, At: made.Add(-time.Hour)}, "after": {Mark: store.Seen, At: made.Add(time.Hour)}, "skipped": {Mark: store.NotInterested, At: made.Add(-time.Hour)}, "had": {Mark: store.Had, At: made}} {
		marks[feed.Key{Kind: kindShow, ID: id}] = m
	}
	var got []string
	for _, p := range unmarked(rows, marks, made)[0].Picks {
		got = append(got, p.ID)
	}
	equal(t, "left", got, []string{"before", "had"})
}

func TestStartsAShowAgain(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{}
	h := f.harness(t, &fakeArr{}, &fakeArr{}, nil)
	ctx := t.Context()
	saved := []byte(`{"Version":2,"Rows":[{"Heading":"Watch it again","Picks":[{"Kind":"series","ID":"s5","Name":"Low Tide","Again":true}]}]}`)
	if err := h.store.SaveFeed(ctx, saved, testNow); err != nil {
		t.Fatal(err)
	}
	if err := h.AddSuggested(ctx, kindShow, "s5"); err != nil {
		t.Fatal(err)
	}
	if at, err := h.store.LastSearch(ctx, restartKey(5)); err != nil || at.IsZero() {
		t.Fatalf("got %v, %v", at, err)
	}

	// Once it's there it goes on from its first episode, though all of it was watched.
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes()}
	h = newHarness(t, nil, s, []string{"s1"}, func(c *config.Config) { c.Stream.Ahead = 3 })
	ticks := map[int]store.Tick{}
	for _, id := range allSix {
		ticks[id] = store.Tick{Seen: true, Told: true, At: testNow.AddDate(-2, 0, 0)}
	}
	if err := errors.Join(h.store.SetTicks(ctx, h.key(ctx, kindShow, 1), ticks), h.store.SetSearched(ctx, restartKey(1), testNow)); err != nil {
		t.Fatal(err)
	}
	if seen, err := h.seen(ctx, 1); err != nil || len(seen) != 6 {
		t.Fatalf("got %v, %v", seen, err)
	}
	h.pass(t)
	if seen, err := h.seen(ctx, 1); err != nil || len(seen) != 0 {
		t.Errorf("still done: %v, %v", seen, err)
	}
	if at, err := h.store.LastSearch(ctx, restartKey(1)); err != nil || !at.IsZero() {
		t.Errorf("starts it again every pass: %v, %v", at, err)
	}
}

func TestMarksOnlyTheTitlesThatAreLive(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{}
	h := f.harness(t, &fakeArr{}, nil, func(c *config.Config) { c.Watchlist.Only = config.Values{"tmdb:1"} })
	if err := h.SeeTitle(t.Context(), kindFilm, "f2", Part{}); !errors.Is(err, ErrNotLive) {
		t.Errorf("left out: got %v", err)
	}
	if err := h.SeeTitle(t.Context(), kindFilm, "f1", Part{}); err != nil {
		t.Fatal(err)
	}
	if err := h.tellSeen(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	equal(t, "told", f.has(), []string{"f1"})
	if err := h.UnseeTitle(t.Context(), kindFilm, "f1"); err != nil {
		t.Fatal(err)
	}
	all, err := h.store.Decisions(t.Context(), 9)
	if err != nil || len(all) != 2 || all[0].DryRun || all[1].DryRun {
		t.Errorf("says %+v, %v", all, err)
	}
}
