package supervisor

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

func importedEvent(episode int, hash string) obj {
	return obj{"episodeId": episode, "seriesId": 1, "eventType": "downloadFolderImported", "downloadId": hash, "sourceTitle": "s1", "date": testNow.Add(-24 * time.Hour)}
}

func hashed(o obj, hash string) obj { return with(o, obj{"infoHash": hash}) }

// inUse is a show whose first three episodes came from a pack that says it has all six. The next ones
// are only in another.
func inUse() (*fakeTorrents, *fakeArr) {
	torrents, names := oneSeason()
	torrents.files = holding("Pack/S01E01.mkv", "Pack/S01E02.mkv", "Pack/S01E03.mkv")
	torrents.more = map[string][]obj{"def": holding("S01E04.mkv", "S01E05.mkv", "S01E06.mkv")}
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: sixEpisodes(1, 2, 3), names: names,
		history: []obj{importedEvent(1, "ABC"), importedEvent(2, "ABC"), importedEvent(3, "ABC")},
		season:  []obj{hashed(seriesPack("s1", 90, allSix), "ABC"), hashed(seriesPack("s2", 50, allSix), "DEF")},
	}
	s.onGrab = func(guid string) {
		hash := map[string]string{"s1": "ABC", "s2": "DEF"}[guid]
		wanted := fmt.Sprint(s.wanted[len(s.wanted)-1])
		for _, id := range allSix { // Sonarr lists all of the pack, but only notes what it was grabbed for
			s.queue = append(s.queue, with(onItsWay(100+id, id, hash, guid), obj{"trackedDownloadState": "importPending", "sizeleft": 0}))
			if strings.Contains(wanted, strconv.Itoa(id)) {
				s.history = append(s.history, with(grabbedEvent(id, hash, guid), obj{"date": testNow}))
			}
		}
	}
	s.onDelete = func() {
		last := s.writes[len(s.writes)-1]
		s.queue = slices.DeleteFunc(s.queue, func(q obj) bool {
			return strings.HasPrefix(last, "DELETE queue/10") && q["downloadId"] == "ABC"
		})
	}
	return torrents, s
}

func (h *harness) startAtFour(t *testing.T) {
	t.Helper()
	if err := h.StartFrom(t.Context(), kindShow, 1, 4); err != nil {
		t.Fatal(err)
	}
}

func untouchedPack(t *testing.T, h *harness, torrents *fakeTorrents, a *fakeArr) {
	t.Helper()
	if got := torrents.chosen(); len(got) != len(torrents.files) {
		t.Errorf("switched files off, leaving %v", got)
	}
	for _, w := range a.writes {
		if strings.Contains(w, "removeFromClient=true") {
			t.Errorf("dropped the pack: %s", w)
		}
	}
	equal(t, "turned down", h.turnedDown(t), nil)
	for _, kind := range []string{kindFilm, kindShow} {
		for id := range 3 {
			if names, err := h.store.SwappedOut(t.Context(), h.key(t.Context(), kind, id)); err != nil || len(names) > 0 {
				t.Errorf("won't use %v again, %v", names, err)
			}
		}
	}
}

func TestLeavesAPackInUseAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*testing.T, *harness, *fakeArr)
		client func(*fakeTorrents, *fakeArr)
		grabs  []string
	}{
		"its hash is known":   {grabs: []string{"s2"}},
		"its hash isn't":      {change: func(_ *testing.T, _ *harness, s *fakeArr) { delete(s.season[0], "infoHash") }, grabs: []string{"s1", "s2"}},
		"another show has it": {change: func(_ *testing.T, _ *harness, s *fakeArr) { s.others, s.history = s.history, []obj{} }, grabs: []string{"s2"}},
		"imported by supervisarr": {change: func(_ *testing.T, _ *harness, s *fakeArr) {
			for _, e := range s.history {
				e["downloadId"] = "abc"
			}
		}, grabs: []string{"s2"}},
		"it is among the packs": {change: func(t *testing.T, h *harness, s *fakeArr) {
			s.history = nil
			if err := h.store.KeepPack(t.Context(), h.key(t.Context(), kindShow, 1), storePack("s1", "/downloads/Pack")); err != nil {
				t.Fatal(err)
			}
		}, client: func(f *fakeTorrents, _ *fakeArr) { f.had = []string{"abc"} }, grabs: []string{"s2"}},
		// A show that was removed from Sonarr and added again has no history.
		"its history is gone": {client: func(f *fakeTorrents, s *fakeArr) {
			s.history, f.had = []obj{}, []string{"abc"}
		}, grabs: []string{"s2"}},
		"nor does it say the hash": {client: func(f *fakeTorrents, s *fakeArr) {
			delete(s.season[0], "infoHash")
			s.history, f.had = []obj{}, []string{"abc"}
		}, grabs: []string{"s1", "s2"}},
		"nor what the client has": {client: func(f *fakeTorrents, s *fakeArr) {
			delete(s.season[0], "infoHash")
			s.history, f.noList = []obj{}, true
		}, grabs: []string{"s1", "s2"}},
		"its files weren't known before": {client: func(f *fakeTorrents, s *fakeArr) {
			s.history, f.had, f.late = []obj{}, []string{"abc"}, 2
		}, grabs: []string{"s1", "s2"}},
		"the client was still starting": {client: func(f *fakeTorrents, s *fakeArr) {
			f.gone = true
			grab := s.onGrab
			s.onGrab = func(guid string) { grab(guid); f.gone = false }
		}, grabs: []string{"s1", "s2"}},
	} {
		t.Run(name, func(t *testing.T) {
			torrents, s := inUse()
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
			if tc.change != nil {
				tc.change(t, h, s)
			}
			if tc.client != nil {
				tc.client(torrents, s)
			}
			h.startAtFour(t)
			h.pass(t)
			equal(t, "grabs", s.grabs, tc.grabs)
			untouchedPack(t, h, torrents, s)
			// Nor is it tried again and again.
			s.season = s.season[:1]
			s.queue = nil
			for range 3 {
				h.clock = h.clock.Add(8 * 24 * time.Hour)
				h.pass(t)
			}
			equal(t, "grabs", s.grabs, tc.grabs)
			untouchedPack(t, h, torrents, s)
		})
	}
}

// Sonarr takes a while to show what it grabbed, and waits for the episode for good unless it's cleared.
func TestClearsAPackInUseThatShowsUpLate(t *testing.T) {
	t.Parallel()
	torrents, s := inUse()
	torrents.had, s.history = []string{"abc"}, []obj{}
	delete(s.season[0], "infoHash")
	s.season = s.season[:1]
	grab := s.onGrab
	var late []obj
	s.onGrab = func(guid string) { grab(guid); late, s.queue = s.queue, nil }
	h := newHarness(t, nil, s, []string{"s1"}, func(c *config.Config) {
		threeAhead(torrents.serve(t), config.Stream)(c)
		c.Stream.Ahead = 1
	})
	h.startAtFour(t)
	h.pass(t)
	equal(t, "writes", s.writes, nil)
	s.queue = late
	h.pass(t)
	h.pass(t)
	equal(t, "writes", s.writes, []string{"DELETE queue/101?blocklist=false&removeFromClient=false&skipRedownload=true"})
	equal(t, "grabs", s.grabs, []string{"s1"})
	untouchedPack(t, h, torrents, s)

	// One that something else is still to come from stays.
	s.queue, s.writes, s.episodes = late, nil, sixEpisodes(1, 2)
	s.history = append(s.history, grabbedEvent(3, "ABC", "s0"))
	h.pass(t)
	equal(t, "writes", s.writes, nil)
}

// A pack in use that does have the next episodes gives those as well, and goes on having the others.
func TestTakesMoreFromAPackInUse(t *testing.T) {
	t.Parallel()
	torrents, s := inUse()
	torrents.files = holding("S01E01.mkv", "S01E02.mkv", "S01E03.mkv", "S01E04.mkv", "S01E05.mkv", "S01E06.mkv")
	for _, i := range []int{3, 4, 5} {
		torrents.files[i]["priority"] = 0
	}
	h := newHarness(t, nil, s, []string{"s1"}, func(c *config.Config) {
		threeAhead(torrents.serve(t), config.Stream)(c)
		c.Stream.Ahead = 2
	})
	h.startAtFour(t)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"s1"})
	equal(t, "files", torrents.chosen(), []string{"0", "1", "2", "3", "4"})
}

// One that was removed and comes back once its files are gone as well has nothing in use, and only what is
// wanted is fetched.
func TestChoosesFromAPackThatCameBack(t *testing.T) {
	t.Parallel()
	torrents, s := inUse()
	torrents.files = holding("S01E01.mkv", "S01E02.mkv", "S01E03.mkv", "S01E04.mkv", "S01E05.mkv", "S01E06.mkv")
	torrents.gone, s.episodes = true, sixEpisodes()
	grab := s.onGrab
	s.onGrab = func(guid string) { grab(guid); torrents.gone = false }
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Download))
	h.startAtFour(t)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"s1"})
	equal(t, "files", torrents.chosen(), []string{"3", "4", "5"})
}

func TestLeavesACollectionInUseAlone(t *testing.T) {
	t.Parallel()
	for name, hash := range map[string]string{"by Radarr": "ABC", "by supervisarr": "abc"} {
		t.Run(name, func(t *testing.T) {
			torrents, names := twoFilms()
			films := films("Three Trilogy", 90, 7)
			r := &fakeArr{
				titles: []obj{movie(3, obj{"title": "Three", "qualityProfileId": 2})}, names: names,
				others: []obj{importedEvent(0, hash)}, single: map[string][]obj{"movie": {films, release("weak", 1)}},
			}
			r.onGrab = func(guid string) {
				if guid == "Three Trilogy" {
					r.queue = []obj{with(onItsWay(11, 0, "abc", guid), obj{"movieId": 0})}
				}
			}
			r.onDelete = func() { r.queue = nil }
			h := newHarness(t, r, nil, []string{"m3"}, withTorrents(torrents.serve(t)))
			h.pass(t)
			equal(t, "grabs", r.grabs, []string{"weak"})
			untouchedPack(t, h, torrents, r)
		})
	}
}

// A collection that is on its way for one film doesn't have another that it's grabbed for as well.
func TestLeavesACollectionForAnotherFilmAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		late  int // how often its files aren't known when the second is searched for
		grabs []string
	}{
		"files known":     {0, []string{"One Trilogy", "weak"}},
		"files not known": {1, []string{"One Trilogy", "One Trilogy", "weak"}},
	} {
		t.Run(name, func(t *testing.T) {
			torrents, names := twoFilms()
			r := &fakeArr{
				titles: []obj{
					movie(1, obj{"title": "One", "qualityProfileId": 2}),
					movie(3, obj{"title": "Three", "qualityProfileId": 2, "collection": obj{"title": "One Collection"}}),
				},
				names: names, single: map[string][]obj{"movie": {films("One Trilogy", 50, 7), release("weak", 1)}},
			}
			r.onGrab = func(guid string) {
				if guid == "One Trilogy" {
					r.queue = []obj{with(onItsWay(11, 0, "ABC", guid), obj{"movieId": 0})}
				}
			}
			r.onSearch = func() {
				if len(r.searches) == 2 {
					torrents.late = tc.late
				}
			}
			h := newHarness(t, r, nil, []string{"m1", "m3"}, withTorrents(torrents.serve(t)))
			h.pass(t)
			equal(t, "grabs", r.grabs, tc.grabs)
			equal(t, "writes", r.writes, nil)
			equal(t, "files", torrents.chosen(), []string{"0"})
			equal(t, "turned down", h.turnedDown(t), nil)
			h.pass(t)
			equal(t, "writes", r.writes, nil)
		})
	}
}

// Swapping one episode doesn't take away what others came from.
func TestSwapsWithoutDroppingATorrentInUse(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		note string
		want string
	}{"had": {"torrent/had/abc", "removeFromClient=false"}, "new": {"torrent/new/abc", "removeFromClient=true"}} {
		t.Run(name, func(t *testing.T) {
			torrents, s := lateEpisode("S01E01.mkv")
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
			if err := h.store.SetSearched(t.Context(), tc.note, testNow); err != nil {
				t.Fatal(err)
			}
			h.dropDownload(t, 1)
			if len(s.writes) != 1 || !strings.Contains(s.writes[0], tc.want) {
				t.Errorf("wrote %v, want %s", s.writes, tc.want)
			}
		})
	}
}

// Sonarr lists every episode of a pack, so the first may well have a file from elsewhere.
func TestDropsAPackWhoseFirstEpisodeIsThere(t *testing.T) {
	t.Parallel()
	torrents, s := inUse()
	s.history = nil
	for id := 1; id <= 3; id++ {
		s.files = append(s.files, obj{"id": id, "dateAdded": "2025-01-01T00:00:00Z"})
	}
	torrents.files = holding("S01E01.mkv", "S01E02.mkv")
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.startAtFour(t)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"s1", "s2"})
	equal(t, "turned down", h.turnedDown(t), []string{"S: going by their names, its files are other episodes, such as S01E01.mkv: s1"})
	if len(s.writes) != 1 || !strings.HasPrefix(s.writes[0], "DELETE queue/10") || !strings.Contains(s.writes[0], "removeFromClient=true") {
		t.Errorf("wrote %v", s.writes)
	}
	if names, err := h.store.SwappedOut(t.Context(), h.key(t.Context(), kindShow, 1)); err != nil || !slices.Equal(names, []string{"s1"}) {
		t.Errorf("won't take %v again, %v", names, err)
	}
	if again, err := h.store.WantedAgain(t.Context(), h.key(t.Context(), "episode", 1)); err != nil || !again.IsZero() {
		t.Errorf("wants the episode that is there again: %v, %v", again, err)
	}
}
