package supervisor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func (h *harness) getAll(t *testing.T, season int) {
	t.Helper()
	if err := h.GetAll(t.Context(), "series", 1, season); err != nil {
		t.Fatal(err)
	}
}

// states is the state of every episode of the only show, in order.
func states(t *testing.T, h *harness) string {
	t.Helper()
	_, titles := statuses(t, h)
	var out []string
	for _, season := range titles["S"].Seasons {
		for _, e := range season.Episodes {
			out = append(out, string(e.State))
		}
	}
	return strings.Join(out, " ")
}

func queuedPack(state string, episodes ...int) (out []obj) {
	for _, id := range episodes {
		out = append(out, obj{
			"id": 100 + id, "episodeId": id, "seriesId": 1, "seasonNumber": 1, "downloadId": "ABC", "title": "s1", "outputPath": "/downloads/Pack",
			"status": "downloading", "size": 100, "sizeleft": 50, "trackedDownloadState": state,
		})
	}
	return out
}

func TestGetsAWholeSeasonFromThePackThatIsThere(t *testing.T) {
	t.Run("one from before", func(t *testing.T) {
		torrents, names := oneSeason()
		for i := range torrents.files {
			torrents.files[i]["priority"] = 0
		}
		s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(1, 2, 3), names: names, season: []obj{pack("s2", 90, allSix...)}}
		h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
		if err := h.store.KeepPack(t.Context(), h.key(t.Context(), kindShow, 1), storePack("s1", "/downloads/Pack")); err != nil {
			t.Fatal(err)
		}
		// It was tried lately, which mustn't hold up what the user asks for.
		if err := h.store.SetSearched(t.Context(), h.key(t.Context(), "import", 5), h.clock); err != nil {
			t.Fatal(err)
		}
		h.pass(t)
		equal(t, "files before", torrents.chosen(), nil)
		h.getAll(t, 1)
		h.pass(t)
		equal(t, "files", torrents.chosen(), []string{"3", "4", "5"})
		equal(t, "imports", s.writes, []string{"POST command", "POST command", "POST command"})
		equal(t, "searches", s.searches, nil)
	})
	t.Run("one on its way", func(t *testing.T) {
		torrents, names := oneSeason()
		s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(), names: names, queue: queuedPack("downloading", allSix...)}
		h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Download))
		h.wasNew(t, "abc")
		h.pass(t)
		equal(t, "files before", torrents.chosen(), []string{"0", "1", "2", "8"})
		h.clock = h.clock.Add(time.Minute)
		s.episodes = sixEpisodes(1) // which must stay on, though it isn't missing any more
		h.getAll(t, 1)
		h.pass(t)
		equal(t, "files", torrents.chosen(), []string{"0", "1", "2", "3", "4", "5", "8"})
		calls := torrents.calls
		h.clock = h.clock.Add(time.Minute)
		h.pass(t)
		if torrents.calls != calls {
			t.Error("chose them again")
		}
		equal(t, "searches", s.searches, nil)
	})
}

func TestGetsAWholeShowFromAPackOfSeveralSeasons(t *testing.T) {
	torrents, names := oneSeason()
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: threeSeasons(), names: names,
		season: []obj{with(seriesPack("series", 50, allSix), obj{"infoHash": "ABC"})},
	}
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.sleep = noSleep
	h.getAll(t, 0)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"series"})
	if got := fmt.Sprint(s.wanted[0]); got != "[1 2 3 4 5 6]" {
		t.Errorf("grabbed for episodes %s", got)
	}
	equal(t, "files", torrents.chosen(), []string{"0", "1", "2", "3", "4", "5", "8"})
}

// Without a torrent client there are no files to choose, and each episode has its own release here.
func TestGetsAWholeSeasonBesideTheNextFew(t *testing.T) {
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(5), single: singles(50, allSix...)}
	h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{history: []obj{saw(3, 1)}}, t, 1))
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e4"})
	if got := states(t, h); got != "past past past looking ready later" {
		t.Errorf("states %s", got)
	}
	s.episodes = threeSeasons(4, 5)

	// Season 1 is before where the user is up to, and season 3 after the next few.
	h.clock = h.clock.Add(time.Hour)
	h.getAll(t, 1)
	h.getAll(t, 3)
	if got := states(t, h); got != "looking looking past ready ready looking" {
		t.Errorf("states %s", got)
	}
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e4", "e1", "e2", "e6"})
	from, err := h.upTo(t.Context(), 1)
	if err != nil || from.Season != 2 || from.Episode != 3 || !from.Seen {
		t.Errorf("the user is up to %+v, %v", from, err)
	}
	// It only started looking now, however old the episodes are.
	_, titles := statuses(t, h)
	if since := titles["S"].Since; !since.Equal(h.clock) {
		t.Errorf("has been looking since %s", since)
	}
}

// The next few follow the user as before, once the rest is there.
func TestStillGetsTheNextFewAfterAWholeSeason(t *testing.T) {
	v := &viewer{history: []obj{saw(1, 5)}}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(1), single: singles(50, allSix...)}
	h := newHarness(t, nil, s, []string{"s1"}, follow(v, t, 1))
	h.getAll(t, 1)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e2"})
	s.episodes = threeSeasons(1, 2)
	v.history = append(v.history, saw(2, 0))
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e2", "e3"})
}

func TestGetsDeletedEpisodesOnceWhenAskedForAll(t *testing.T) {
	at := func(ago time.Duration, id int, event string) obj {
		return obj{"episodeId": id, "eventType": event, "date": testNow.Add(-ago)}
	}
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: threeSeasons(3), single: singles(50, allSix...),
		history: []obj{at(time.Hour, 1, "episodeFileDeleted"), at(time.Hour, 2, "episodeFileDeleted")},
	}
	h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{history: []obj{saw(2, 1)}}, t, 1))
	h.pass(t)
	equal(t, "grabs", s.grabs, nil)
	h.getAll(t, 1)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e1", "e2"})

	// They came, and the user deleted one again.
	s.episodes = threeSeasons(2, 3)
	s.history = append(s.history, at(-time.Hour, 1, "downloadFolderImported"), at(-time.Hour, 2, "downloadFolderImported"), at(-2*time.Hour, 1, "episodeFileDeleted"))
	h.clock = h.clock.Add(24 * time.Hour)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e1", "e2"})
	if got := states(t, h); !strings.HasPrefix(got, "deleted ready") {
		t.Errorf("states %s", got)
	}

	// Getting back what was deleted is about where to go on from, not about what was asked for once.
	if err := h.store.WantAgain(t.Context(), h.key(t.Context(), "episode", 1), h.clock); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e1", "e2"})
}

func TestRemembersWhatWasAskedForAfterARestart(t *testing.T) {
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(), single: singles(50, allSix...)}
	h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{}, t, 1))
	h.getAll(t, 3)
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), h.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h.Supervisor = New(h.cfg, plex.New(servePlex(t, "s1"), "token"), st, slog.New(slog.DiscardHandler))
	h.now = func() time.Time { return h.clock }
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e1", "e5", "e6"})
}

// Another copy of an episode that was asked for doesn't change where the user is up to.
func TestSwapsAnEpisodeThatWasAskedFor(t *testing.T) {
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(5), single: singles(50, allSix...)}
	h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{history: []obj{saw(4, 1)}}, t, 1))
	h.getAll(t, 1)
	h.pass(t)
	h.clock = h.clock.Add(time.Hour)
	s.episodes, s.grabs = threeSeasons(1, 2, 5), nil
	came := h.clock
	s.history = []obj{
		{"episodeId": 1, "eventType": "downloadFolderImported", "sourceTitle": "old", "date": came},
		{"episodeId": 2, "eventType": "downloadFolderImported", "sourceTitle": "e2", "date": came},
	}
	h.clock = h.clock.Add(time.Hour)
	s.onDelete = func() {
		s.episodes = threeSeasons(2, 5)
		s.history = append(s.history, obj{"episodeId": 1, "eventType": "episodeFileDeleted", "date": h.clock.Add(time.Second)})
	}
	if err := h.Swap(t.Context(), "series", 1, 1); err != nil {
		t.Fatal(err)
	}
	h.clock = h.clock.Add(time.Hour)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"e1"})
	if from, err := h.upTo(t.Context(), 1); err != nil || from.Episode != 4 || !from.Seen {
		t.Errorf("the user is up to %+v, %v", from, err)
	}
}

func TestADryRunOnlySaysWhatItWouldGet(t *testing.T) {
	torrents, names := oneSeason()
	for i := range torrents.files {
		torrents.files[i]["priority"] = 0
	}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(1, 2, 3), names: names}
	change := threeAhead(torrents.serve(t), config.Stream)
	h := newHarness(t, nil, s, []string{"s1"}, func(c *config.Config) { change(c); c.DryRun = true })
	if err := h.store.KeepPack(t.Context(), h.key(t.Context(), kindShow, 1), storePack("s1", "/downloads/Pack")); err != nil {
		t.Fatal(err)
	}
	h.getAll(t, 0)
	h.pass(t)
	if len(s.writes)+len(s.grabs)+torrents.calls > 0 {
		t.Errorf("wrote %v, grabbed %v, chose %d times", s.writes, s.grabs, torrents.calls)
	}
	if got := h.rows(t, "SELECT title FROM decisions WHERE action = 'import'"); !slices.Equal(got, []string{"S S01E04", "S S01E05", "S S01E06"}) {
		t.Errorf("would import %v", got)
	}
	if asks, err := h.store.Asks(t.Context(), "series/1"); err != nil || len(asks) > 0 {
		t.Errorf("a real run would get %v, %v", asks, err)
	}
}

func TestRefusesToGetWhatIsNotThere(t *testing.T) {
	episodes := append(airing(threeSeasons(1, 2)), episode(80, obj{"seasonNumber": 0}), episode(81, obj{"seasonNumber": 4, "airDateUtc": nil}))
	for name, tc := range map[string]struct {
		kind             string
		id, season, next int
		want             error
	}{
		"a season":              {"series", 1, 2, 2, nil},
		"the show":              {"series", 1, 0, 2, nil},
		"one that is all there": {"series", 1, 1, 2, ErrNothingToGet},
		"one that isn't out":    {"series", 1, 4, 2, ErrNothingToGet},
		"no such season":        {"series", 1, 9, 2, ErrNothingToGet},
		"a negative one":        {"series", 1, -1, 2, ErrNothingToGet},
		"when it gets them all": {"series", 1, 2, 0, ErrNothingToGet},
		"a film":                {"movie", 1, 0, 2, ErrUnknownTitle},
		"another show":          {"series", 9, 0, 2, ErrUnknownTitle},
	} {
		t.Run(name, func(t *testing.T) {
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: episodes}
			h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{}, t, tc.next))
			if err := h.GetAll(t.Context(), tc.kind, tc.id, tc.season); !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
			asks, err := h.store.Asks(t.Context(), h.key(t.Context(), kindShow, 1))
			for _, id := range []int{80, 81, 91, 92, 93, 1} {
				if _, asked := asks[id]; asked || err != nil {
					t.Errorf("asked for episode %d, %v", id, err)
				}
			}
		})
	}
}

// A search for each episode of a long season would hold up every other title.
func TestTakesAPackForMostOfASeason(t *testing.T) {
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: sixEpisodes(1),
		season: []obj{pack("season", 90, 2, 3, 4, 5, 6)}, single: singles(50, allSix...),
	}
	h := newHarness(t, nil, s, []string{"s1"}, follow(&viewer{}, t, 2))
	h.getAll(t, 1)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"season"})
	if len(s.searches) != 1 {
		t.Errorf("searched for %v", s.searches)
	}
}
