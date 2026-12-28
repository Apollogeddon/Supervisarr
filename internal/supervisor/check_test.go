package supervisor

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func holding(names ...string) (out []obj) {
	for i, n := range names {
		out = append(out, file(i, n, 1))
	}
	return out
}

// understood is what Sonarr makes of a name with the episodes of a show.
func understood(ids ...int) obj {
	episodes := []obj{}
	for _, id := range ids {
		episodes = append(episodes, obj{"id": id})
	}
	return obj{"series": obj{"id": 1}, "episodes": episodes}
}

func onItsWay(id, episode int, hash, title string) obj {
	return obj{
		"id": id, "episodeId": episode, "seriesId": 1, "movieId": 1, "seasonNumber": 1, "downloadId": strings.ToUpper(hash), "title": title,
		"status": "downloading", "size": 100, "sizeleft": 50, "trackedDownloadState": "downloading",
	}
}

func grabbedEvent(episode int, hash, release string) obj {
	return obj{"episodeId": episode, "eventType": "grabbed", "sourceTitle": release, "downloadId": strings.ToUpper(hash), "date": testNow}
}

// ours notes a release as one that supervisarr grabbed.
// wasNew has supervisarr remember that the client didn't have a torrent before it was grabbed.
func (h *harness) wasNew(t *testing.T, hash string) {
	t.Helper()
	if err := h.store.SetSearched(t.Context(), "torrent/new/"+strings.ToLower(hash), testNow.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
}

// ours has supervisarr remember that it grabbed releases, and that their torrents were new to the client.
func (h *harness) ours(t *testing.T, kind string, releases ...string) {
	t.Helper()
	for _, a := range []*fakeArr{h.radarr, h.sonarr} {
		if a == nil {
			continue
		}
		for _, e := range a.history {
			if hash, ok := e["downloadId"].(string); ok {
				h.wasNew(t, hash)
			}
		}
	}
	for _, r := range releases {
		if err := h.store.LogGrab(t.Context(), store.Grab{Target: store.Target{Kind: kind, ID: 1}, At: testNow, Release: r}); err != nil {
			t.Fatal(err)
		}
	}
}

func (h *harness) turnedDown(t *testing.T) (out []string) {
	t.Helper()
	all, err := h.Decisions(t.Context(), 99)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range all {
		if d.Action == "turn down" {
			out = append(out, d.Title+": "+d.Reason)
		}
	}
	return out
}

func TestWhatIsWrongWithTheFilesOfAnEpisode(t *testing.T) {
	t.Parallel()
	names := map[string]obj{
		"Show.S01E01": understood(1), "Show.S01E02": understood(2), "S 1x03": understood(3),
		// Without a season they're of the first.
		"S 05": understood(5), "S E06 - Name": understood(6), "S E02": understood(2), "S - Part 2": understood(2),
	}
	for name, tc := range map[string]struct {
		files   []string
		release string
		want    string
	}{
		"nothing":                      {files: []string{"Show.S01E01.mkv"}},
		"nothing in a folder of notes": {files: []string{"a/Show.S01E01.mkv", "a/www.example.url", "a/info.nfo", "a/Sample/sample.mkv"}},
		"a program":                    {files: []string{"a/Show.S01E01.mkv", "a/Codec.EXE"}, want: "it has a program in it, Codec.EXE"},
		"a program dressed up":         {files: []string{"Show.S01E01.mkv.scr"}, want: "it has a program in it, Show.S01E01.mkv.scr"},
		"a shortcut with a space":      {files: []string{"Show.S01E01.mkv.lnk "}, want: "it has a program in it, Show.S01E01.mkv.lnk "},
		"no video":                     {files: []string{"a/readme.txt", "a/show.zipx"}, want: "there is no video in it"},
		"only a sample":                {files: []string{"a/Sample/Show.S01E01.mkv", "a/x.rar"}, want: "there is no video in it"},
		"a title with that word":       {files: []string{"The.Sample.S01E01.mkv"}, release: "The Sample S01E01"},
		"a disc":                       {files: []string{"VIDEO_TS/VTS_01_1.VOB"}},
		"another episode":              {files: []string{"Show.S01E02.mkv"}, want: "going by their names, its files are other episodes, such as Show.S01E02.mkv"},
		"another, by its number alone": {files: []string{"1x03.mkv"}, want: "going by their names, its files are other episodes, such as 1x03.mkv"},
		"a name that says nothing":     {files: []string{"abc123.mkv"}},
		"one that does and one not":    {files: []string{"Show.S01E02.mkv", "extra.mkv"}},
		"only the number":              {files: []string{"05.mkv"}},
		"a number and a name":          {files: []string{"E06 - Name.mkv"}},
		"the show and a number":        {files: []string{"S E02.mkv"}},
		"a part":                       {files: []string{"a/S - Part 2.mkv"}},
		"a site as a folder's note":    {files: []string{"Show.S01E01.mkv", "Downloaded from www.site.com", "www.site.com", "site.com"}},
		"another beside a disc":        {files: []string{"Show.S01E02.mkv", "disc.iso"}},
		"the right one among others":   {files: []string{"Show.S01E02.mkv", "Show.S01E01.mkv"}},
		"other subtitles don't matter": {files: []string{"Show.S01E01.mkv", "Show.S01E02.srt"}},
		"only its subtitles are right": {files: []string{"Show.S01E02.mkv", "Show.S01E01.srt"}, want: "going by their names, its files are other episodes, such as Show.S01E02.mkv"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil, &fakeArr{names: names}, nil, nil)
			var files []qbit.File
			for i, n := range tc.files {
				files = append(files, qbit.File{Index: i, Name: n})
			}
			_, f, err := h.episodesFault(t.Context(), 1, "S", tc.release, files, map[int]bool{1: true})
			if err != nil || f.why != tc.want {
				t.Errorf("%q, %v, want %q", f.why, err, tc.want)
			}
		})
	}
}

func TestAProgramCalledCom(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"a/setup.com": "it has a program in it, setup.com", "www.site.com": "", "From site.com": ""} {
		f, err := findFault("x", []qbit.File{{Name: "x.mkv", Size: 9}, {Name: name, Size: 9}}, func(int) (string, error) { return "", nil })
		if err != nil || f.why != want {
			t.Errorf("%s: %q, %v", name, f.why, err)
		}
	}
}

func TestWhatIsWrongWithTheFilesOfAFilm(t *testing.T) {
	t.Parallel()
	about := func(title string, year int) obj {
		return obj{"parsedMovieInfo": obj{"movieTitles": []string{title}, "year": year}}
	}
	names := map[string]obj{
		"right": {"movie": obj{"id": 1}}, "library": {"movie": obj{"id": 2}}, "other": about("Something Else", 1999),
		"translated": about("Der Film", 2017), "number": about("Blade Walker", 2049), "festival": about("Festival Cut", 2018), "no year": about("Something Else", 0),
	}
	const another = "going by its name, it's another film"
	for name, want := range map[string]string{
		"right": "", "library": another, "other": another, "translated": "", "number": "", "festival": "", "no year": "", "unread": "", "other+right": "", "other+unread": "", "other+library": another,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, &fakeArr{names: names, titles: []obj{movie(1, obj{"title": "Blade Walker 2049", "year": 2017})}}, nil, nil, nil)
			var files []qbit.File
			for n := range strings.SplitSeq(name, "+") {
				files = append(files, qbit.File{Name: n + ".mkv"})
			}
			if _, f, err := h.filmFault(t.Context(), 1, "x", files); err != nil || f.why != want {
				t.Errorf("%q, %v, want %q", f.why, err, want)
			}
		})
	}
}

// What is known when it's grabbed is checked there and then, and the next best release taken.
func TestTakesTheNextReleaseWhenOneHasTheWrongFiles(t *testing.T) {
	t.Parallel()
	hashed := func(o obj, hash string) obj { return with(o, obj{"infoHash": hash}) }
	t.Run("film", func(t *testing.T) {
		torrents := &fakeTorrents{more: map[string][]obj{"bad": holding("x/Film.mkv", "x/setup.exe"), "good": holding("Film.mkv")}}
		// The indexer of the first doesn't say its hash.
		r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {release("a", 90), hashed(release("b", 50), "GOOD")}}}
		r.onGrab = func(guid string) {
			if guid == "a" {
				r.queue, r.history = []obj{onItsWay(11, 0, "bad", "a")}, []obj{grabbedEvent(0, "bad", "a")}
			}
		}
		r.onDelete = func() { r.queue = nil }
		h := newHarness(t, r, nil, []string{"m1"}, threeAhead(torrents.serve(t), config.Stream))
		h.sleep = noSleep
		h.pass(t)
		equal(t, "grabs", r.grabs, []string{"a", "b"})
		if len(r.writes) != 1 || !strings.HasPrefix(r.writes[0], "DELETE queue/11?") || !strings.Contains(r.writes[0], "removeFromClient=true") {
			t.Errorf("wrote %v", r.writes)
		}
		equal(t, "turned down", h.turnedDown(t), []string{"M: it has a program in it, setup.exe: a"})
		for _, f := range torrents.more["bad"] {
			if f["priority"] != 0 {
				t.Errorf("left %v on", f)
			}
		}
		// It doesn't come back.
		r.queue = nil
		h.clock = h.clock.Add(retryAfter)
		h.pass(t)
		equal(t, "grabs", r.grabs, []string{"a", "b", "b"})
	})
	t.Run("pack", func(t *testing.T) {
		torrents, names := oneSeason()
		torrents.more = map[string][]obj{"bad": holding("Other/S01E05.mkv", "Other/S01E06.mkv")}
		s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes(), names: names, season: []obj{
			hashed(with(pack("bad", 90, allSix...), obj{"qualityWeight": 900}), "BAD"), hashed(pack("s1", 50, allSix...), "ABC"),
		}}
		s.onGrab = func(string) {
			s.queue = []obj{onItsWay(1, 1, "bad", "bad"), onItsWay(2, 2, "bad", "bad"), onItsWay(3, 3, "bad", "bad")}
		}
		h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
		h.sleep = noSleep
		h.pass(t)
		equal(t, "grabs", s.grabs, []string{"bad", "s1"})
		equal(t, "files", torrents.chosen(), []string{"0", "1", "2", "8"})
		equal(t, "turned down", h.turnedDown(t), []string{"S: going by their names, its files are other episodes, such as S01E05.mkv: bad"})
		// Its names could mislead, so the user can still pick it.
		fakes, err := h.store.SwappedOut(t.Context(), h.fakeKey(t.Context(), kindShow, 1))
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "never offered again", fakes, nil)
	})
	t.Run("not more than three at a time", func(t *testing.T) {
		torrents := &fakeTorrents{more: map[string][]obj{}}
		r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {}}}
		h := newHarness(t, r, nil, []string{"m1"}, threeAhead(torrents.serve(t), config.Stream))
		h.sleep = noSleep
		for i := range 5 {
			hash := fmt.Sprintf("bad%d", i)
			torrents.more[hash] = holding("setup.exe")
			r.single["movie"] = append(r.single["movie"], hashed(release(hash, 90-i), hash))
		}
		r.onGrab = func(guid string) { r.queue = []obj{onItsWay(1, 0, guid, guid)} }
		r.onDelete = func() { r.queue = nil }
		h.pass(t)
		equal(t, "grabs", r.grabs, []string{"bad0", "bad1", "bad2"})
		h.clock = h.clock.Add(5 * time.Minute)
		h.pass(t)
		equal(t, "grabs too soon", r.grabs[3:], nil)
		h.clock = h.clock.Add(retryFailed)
		h.pass(t)
		equal(t, "grabs", r.grabs[3:], []string{"bad3", "bad4"})
	})
}

// lateEpisode is a download of episode 1 on its way, whose files are known only now.
func lateEpisode(files ...string) (*fakeTorrents, *fakeArr) {
	_, names := oneSeason()
	return &fakeTorrents{files: holding(files...)}, &fakeArr{
		titles: []obj{series(1, nil)}, episodes: airing([]obj{episode(1, nil)})[:2], names: names,
		queue: []obj{onItsWay(11, 1, "abc", "the torrent's own name")}, history: []obj{grabbedEvent(1, "abc", "S.S01E01-A")},
		season: []obj{with(release("S.S01E01-A", 90, 1), obj{"infoHash": "ABC"}), release("S.S01E01-B", 50, 1)},
		single: map[string][]obj{"1": {with(release("S.S01E01-A", 90, 1), obj{"infoHash": "ABC"}), release("S.S01E01-B", 50, 1)}},
	}
}

func TestChecksADownloadOnceItsFilesAreKnown(t *testing.T) {
	t.Parallel()
	const reason = "S S01E01: it has a program in it, setup.exe: S.S01E01-A"
	for name, tc := range map[string]struct {
		files  []string
		change func(*testing.T, *harness, *fakeTorrents, *fakeArr)
		config func(*config.Config)
		want   []string // turned down
		grabs  []string
	}{
		"a program":                    {files: []string{"S01E01.mkv", "setup.exe"}, want: []string{reason}, grabs: []string{"S.S01E01-B"}},
		"no video":                     {files: []string{"x.txt"}, want: []string{"S S01E01: there is no video in it: S.S01E01-A"}, grabs: []string{"S.S01E01-B"}},
		"wrong":                        {files: []string{"S01E04.mkv"}, want: []string{"S S01E01: going by their names, its files are other episodes, such as S01E04.mkv: S.S01E01-A"}, grabs: []string{"S.S01E01-B"}},
		"fine":                         {files: []string{"S01E01.mkv"}},
		"unreadable":                   {files: []string{"abc.mkv"}},
		"files not known yet":          {files: []string{"setup.exe"}, change: func(_ *testing.T, _ *harness, f *fakeTorrents, _ *fakeArr) { f.late = 99 }},
		"client down":                  {files: []string{"setup.exe"}, change: func(_ *testing.T, _ *harness, f *fakeTorrents, _ *fakeArr) { f.down = true }},
		"not in the client":            {files: []string{"setup.exe"}, change: func(_ *testing.T, _ *harness, f *fakeTorrents, _ *fakeArr) { f.gone = true }},
		"client mixes up its torrents": {files: []string{"setup.exe"}, change: func(_ *testing.T, _ *harness, f *fakeTorrents, _ *fakeArr) { f.mixed = true }},
		"imported from": {files: []string{"S01E04.mkv", "setup.exe"}, change: func(_ *testing.T, _ *harness, _ *fakeTorrents, s *fakeArr) {
			s.history = append(s.history, obj{"episodeId": 2, "eventType": "downloadFolderImported", "downloadId": "ABC", "date": testNow})
		}},
		"being imported": {files: []string{"setup.exe"}, change: func(_ *testing.T, _ *harness, _ *fakeTorrents, s *fakeArr) {
			s.queue[0]["trackedDownloadState"] = "importing"
		}},
		"grabbed by someone else": {files: []string{"setup.exe"}, change: func(_ *testing.T, _ *harness, _ *fakeTorrents, s *fakeArr) {
			s.history[0]["sourceTitle"] = "S.S01E01-Z"
		}},
		"not supervisarr's title": {files: []string{"setup.exe"}, change: func(_ *testing.T, _ *harness, _ *fakeTorrents, s *fakeArr) { s.titles[0]["tags"] = []int{} }},
		"no torrent client":       {files: []string{"setup.exe"}, config: func(c *config.Config) { c.TorrentClient = config.TorrentClient{} }},
		"dry run":                 {files: []string{"S01E01.mkv", "setup.exe"}, config: func(c *config.Config) { c.DryRun = true }, want: []string{reason}},
	} {
		t.Run(name, func(t *testing.T) {
			torrents, s := lateEpisode(tc.files...)
			set := threeAhead(torrents.serve(t), config.Stream)
			h := newHarness(t, nil, s, []string{"s1"}, func(c *config.Config) {
				if set(c); tc.config != nil {
					tc.config(c)
				}
			})
			h.sleep = noSleep
			h.ours(t, kindShow, "S.S01E01-A")
			if tc.change != nil {
				tc.change(t, h, torrents, s)
			}
			s.onDelete = func() { s.queue = nil }
			h.pass(t)
			h.pass(t)
			equal(t, "turned down", h.turnedDown(t), tc.want)
			equal(t, "grabs", s.grabs, tc.grabs)
			drops := 0
			if tc.grabs != nil {
				drops = 1
			}
			if len(s.writes) != drops {
				t.Errorf("wrote %v", s.writes)
			}
		})
	}
}

// When it was grabbed but not noted whether the client had it before, it may well be in use.
func TestLeavesATorrentThatMayNotBeNew(t *testing.T) {
	t.Parallel()
	torrents, s := lateEpisode("S01E04.mkv", "setup.exe")
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.ours(t, kindShow, "S.S01E01-A")
	if err := h.store.ForgetSearches(t.Context(), "torrent/new/abc"); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	h.pass(t)
	equal(t, "turned down", h.turnedDown(t), nil)
	equal(t, "writes", s.writes, nil)
	equal(t, "files", torrents.chosen(), []string{"0", "1"})
}

func TestChecksAfterARestart(t *testing.T) {
	t.Parallel()
	torrents, s := lateEpisode("S01E01.mkv", "setup.exe")
	torrents.late = 99
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.sleep = noSleep
	h.ours(t, kindShow, "S.S01E01-A")
	h.pass(t)
	equal(t, "turned down", h.turnedDown(t), nil)
	torrents.late = 0
	again := New(h.cfg, h.plex, h.store, h.log)
	again.now, again.sleep = h.now, noSleep
	s.onDelete = func() { s.queue = nil }
	if err := again.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := h.turnedDown(t); len(got) != 1 {
		t.Errorf("turned down %v", got)
	}
}

// A fine download isn't looked at again, whatever happens to its files.
func TestChecksADownloadOnce(t *testing.T) {
	t.Parallel()
	torrents, s := lateEpisode("S01E01.mkv")
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.ours(t, kindShow, "S.S01E01-A")
	h.pass(t)
	torrents.files = holding("setup.exe")
	h.pass(t)
	equal(t, "turned down", h.turnedDown(t), nil)
}

// The same title turned down again waits as after a failed grab, rather than going round in every pass.
func TestWaitsWhenATitleIsTurnedDownAgain(t *testing.T) {
	t.Parallel()
	torrents, s := lateEpisode("setup.exe")
	s.season = []obj{with(release("S.S01E01-B", 50, 1), obj{"infoHash": "DEF"}), with(release("S.S01E01-C", 40, 1), obj{"infoHash": "GHI"})}
	s.single = map[string][]obj{"1": s.season}
	torrents.more = map[string][]obj{"def": nil, "ghi": holding("S01E01.mkv")}
	h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
	h.sleep = noSleep
	h.ours(t, kindShow, "S.S01E01-A")
	s.onDelete = func() { s.queue = nil }
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"S.S01E01-B"})
	s.queue, s.history = []obj{onItsWay(12, 1, "def", "b")}, []obj{grabbedEvent(1, "def", "S.S01E01-B")}
	torrents.more["def"] = holding("setup.exe")
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"S.S01E01-B"})
	h.clock = h.clock.Add(retryFailed)
	h.pass(t)
	equal(t, "grabs", s.grabs, []string{"S.S01E01-B", "S.S01E01-C"})
}

// Several downloads at once: programs go, but it doubts a client that shows no video in any of them.
func TestDoesNotEmptyTheQueue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		file string
		want int
	}{"programs": {"setup.exe", 6}, "no video": {"notes.txt", maxDoubts}} {
		t.Run(name, func(t *testing.T) {
			torrents := &fakeTorrents{more: map[string][]obj{}}
			s := &fakeArr{titles: []obj{series(1, nil)}, episodes: sixEpisodes()}
			h := newHarness(t, nil, s, []string{"s1"}, threeAhead(torrents.serve(t), config.Stream))
			for _, id := range allSix {
				hash, name := fmt.Sprintf("a%d", id), fmt.Sprintf("S.S01E0%d", id)
				torrents.more[hash] = holding(tc.file)
				s.queue, s.history = append(s.queue, onItsWay(id, id, hash, name)), append(s.history, grabbedEvent(id, hash, name))
				h.ours(t, kindShow, name)
			}
			h.pass(t)
			if got := h.turnedDown(t); len(got) != tc.want {
				t.Errorf("turned down %d: %v", len(got), got)
			}
			if tc.want == maxDoubts {
				// One that is fine means that the client is as well.
				s.queue = s.queue[maxDoubts:]
				torrents.more["a4"] = holding("abc.mkv")
				h.pass(t)
				if got := h.turnedDown(t); len(got) != maxDoubts+2 {
					t.Errorf("turned down %d after a good one: %v", len(got), got)
				}
			}
		})
	}
}

func TestTurnsDownACollectionWithAProgram(t *testing.T) {
	t.Parallel()
	torrents := &fakeTorrents{late: 99, files: holding("Films/M.mkv", "Films/setup.exe")}
	r := &fakeArr{titles: []obj{movie(1, nil)}, names: map[string]obj{"M": {"movie": obj{"id": 1}}}, history: []obj{grabbedEvent(0, "abc", "M Collection")}}
	r.queue = []obj{with(onItsWay(11, 0, "abc", "M Collection"), obj{"movieId": 0})}
	h := newHarness(t, r, nil, []string{"m1"}, threeAhead(torrents.serve(t), config.Stream))
	h.ours(t, kindFilm, "M Collection")
	if err := h.store.KeepPack(t.Context(), h.key(t.Context(), kindFilm, 1), store.Pack{Hash: "abc", Name: "M Collection"}); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	equal(t, "turned down", h.turnedDown(t), nil)
	torrents.late = 0
	h.pass(t)
	equal(t, "turned down", h.turnedDown(t), []string{"M: it has a program in it, setup.exe: M Collection"})
	if len(r.writes) != 1 || !strings.HasPrefix(r.writes[0], "DELETE queue/11?") {
		t.Errorf("wrote %v", r.writes)
	}
}

func TestLeavesUsenetAlone(t *testing.T) {
	t.Parallel()
	torrents := &fakeTorrents{more: map[string][]obj{"nzb": holding("setup.exe")}}
	r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": {with(release("a", 90), obj{"protocol": "usenet"})}}, history: []obj{grabbedEvent(0, "nzb", "a")}}
	h := newHarness(t, r, nil, []string{"m1"}, threeAhead(torrents.serve(t), config.Stream))
	h.pass(t)
	equal(t, "grabs", r.grabs, []string{"a"})
	equal(t, "turned down", h.turnedDown(t), nil)
}
