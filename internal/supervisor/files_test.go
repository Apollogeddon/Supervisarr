package supervisor

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
)

// fakeTorrents is a torrent client with one torrent, whose hash is abc.
type fakeTorrents struct {
	files []obj
	more  map[string][]obj // the files of others, by hash
	mixed bool             // it answers with the same files whatever it's asked for
	down  bool
	gone  bool
	late  int // how many times it doesn't know the files yet
	calls int // to choose

	apps   []*fakeArr // which it gets its torrents from
	had    []string   // the hashes that it had before any of that
	noList bool       // it can't say what it has

	deleted []string

	infos  map[string]obj // more about a torrent, by hash
	places []string       // where each was to be saved
	refuse int            // the status of its answer to that
	onSave func()

	streamsFrom string            // the folder that it streams from what is moved there, while it downloads the rest
	told        map[string]string // where each is by now, if not in /downloads
}

// place is where a torrent is.
func (f *fakeTorrents) place(o obj) obj {
	if f.streamsFrom != "" && o["save_path"] == nil {
		o["save_path"] = cmp.Or(f.told[fmt.Sprint(o["hash"])], "/downloads")
	}
	return o
}

// fakeClients are the clients by address, for the harness to tie to its apps.
var fakeClients sync.Map

// offered reports whether a torrent is only at the indexer so far.
func (f *fakeTorrents) offered(hash string) bool {
	same := func(o obj, key string) bool { return strings.EqualFold(fmt.Sprint(o[key]), hash) }
	if slices.Contains(f.had, hash) {
		return false
	}
	out := false
	for _, a := range f.apps {
		if slices.ContainsFunc(slices.Concat(a.queue, a.history, a.others), func(o obj) bool { return same(o, "downloadId") }) {
			return false
		}
		releases := slices.Clone(a.season)
		for _, more := range []map[string][]obj{a.seasons, a.single} {
			for _, r := range more {
				releases = append(releases, r...)
			}
		}
		for _, r := range releases {
			if same(r, "infoHash") {
				if slices.Contains(a.grabs, fmt.Sprint(r["guid"])) {
					return false
				}
				out = true
			}
		}
	}
	return out
}

func file(index int, name string, progress float64) obj {
	return obj{"index": index, "name": name, "size": 100, "progress": progress, "priority": 1}
}

func (f *fakeTorrents) serve(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2/torrents/info", func(w http.ResponseWriter, _ *http.Request) {
		if f.down || f.noList {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		out := []obj{}
		for _, hash := range f.had {
			out = append(out, f.place(obj{"hash": hash}))
		}
		for hash, info := range f.infos {
			if _, there := f.more[hash]; there {
				out = append(out, f.place(with(obj{"hash": hash}, info)))
			}
		}
		for _, a := range f.apps {
			for _, o := range slices.Concat(a.queue, a.history, a.others) {
				if hash := strings.ToLower(fmt.Sprint(o["downloadId"])); f.infos != nil && (f.infos[hash] != nil || f.more[hash] == nil) {
					continue
				}
				out = append(out, f.place(obj{"hash": strings.ToLower(fmt.Sprint(o["downloadId"]))}))
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /api/v2/torrents/files", func(w http.ResponseWriter, r *http.Request) {
		if f.down {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if !f.mixed && f.offered(r.FormValue("hash")) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if files, ok := f.more[r.FormValue("hash")]; ok {
			_ = json.NewEncoder(w).Encode(files)
			return
		}
		if f.gone || r.FormValue("hash") != "abc" && !f.mixed {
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
	mux.HandleFunc("POST /api/v2/torrents/delete", func(_ http.ResponseWriter, r *http.Request) {
		f.deleted = append(f.deleted, r.FormValue("hashes"))
		delete(f.more, r.FormValue("hashes"))
	})
	mux.HandleFunc("GET /api/v2/app/version", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("v5.0.0")) })
	mux.HandleFunc("POST /api/v2/torrents/setLocation", func(w http.ResponseWriter, r *http.Request) {
		if f.refuse != 0 {
			w.WriteHeader(f.refuse)
			return
		}
		hash := r.FormValue("hashes")
		f.places = append(f.places, hash+" "+r.FormValue("location"))
		if f.streamsFrom != "" && r.FormValue("location") == f.streamsFrom {
			if f.told == nil {
				f.told = map[string]string{}
			}
			f.told[hash] = f.streamsFrom
			if info := f.infos[hash]; info != nil {
				info["save_path"], info["state"] = f.streamsFrom, "stalledUP"
			}
			return
		}
		if f.infos[hash] == nil {
			f.infos[hash] = obj{}
		}
		with(f.infos[hash], obj{"state": "moving", "to": r.FormValue("location"), "progress": 0.25})
		if f.onSave != nil {
			f.onSave()
		}
	})
	mux.HandleFunc("POST /api/v2/torrents/filePrio", func(_ http.ResponseWriter, r *http.Request) {
		f.calls++
		files := f.files
		if more, ok := f.more[r.FormValue("hash")]; ok {
			files = more
		}
		for id := range strings.SplitSeq(r.FormValue("id"), "|") {
			i, _ := strconv.Atoi(id)
			files[i]["priority"], _ = strconv.Atoi(r.FormValue("priority"))
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	fakeClients.Store(srv.URL, f)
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

// oneSeason is a pack with six episodes, a sample and a note, and what Sonarr makes of the names.
func oneSeason() (*fakeTorrents, map[string]obj) {
	f, names := &fakeTorrents{}, map[string]obj{}
	for id := 1; id <= 6; id++ {
		f.files = append(f.files, file(id-1, fmt.Sprintf("Pack/S01E0%d.mkv", id), 1))
		// It takes the show's name for that.
		names[fmt.Sprintf("S S01E0%d", id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}, "parsedEpisodeInfo": obj{"quality": obj{"quality": obj{"id": 0}}}}
	}
	f.files = append(f.files, file(6, "Pack/Sample/S01E01-sample.mkv", 1), file(7, "Pack/codec.txt", 1), file(8, "Pack/S01E02.srt", 1))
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
		c.Torrent = config.Torrent{URL: torrents}
	}
}

func noSleep(context.Context, time.Duration) error { return nil }

func TestTakesTheNextEpisodesFromASeasonPack(t *testing.T) {
	t.Parallel()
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

// airing adds an episode to come to every season.
func airing(episodes []obj) []obj {
	for n := 1; n <= 3; n++ {
		episodes = append(episodes, episode(90+n, obj{"seasonNumber": n, "airDateUtc": testNow.Add(72 * time.Hour)}))
	}
	return episodes
}

// With the files to choose from, a well-seeded pack goes before single episodes however few are wanted.
func TestPacksGoFirstWhenFilesCanBeChosen(t *testing.T) {
	t.Parallel()
	hashed := func(o obj, weight, score int) obj {
		return with(o, obj{"infoHash": "ABC", "qualityWeight": 100 * weight, "customFormatScore": score})
	}
	singles := []obj{release("e1", 90, 1), release("e2", 90, 2), release("e3", 90, 3)}
	pick := func(more ...obj) []obj { return append(slices.Clone(singles), more...) }
	season := func(guid string, seeders int, weight, score int) obj {
		return hashed(pack(guid, seeders, 1, 2), weight, score)
	}
	several := func(guid string, seeders int, weight, score int) obj {
		return hashed(seriesPack(guid, seeders, allSix), weight, score)
	}
	show := series(1, nil)
	for name, tc := range map[string]struct {
		client   bool
		episodes []obj
		found    []obj
		want     []string
		wanted   string // the episodes of the first grab
	}{
		"several seasons":                 {true, threeSeasons(), pick(several("series", 20, 1, 0)), []string{"series"}, "[1 2 3]"},
		"one season, the rest on its own": {true, airing(threeSeasons()), pick(season("s1", 20, 1, 0)), []string{"s1", "e3"}, "<nil>"},
		"not on its own when it's over":   {true, threeSeasons(), pick(season("s1", 20, 1, 0)), []string{"s1"}, "<nil>"},
		"singles while it airs":           {true, airing(sixEpisodes()), singles, []string{"e1", "e2", "e3"}, "<nil>"},
		"nothing when there is no pack":   {true, sixEpisodes(), singles, nil, ""},
		"the better quality":              {true, sixEpisodes(), pick(several("series", 90, 1, 9), hashed(pack("s1", 20, allSix...), 2, 0)), []string{"s1"}, "[1 2 3]"},
		"then the better score":           {true, sixEpisodes(), pick(hashed(pack("s1", 90, allSix...), 1, 0), several("series", 20, 1, 9)), []string{"series"}, "[1 2 3]"},
		"not a repack of a worse one":     {true, sixEpisodes(), pick(with(hashed(pack("repack", 90, allSix...), 1, -9), obj{"qualityWeight": 102}), hashed(pack("s1", 20, allSix...), 1, 9)), []string{"s1"}, "[1 2 3]"},
		"then the most seeders":           {true, sixEpisodes(), pick(several("series", 20, 1, 0), hashed(pack("s1", 90, allSix...), 1, 0)), []string{"s1"}, "[1 2 3]"},
		"but not with too few seeders":    {true, airing(sixEpisodes()), pick(several("series", 2, 9, 9)), []string{"e1", "e2", "e3"}, "<nil>"},
		"nor when the files are not ours": {false, sixEpisodes(), pick(several("series", 90, 9, 9)), []string{"e1", "e2", "e3"}, "<nil>"},
		"for the last one that is wanted": {true, sixEpisodes(1, 2), pick(several("series", 90, 1, 0)), []string{"series"}, "[3]"},
	} {
		t.Run(name, func(t *testing.T) {
			torrents, names := oneSeason()
			s := &fakeArr{titles: []obj{show}, episodes: tc.episodes, names: names, season: tc.found, single: map[string][]obj{"3": {release("e3", 90, 3)}}}
			change := threeAhead(torrents.serve(t), config.Stream)
			h := newHarness(t, nil, s, []string{"s1"}, func(c *config.Config) {
				if change(c); !tc.client {
					c.Torrent = config.Torrent{}
				}
			})
			h.sleep = noSleep
			h.pass(t)
			equal(t, "grabs", s.grabs, tc.want)
			if len(tc.want) == 0 {
				return
			}
			if got := fmt.Sprint(s.wanted[0]); got != tc.wanted {
				t.Errorf("grabbed for episodes %s, want %s", got, tc.wanted)
			}
		})
	}
}

// A pack of several seasons goes on giving episodes when a season ends, without another search.
func TestCrossesSeasonsInAPack(t *testing.T) {
	t.Parallel()
	torrents, names := oneSeason()
	for id := range 6 {
		torrents.files[id]["priority"] = 0
	}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: threeSeasons(1, 2), names: names, season: []obj{release("e3", 90, 3)}}
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	if err := h.store.KeepPack(t.Context(), h.key(t.Context(), kindShow, 1), storePack("s1", "/downloads/Pack")); err != nil {
		t.Fatal(err)
	}
	if err := h.StartFrom(t.Context(), "series", 1, 2); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	equal(t, "grabs", s.grabs, nil)
	if got := torrents.chosen(); !slices.Contains(got, "2") || !slices.Contains(got, "3") || slices.Contains(got, "4") {
		t.Errorf("turned on %v", got)
	}
}

func TestChoosesLate(t *testing.T) {
	t.Parallel()
	torrents, names := oneSeason()
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(1), names: names}
	for _, id := range allSix {
		s.queue = append(s.queue, obj{"id": id, "episodeId": id, "seriesId": 1, "seasonNumber": 1, "downloadId": "ABC", "title": "s1", "size": 100, "sizeleft": 50, "trackedDownloadState": "downloading"})
	}
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.wasNew(t, "abc")
	h.pass(t)
	h.pass(t)
	equal(t, "files", torrents.chosen(), []string{"1", "2", "8"})
	if torrents.calls != 1 {
		t.Errorf("chose %d times", torrents.calls)
	}
}

// A group marks an episode it has corrected with a version, straight after its number.
func TestChoosesCorrectedEpisodes(t *testing.T) {
	t.Parallel()
	for name, number := range map[string]string{"v2": "S01E0%dv2", "1x01v2": "1x0%dv2", "upper case": "S01E0%dV3"} {
		t.Run(name, func(t *testing.T) {
			torrents, names := oneSeason()
			for id := 1; id <= 6; id++ {
				torrents.files[id-1]["name"] = fmt.Sprintf("Pack/[ALPHA] Signal Hill - "+number+".mkv", id)
				names[fmt.Sprintf("S 1x0%d", id)] = names[fmt.Sprintf("S S01E0%d", id)]
			}
			s := &fakeArr{
				titles: []obj{series(1, nil)}, episodes: sixEpisodes(), names: names,
				season: []obj{with(pack("s1", 50, allSix...), obj{"infoHash": "ABC"})},
			}
			newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream)).pass(t)
			equal(t, "files", torrents.chosen(), []string{"0", "1", "2", "8"})
		})
	}
}

func TestLeavesAPackWholeWhenItCannotTell(t *testing.T) {
	t.Parallel()
	torrents, _ := oneSeason()
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(), season: []obj{with(pack("s1", 50, allSix...), obj{"infoHash": "ABC"})}}
	newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream)).pass(t)
	equal(t, "grabs", s.grabs, []string{"s1"})
	if torrents.calls > 0 {
		t.Error("left files out all the same")
	}
}

func TestSearchesAgainWhenAPackIsOfNoUse(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*fakeTorrents){
		"it's gone":     func(f *fakeTorrents) { f.gone = true },
		"it's too slow": func(f *fakeTorrents) { f.files[0]["progress"] = 0.1 },
	} {
		t.Run(name, func(t *testing.T) {
			torrents, names := oneSeason()
			change(torrents)
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(2, 3, 4, 5, 6), names: names, season: []obj{with(pack("s2", 50, allSix...), obj{"infoHash": "DEF"})}}
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
			if err := h.store.KeepPack(t.Context(), h.key(t.Context(), kindShow, 1), storePack("s1", "/downloads/Pack")); err != nil {
				t.Fatal(err)
			}
			h.pass(t)
			if !torrents.gone {
				equal(t, "grabs", s.grabs, nil)
				h.clock = h.clock.Add(7 * time.Hour)
				h.pass(t)
			}
			equal(t, "grabs", s.grabs, []string{"s2"})
		})
	}
}

func TestKeepingAShowGetsTheRestOfItsPacks(t *testing.T) {
	t.Parallel()
	torrents, _ := oneSeason()
	torrents.files[4]["priority"] = 0
	h := newHarness(t, nil, &fakeArr{}, nil, threeAhead(torrents.serve(t), config.Download))
	if err := h.store.KeepPack(t.Context(), h.key(t.Context(), kindShow, 1), storePack("s1", "/downloads/Pack")); err != nil {
		t.Fatal(err)
	}
	if err := h.wholeAgain(t.Context(), 1, nil); err != nil {
		t.Fatal(err)
	}
	if len(torrents.chosen()) != len(torrents.files) {
		t.Errorf("chose %v", torrents.chosen())
	}
}

func TestWhereAFileIs(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// A pack that was grabbed lately without bringing an episode is left for a while, but not when it was
// removed from the torrent client before Sonarr could import it.
func TestTakesAPackAgainOnceItsTorrentIsGone(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		gone, down bool
		want       []string
	}{
		"still there":    {},
		"removed":        {gone: true, want: []string{"s1"}},
		"doesn't answer": {down: true},
	} {
		t.Run(name, func(t *testing.T) {
			torrents, names := oneSeason()
			torrents.gone = tt.gone
			address := torrents.serve(t)
			if tt.down {
				address = "http://127.0.0.1:1"
			}
			s := &fakeArr{
				titles: []obj{series(1, nil)}, episodes: sixEpisodes(), names: names,
				season: []obj{with(pack("s1", 50, allSix...), obj{"infoHash": "ABC"})},
			}
			for _, id := range allSix {
				s.history = append(s.history, obj{"episodeId": id, "eventType": "grabbed", "sourceTitle": "s1", "downloadId": "ABC", "date": testNow.Add(-24 * time.Hour)})
			}
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(address, config.Stream))
			h.sleep = noSleep
			h.pass(t)
			equal(t, "grabs", s.grabs, tt.want)
		})
	}
}

func TestFindsAFileOfADownload(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, seen, want string }{
		{"Film.mkv", "/dl/Film.mkv", "/dl/Film.mkv"},
		{"Film/Film.mkv", "/dl/Film", "/dl/Film/Film.mkv"},
		{"Film/Film.mkv", "/dl/Film/Film.mkv", "/dl/Film/Film.mkv"},
		{"Film/sub/Film.mkv", "/dl/Film/sub/Film.mkv", "/dl/Film/sub/Film.mkv"},
		{"Film.mkv/Film.mkv", "/dl/Film.mkv", "/dl/Film.mkv/Film.mkv"},
		{"Film.mkv/Film.mkv", "/dl/Film.mkv/Film.mkv", "/dl/Film.mkv/Film.mkv"},
		{"Film/Film.mkv", "/dl/Film.mkv", "/dl/Film.mkv"},
		{"Show/S01/E01.mkv", "/dl/renamed", "/dl/renamed/Show/S01/E01.mkv"},
	} {
		if got := (torrentFile{File: qbit.File{Name: tt.name}}).at(tt.seen); got != tt.want {
			t.Errorf("%s in %s is at %s, want %s", tt.name, tt.seen, got, tt.want)
		}
	}
}
