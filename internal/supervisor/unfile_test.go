package supervisor

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// aShow has three seasons of two episodes, each season from a torrent of its own, but S01 E02 and S02 E01 share a
// file when joined is set.
func aShow(t *testing.T, theirs, joined bool, listed ...string) (*harness, *fakeArr, *fakeTorrents) {
	t.Helper()
	tags := []int{7}
	if theirs {
		tags = []int{}
	}
	f := &fakeArr{titles: []obj{series(1, obj{
		"title": "Signal Hill", "tags": tags, "monitored": true, "path": "/tv/Signal Hill",
		"statistics": obj{"episodeFileCount": 6, "sizeOnDisk": 60},
	})}, broken: map[string]bool{}}
	client := &fakeTorrents{more: map[string][]obj{}}
	for season := 1; season <= 3; season++ {
		hash := "season" + string(rune('0'+season))
		client.more[hash] = []obj{file(0, "x.mkv", 1)}
		for n := 1; n <= 2; n++ {
			id := 10*season + n
			fileID := 100 + id
			if joined && id == 21 {
				fileID = 112
			}
			f.episodes = append(f.episodes, episode(id, obj{"seasonNumber": season, "episodeNumber": n, "hasFile": true, "monitored": n == 1, "episodeFileId": fileID}))
			f.files = append(f.files, obj{"id": fileID, "seasonNumber": season, "size": 10, "seriesId": 1})
			f.history = append(f.history,
				obj{"eventType": "grabbed", "downloadId": strings.ToUpper(hash), "sourceTitle": "Release " + hash, "seriesId": 1, "episodeId": id, "date": "2026-05-01T00:00:00Z"},
				obj{"eventType": "downloadFolderImported", "downloadId": strings.ToUpper(hash), "seriesId": 1, "episodeId": id, "date": "2026-05-01T01:00:00Z"})
		}
	}
	f.onDelete = func() {
		last := f.writes[len(f.writes)-1]
		f.episodes = slices.Clone(f.episodes)
		for i, e := range f.episodes {
			if strings.HasPrefix(last, "DELETE episodefile/"+itoa(e["episodeFileId"])+"?") {
				f.episodes[i] = with(with(obj{}, e), obj{"hasFile": false, "episodeFileId": 0})
			}
		}
	}
	if len(listed) == 0 {
		listed = []string{"s1", "s2"}
	}
	h := newHarness(t, nil, f, listed, func(c *config.Config) {
		c.Torrent = config.Torrent{URL: client.serve(t)}
	})
	for hash := range client.more {
		if !theirs {
			if err := h.noteTorrent(t.Context(), hash, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	return h, f, client
}

func itoa(v any) string {
	n, _ := v.(int)
	out := ""
	for ; n > 0; n /= 10 {
		out = string(rune('0'+n%10)) + out
	}
	return out
}

// deletes are the files that it was told to delete, and what it was told to fetch or not.
func deletes(f *fakeArr) (out []string) {
	for i, w := range f.writes {
		switch {
		case strings.HasPrefix(w, "DELETE "):
			w, _, _ = strings.Cut(w, "?")
			out = append(out, w)
		case w == "PUT episode/monitor":
			ids := []string{}
			for _, id := range f.bodies[i]["episodeIds"].([]any) {
				ids = append(ids, itoa(int(id.(float64))))
			}
			out = append(out, map[bool]string{true: "fetch ", false: "leave "}[f.bodies[i]["monitored"] == true]+strings.Join(ids, " "))
		}
	}
	return out
}

func TestRemovesTheFilesOfSomeEpisodes(t *testing.T) {
	t.Parallel()
	h, f, client := aShow(t, true, false)
	// The numbers can only name episodes: nothing else that the app has is ever deleted.
	gone, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{Seasons: []int{2}, Episodes: []int{11, 999}})
	if err != nil || gone {
		t.Fatal(gone, err)
	}
	// It's told not to fetch them first, or it would right away.
	equal(t, "writes", deletes(f), []string{"leave 11 21", "DELETE episodefile/111", "DELETE episodefile/121", "DELETE episodefile/122"})
	equal(t, "torrents", client.deleted, []string{"season2"})
	equal(t, "watchlist", h.listed(t), []string{"s1", "s2"})
	if got := h.reasons(t); !strings.Contains(got, "delete files: you asked to: three episodes") && !strings.Contains(got, "delete files: you asked to: 3 episodes") {
		t.Errorf("says %s", got)
	}
	left, err := h.store.LeftTorrents(t.Context())
	if err != nil || len(left) > 0 {
		t.Errorf("still has %v, %v", left, err)
	}
	// The other half of the first season is what still uses its torrent.
	if _, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{Episodes: []int{12}}); err != nil {
		t.Fatal(err)
	}
	equal(t, "torrents after the rest", client.deleted, []string{"season2", "season1"})
	if _, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{Seasons: []int{1}}); !errors.Is(err, ErrNothingHere) {
		t.Errorf("again: %v", err)
	}
}

func TestDoesntRemoveHalfAFile(t *testing.T) {
	t.Parallel()
	h, f, _ := aShow(t, true, true)
	if _, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{Seasons: []int{1}}); !errors.Is(err, ErrHalfFile) || len(f.writes) > 0 {
		t.Fatalf("got %v, writes %v", err, f.writes)
	}
	if _, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{Episodes: []int{12, 21}}); err != nil {
		t.Fatal(err)
	}
	equal(t, "writes", deletes(f), []string{"leave 21", "DELETE episodefile/112"})
}

func TestGoesOnFetchingWhatCouldNotBeDeleted(t *testing.T) {
	t.Parallel()
	h, f, client := aShow(t, true, false)
	f.broken["DELETE episodefile/111"] = true
	if _, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{Seasons: []int{1}}); err == nil {
		t.Fatal("says that all went well")
	}
	equal(t, "writes", deletes(f), []string{"leave 11", "DELETE episodefile/112", "fetch 11"})
	equal(t, "torrents", client.deleted, nil)
}

func TestRemovesAllTheFiles(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		theirs bool
		listed []string
		gone   bool
	}{
		"a download on the watchlist": {true, []string{"s1", "s2"}, false},
		"a stream on the watchlist":   {false, []string{"s1", "s2"}, false},
		"a download off it":           {true, []string{"s2"}, true},
		"a stream off it":             {false, []string{"s2"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, f, client := aShow(t, c.theirs, false, c.listed...)
			f.mayErase = true
			gone, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{All: true})
			if err != nil || gone != c.gone || (len(f.titles) == 0) != c.gone {
				t.Fatalf("got %t, %v; it has %v", gone, err, f.titles)
			}
			equal(t, "watchlist", h.listed(t), c.listed)
			if !c.gone {
				slices.Sort(client.deleted)
				equal(t, "torrents", client.deleted, []string{"season1", "season2", "season3"})
				// Nothing is searched for again.
				h.clock = h.clock.Add(24 * time.Hour)
				h.pass(t)
				equal(t, "searches", f.searches, nil)
			}
		})
	}
}

func TestLeavesThePackThatMoreComesFrom(t *testing.T) {
	t.Parallel()
	h, _, client := aShow(t, false, false)
	if err := h.store.KeepPack(t.Context(), "series/1", store.Pack{Hash: "season1", Name: "Release", Path: "/downloads/Release"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{Seasons: []int{1}}); err != nil {
		t.Fatal(err)
	}
	equal(t, "torrents", client.deleted, nil)
}

func TestTriesTheTorrentsAgainLater(t *testing.T) {
	t.Parallel()
	h, _, client := aShow(t, true, false)
	h.useLock.Lock() // something may start to use one
	_, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{Seasons: []int{1}})
	h.useLock.Unlock()
	if err != nil || len(client.deleted) > 0 {
		t.Fatal(client.deleted, err)
	}
	h.pass(t)
	equal(t, "torrents", client.deleted, []string{"season1"})
}

func TestRemovesNothingMeanwhile(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		set  func(*harness) error
		want error
	}{
		"keeping": {func(h *harness) error {
			return h.store.AddKeep(t.Context(), "series/1", store.Keep{Kind: kindShow, ID: 1})
		}, ErrKeeping},
		"swapping": {func(h *harness) error {
			return h.store.SetReplacing(t.Context(), "series/1", store.Replacing{Kind: kindShow, ID: 1, Parts: []store.Part{{Hash: "x", Moving: []store.Moving{{Episode: 11, State: "waiting"}}}}})
		}, ErrSwapping},
	} {
		h, f, _ := aShow(t, true, false)
		if err := c.set(h); err != nil {
			t.Fatal(err)
		}
		if _, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{Seasons: []int{1}}); !errors.Is(err, c.want) || len(f.writes) > 0 {
			t.Errorf("%s: got %v, writes %v", name, err, f.writes)
		}
	}
}

func TestADryRunRemovesNoFiles(t *testing.T) {
	t.Parallel()
	h, f, client := aShow(t, true, false)
	h.cfg.DryRun = true
	for _, which := range []Which{{All: true}, {Seasons: []int{1}}} {
		if _, err := h.RemoveFiles(t.Context(), kindShow, 1, which); !errors.Is(err, ErrDryRun) {
			t.Errorf("got %v", err)
		}
	}
	if _, err := h.Unlist(t.Context(), kindShow, 1); !errors.Is(err, ErrDryRun) {
		t.Errorf("unlist: %v", err)
	}
	if len(f.writes)+len(client.deleted) > 0 || len(h.listed(t)) != 2 {
		t.Errorf("wrote %v, deleted %v", f.writes, client.deleted)
	}
}

func TestRemovesTheFileOfAFilm(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]bool{"goes": false, "doesn't": true} {
		h, f, client := aRemovable(t, obj{"tags": []int{}, "monitored": true, "movieFile": obj{"id": 5}}, nil)
		f.onDelete = func() { f.titles = []obj{filmAt(1, obj{"tags": []int{}, "hasFile": false})} }
		f.broken["DELETE moviefile/5"] = broken
		_, err := h.RemoveFiles(t.Context(), kindFilm, 1, Which{All: true})
		if (err != nil) != broken || (len(client.deleted) == 0) != broken {
			t.Errorf("%s: %v, deleted %v", name, err, client.deleted)
		}
		on := false
		for i, w := range f.writes {
			if w == "PUT movie/editor" {
				on = f.bodies[i]["monitored"] == true
			}
		}
		if on != broken {
			t.Errorf("%s: writes %v %v", name, f.writes, f.bodies)
		}
	}
}

func TestTheWatchlistButton(t *testing.T) {
	t.Parallel()
	h, f, client := aShow(t, true, false)
	ctx := t.Context()
	listing := func() Listing {
		t.Helper()
		d, err := h.Kept(ctx, kindShow, 1)
		if err != nil {
			t.Fatal(err)
		}
		return d.Listing
	}
	if got := listing(); got != "" {
		t.Errorf("before a pass: %q", got)
	}
	h.pass(t)
	if got := listing(); got != OnList {
		t.Errorf("after a pass: %q", got)
	}
	if gone, err := h.Unlist(ctx, kindShow, 1); err != nil || gone {
		t.Fatal(gone, err)
	}
	equal(t, "watchlist", h.listed(t), []string{"s2"})
	// Plex may still answer with the old one.
	h.noteListed([]title{{id: 1, Item: plex.Item{RatingKey: "s1", Type: plex.Show}}}, h.clock.Add(time.Second))
	if got := listing(); got != OffList {
		t.Errorf("once pressed: %q", got)
	}
	h.noteListed([]title{{id: 1, Item: plex.Item{RatingKey: "s1", Type: plex.Show}}}, h.clock.Add(time.Hour))
	if got := listing(); got != OnList {
		t.Errorf("once it's back: %q", got)
	}
	if len(deletes(f))+len(client.deleted) > 0 {
		t.Errorf("deleted %v %v", deletes(f), client.deleted)
	}
}

// With nothing here, there's nothing left to be in the app for.
func TestATitleWithoutFilesLeavesWithTheWatchlist(t *testing.T) {
	t.Parallel()
	h, f, _ := aShow(t, true, false)
	f.mayErase = true
	if _, err := h.RemoveFiles(t.Context(), kindShow, 1, Which{All: true}); err != nil {
		t.Fatal(err)
	}
	gone, err := h.Unlist(t.Context(), kindShow, 1)
	if err != nil || !gone || len(f.titles) > 0 {
		t.Errorf("got %t, %v; it has %v", gone, err, f.titles)
	}
	equal(t, "watchlist", h.listed(t), []string{"s2"})
}

func TestMarksSomeEpisodes(t *testing.T) {
	t.Parallel()
	h, _, _ := aShow(t, false, false)
	if err := h.MarkWatched(t.Context(), kindShow, 1, Stretch{Some: []int{12, 31}}, true); err != nil {
		t.Fatal(err)
	}
	d, err := h.Details(t.Context(), kindShow, 1)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	for _, s := range d.Seasons {
		for _, e := range s.Episodes {
			if e.Seen {
				seen = append(seen, itoa(e.ID))
			}
			if e.Size != 10 {
				t.Errorf("episode %d takes %d", e.ID, e.Size)
			}
		}
	}
	equal(t, "seen", seen, []string{"12", "31"})
}

func TestPutsATitleOnTheWatchlist(t *testing.T) {
	t.Parallel()
	for _, dry := range []bool{false, true} {
		f := fakeFilms(movie(2, obj{"title": "Far Shore", "tags": []int{}, "hasFile": true}))
		h := newHarness(t, f, nil, []string{"m1"}, func(c *config.Config) { c.DryRun = dry })
		if err := h.store.SetFollow(t.Context(), "movie/2", store.Follow{Kind: kindFilm, ID: 2, Stopped: true}); err != nil {
			t.Fatal(err)
		}
		if err := h.List(t.Context(), kindFilm, 2); !errors.Is(err, map[bool]error{true: ErrDryRun}[dry]) {
			t.Fatalf("got %v", err)
		}
		want := map[bool][]string{false: {"m1", "m2"}, true: {"m1"}}[dry]
		equal(t, "watchlist", h.listed(t), want)
		follows, err := h.store.Follows(t.Context())
		if err != nil || follows["movie/2"].Stopped != dry {
			t.Errorf("dry run %t: follows %v, %v", dry, follows, err)
		}
	}
	h, _, _ := aShow(t, true, false)
	if err := h.List(t.Context(), kindShow, 9); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("another: %v", err)
	}
}

func TestReadsLanguagesForTheLists(t *testing.T) {
	t.Parallel()
	h, f, _ := aShow(t, true, false)
	h.cfg.Languages.Audio = config.Values{"English"}
	for _, o := range f.files {
		o["languages"] = []obj{{"id": 2, "name": "French"}}
		o["mediaInfo"] = obj{"audioLanguages": "fra"}
	}
	f.titles[0]["originalLanguage"] = obj{"id": 2, "name": "French"}
	lacking := func() (n int) {
		t.Helper()
		kept, err := h.KeptTitles(t.Context())
		if err != nil || len(kept) != 1 {
			t.Fatal(kept, err)
		}
		for _, s := range kept[0].Lacks {
			n += len(s.Lacks)
		}
		return n
	}
	if n := lacking(); n != 0 {
		t.Errorf("before a pass: %d", n)
	}
	h.pass(t)
	if lacking() == 0 {
		t.Error("says nothing of the missing audio")
	}
	f.titles[0]["statistics"] = obj{"episodeFileCount": 0}
	h.pass(t)
	if n := lacking(); n != 0 {
		t.Errorf("once it's deleted: %d", n)
	}
}
