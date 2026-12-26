package supervisor

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func importedEvent(episode int, hash string) obj {
	return obj{"episodeId": episode, "eventType": "downloadFolderImported", "downloadId": hash, "sourceTitle": "s1", "date": testNow.Add(-24 * time.Hour)}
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
		for _, id := range allSix { // Sonarr lists all of the pack
			s.queue = append(s.queue, with(onItsWay(100+id, id, hash, guid), obj{"trackedDownloadState": "importPending", "sizeleft": 0}))
			s.history = append(s.history, with(grabbedEvent(id, hash, guid), obj{"date": testNow}))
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
	for name, tc := range map[string]struct {
		change func(*testing.T, *harness, *fakeArr)
		grabs  []string
	}{
		"its hash is known":   {nil, []string{"s2"}},
		"its hash isn't":      {func(_ *testing.T, _ *harness, s *fakeArr) { delete(s.season[0], "infoHash") }, []string{"s1", "s2"}},
		"another show has it": {func(_ *testing.T, _ *harness, s *fakeArr) { s.others, s.history = s.history, []obj{} }, []string{"s2"}},
		"imported by supervisarr": {func(_ *testing.T, _ *harness, s *fakeArr) {
			for _, e := range s.history {
				e["downloadId"] = "abc"
			}
		}, []string{"s2"}},
		"it is among the packs": {func(t *testing.T, h *harness, s *fakeArr) {
			s.history = nil
			if err := h.store.KeepPack(t.Context(), h.key(t.Context(), kindShow, 1), storePack("s1", "/downloads/Pack")); err != nil {
				t.Fatal(err)
			}
		}, []string{"s2"}},
	} {
		t.Run(name, func(t *testing.T) {
			torrents, s := inUse()
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
			if tc.change != nil {
				tc.change(t, h, s)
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

// A pack in use that does have the next episodes gives those as well, and goes on having the others.
func TestTakesMoreFromAPackInUse(t *testing.T) {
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

// One that was removed and comes back has nothing in use, and only what is wanted is fetched.
func TestChoosesFromAPackThatCameBack(t *testing.T) {
	torrents, s := inUse()
	torrents.files = holding("S01E01.mkv", "S01E02.mkv", "S01E03.mkv", "S01E04.mkv", "S01E05.mkv", "S01E06.mkv")
	torrents.gone = true
	grab := s.onGrab
	s.onGrab = func(guid string) { grab(guid); torrents.gone = false }
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Download))
	h.startAtFour(t)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"s1"})
	equal(t, "files", torrents.chosen(), []string{"3", "4", "5"})
}

func TestLeavesACollectionInUseAlone(t *testing.T) {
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

// Sonarr lists every episode of a pack, so the first may well have a file from elsewhere.
func TestDropsAPackWhoseFirstEpisodeIsThere(t *testing.T) {
	torrents, s := inUse()
	s.history = nil
	torrents.files = holding("S01E01.mkv", "S01E02.mkv")
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.startAtFour(t)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"s1", "s2"})
	equal(t, "turned down", h.turnedDown(t), []string{"S: going by their names, its files are other episodes: s1"})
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
