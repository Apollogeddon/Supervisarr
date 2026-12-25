package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// fakeTorrents is a torrent client with one torrent, whose hash is abc.
type fakeTorrents struct {
	files []obj
	gone  bool
	late  int // how many times it doesn't know the files yet
	calls int // to choose
}

func file(index int, name string, progress float64) obj {
	return obj{"index": index, "name": name, "size": 100, "progress": progress, "priority": 1}
}

func (f *fakeTorrents) serve(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2/torrents/files", func(w http.ResponseWriter, r *http.Request) {
		if f.gone || r.FormValue("hash") != "abc" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if f.late > 0 {
			f.late--
			_, _ = w.Write([]byte("[]"))
			return
		}
		_ = json.NewEncoder(w).Encode(f.files)
	})
	mux.HandleFunc("POST /api/v2/torrents/filePrio", func(_ http.ResponseWriter, r *http.Request) {
		f.calls++
		for id := range strings.SplitSeq(r.FormValue("id"), "|") {
			i, _ := strconv.Atoi(id)
			f.files[i]["priority"], _ = strconv.Atoi(r.FormValue("priority"))
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// chosen is the indexes of the files that are wanted.
func (f *fakeTorrents) chosen() (out []string) {
	for i, file := range f.files {
		if file["priority"] != 0 {
			out = append(out, strconv.Itoa(i))
		}
	}
	return out
}

// oneSeason is a pack with six episodes, a sample and an executable, and what Sonarr makes of the names.
func oneSeason() (*fakeTorrents, map[string]obj) {
	f, names := &fakeTorrents{}, map[string]obj{}
	for id := 1; id <= 6; id++ {
		f.files = append(f.files, file(id-1, fmt.Sprintf("Pack/S01E0%d.mkv", id), 1))
		// It takes the show's name for that.
		names[fmt.Sprintf("S S01E0%d", id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}, "parsedEpisodeInfo": obj{"quality": obj{"quality": obj{"id": 0}}}}
	}
	f.files = append(f.files, file(6, "Pack/Sample/S01E01-sample.mkv", 1), file(7, "Pack/codec.exe", 1), file(8, "Pack/S01E02.srt", 1))
	names["s1"] = obj{"parsedEpisodeInfo": obj{"releaseGroup": "GRP", "quality": obj{"quality": obj{"id": 7, "name": "Bluray-1080p"}}}}
	return f, names
}

func sixEpisodes(have ...int) []obj {
	var out []obj
	for _, id := range allSix {
		out = append(out, episode(id, obj{"hasFile": slices.Contains(have, id), "episodeFileId": id}))
	}
	return out
}

func threeAhead(torrents string, mode config.Mode) func(*config.Config) {
	return func(c *config.Config) {
		c.Watchlist.Mode, c.Stream.Ahead, c.Download.Ahead, c.Download.MinFreeSpaceGB = mode, 3, 3, 0
		c.TorrentClient = config.TorrentClient{URL: torrents}
	}
}

func noSleep(context.Context, time.Duration) error { return nil }

func TestTakesTheNextEpisodesFromASeasonPack(t *testing.T) {
	for _, mode := range []config.Mode{config.Stream, config.Download} {
		t.Run(string(mode), func(t *testing.T) {
			torrents, names := oneSeason()
			torrents.late = 2
			s := &fakeArr{
				titles: []obj{series(1, nil)}, episodes: sixEpisodes(), names: names,
				season: []obj{with(pack("s1", 50, allSix...), obj{"infoHash": "ABC"})},
			}
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), mode))
			h.sleep = noSleep
			h.pass(t)
			equal(t, "grabs", s.grabs, []string{"s1"})
			if got := fmt.Sprint(s.wanted[0]); got != "[1 2 3]" {
				t.Errorf("grabbed for episodes %s", got)
			}
			equal(t, "files", torrents.chosen(), []string{"0", "1", "2", "8"})

			// Sonarr has imported those, and the user has watched one.
			s.episodes = sixEpisodes(1, 2, 3)
			for id := 1; id <= 6; id++ {
				s.queue = append(s.queue, obj{
					"id": 100 + id, "episodeId": id, "seriesId": 1, "seasonNumber": 1, "downloadId": "ABC", "title": "s1", "outputPath": "/downloads/Pack",
					"status": "completed", "size": 100, "trackedDownloadState": "importBlocked",
				})
			}
			s.history = []obj{{"episodeId": 2, "eventType": "downloadFolderImported", "downloadId": "ABC", "sourceTitle": "s1", "date": testNow}}
			h.pass(t)
			equal(t, "files", torrents.chosen(), []string{"0", "1", "2", "8"})
			if len(s.writes) != 1 || !strings.HasPrefix(s.writes[0], "DELETE queue/10") || !strings.Contains(s.writes[0], "removeFromClient=false") {
				t.Fatalf("wrote %v", s.writes)
			}
			s.queue, s.writes = nil, nil

			torrents.files[3]["progress"] = 0.5
			if err := h.StartFrom(t.Context(), "series", 1, 2); err != nil {
				t.Fatal(err)
			}
			h.pass(t)
			equal(t, "files", torrents.chosen(), []string{"0", "1", "2", "3", "8"})
			if len(s.writes) > 0 {
				t.Errorf("imported half a file: %v", s.writes)
			}
			torrents.files[3]["progress"] = 1
			h.pass(t)
			equal(t, "writes", s.writes, []string{"POST command"})
			got, _ := json.Marshal(s.bodies[len(s.bodies)-1]["files"])
			want := `[{"downloadId":"ABC","episodeIds":[4],"path":"/downloads/Pack/S01E04.mkv","quality":{"quality":{"id":7,"name":"Bluray-1080p"}},"releaseGroup":"GRP","seriesId":1}]`
			if string(got) != want {
				t.Errorf("imported %s\nwant     %s", got, want)
			}
			equal(t, "grabs", s.grabs, []string{"s1"})
		})
	}
}

func TestChoosesLate(t *testing.T) {
	torrents, names := oneSeason()
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(1), names: names}
	for _, id := range allSix {
		s.queue = append(s.queue, obj{"id": id, "episodeId": id, "seriesId": 1, "seasonNumber": 1, "downloadId": "ABC", "title": "s1", "size": 100, "sizeleft": 50, "trackedDownloadState": "downloading"})
	}
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.pass(t)
	h.pass(t)
	equal(t, "files", torrents.chosen(), []string{"1", "2", "8"})
	if torrents.calls != 1 {
		t.Errorf("chose %d times", torrents.calls)
	}
}

func TestLeavesAPackWholeWhenItCannotTell(t *testing.T) {
	torrents, _ := oneSeason()
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(), season: []obj{with(pack("s1", 50, allSix...), obj{"infoHash": "ABC"})}}
	newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream)).pass(t)
	equal(t, "grabs", s.grabs, []string{"s1"})
	if torrents.calls > 0 {
		t.Error("left files out all the same")
	}
}

func TestSearchesAgainWhenAPackIsOfNoUse(t *testing.T) {
	for name, change := range map[string]func(*fakeTorrents){
		"it's gone":     func(f *fakeTorrents) { f.gone = true },
		"it's too slow": func(f *fakeTorrents) { f.files[0]["progress"] = 0.1 },
	} {
		t.Run(name, func(t *testing.T) {
			torrents, names := oneSeason()
			change(torrents)
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(2, 3, 4, 5, 6), names: names, single: map[string][]obj{"1": {release("e1", 50, 1)}}}
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
			if err := h.store.KeepPack(t.Context(), h.key(kindShow, 1), storePack("s1", "/downloads/Pack")); err != nil {
				t.Fatal(err)
			}
			h.pass(t)
			if !torrents.gone {
				equal(t, "grabs", s.grabs, nil)
				h.clock = h.clock.Add(7 * time.Hour)
				h.pass(t)
			}
			equal(t, "grabs", s.grabs, []string{"e1"})
		})
	}
}

func TestKeepingAShowGetsTheRestOfItsPacks(t *testing.T) {
	torrents, _ := oneSeason()
	torrents.files[4]["priority"] = 0
	h := newHarness(t, nil, &fakeArr{}, nil, threeAhead(torrents.serve(t), config.Download))
	if err := h.store.KeepPack(t.Context(), h.key(kindShow, 1), storePack("s1", "/downloads/Pack")); err != nil {
		t.Fatal(err)
	}
	if err := h.wholeAgain(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if len(torrents.chosen()) != len(torrents.files) {
		t.Errorf("chose %v", torrents.chosen())
	}
}

func TestWhereAFileIs(t *testing.T) {
	for _, tc := range [][3]string{
		{"Pack/S1/a.mkv", "/d/Pack", "/d/Pack/S1/a.mkv"},
		{"a.mkv", "/d/a.mkv", "/d/a.mkv"},
		{"S1/a.mkv", "/d/Pack", "/d/Pack/S1/a.mkv"},
	} {
		f := torrentFile{}
		f.Name = tc[0]
		if got := f.at(tc[1]); got != tc[2] {
			t.Errorf("%s in %s: %s", tc[0], tc[1], got)
		}
	}
}

func TestWaitsAsLongAsTheDelayProfile(t *testing.T) {
	const forTag, others = 7, 99
	for name, tc := range map[string]struct {
		delays []obj
		want   []string
	}{
		"no delay":              {[]obj{{"torrentDelay": 0, "order": 9}}, []string{"new"}},
		"for every title":       {[]obj{{"torrentDelay": 120, "order": 9}}, []string{"old"}},
		"for these titles":      {[]obj{{"torrentDelay": 0, "order": 9}, {"torrentDelay": 120, "order": 1, "tags": []int{forTag}}}, []string{"old"}},
		"for others":            {[]obj{{"torrentDelay": 120, "order": 1, "tags": []int{others}}, {"torrentDelay": 0, "order": 9}}, []string{"new"}},
		"but not for good ones": {[]obj{{"torrentDelay": 120, "order": 9, "bypassIfAboveCustomFormatScore": true, "minimumCustomFormatScore": 100}}, []string{"new"}},
		"or for better still":   {[]obj{{"torrentDelay": 120, "order": 9, "bypassIfAboveCustomFormatScore": true, "minimumCustomFormatScore": 200}}, []string{"old"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := &fakeArr{titles: []obj{movie(1, nil)}, delays: tc.delays, single: map[string][]obj{"movie": {
				with(release("new", 90), obj{"ageMinutes": 30.5, "customFormatScore": 150}), with(release("old", 50), obj{"ageMinutes": 120}),
			}}}
			newHarness(t, r, nil, []string{"m1"}, nil).pass(t)
			equal(t, "grabs", r.grabs, tc.want)
		})
	}
}
