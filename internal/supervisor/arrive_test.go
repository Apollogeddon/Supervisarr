package supervisor

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
)

// twoOfOld is a show with two episodes from one download, swapped for another.
func twoOfOld(t *testing.T, client bool, files ...string) (*living, string) {
	t.Helper()
	l := newLiving(t, false, client, map[int]string{101: "old", 102: "old"})
	l.named(101, 102)
	l.sends("new", 0.5, []int{101, 102}, files...)
	return l, l.swapTo(t, partOf("new", 101, 102))
}

func said(t *testing.T, l *living, want string) {
	t.Helper()
	if told := l.told(t); len(told) == 0 || !strings.Contains(strings.Join(told, "\n"), want) {
		t.Errorf("told %q, want %q", told, want)
	}
}

// stayed checks that the old copies are all there, and the new download isn't.
func stayed(t *testing.T, l *living, ids ...int) {
	t.Helper()
	for _, id := range ids {
		if got := l.from(t, id); got != "old" {
			t.Errorf("%d is from %q", id, got)
		}
	}
	if l.client.more["old"] == nil {
		t.Error("the old download is gone")
	}
	if l.client.more["new"] != nil {
		t.Error("the new download is still there")
	}
}

func TestSwapsWhatANewCopyHas(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		client bool
		files  []string
		inPack []obj
		want   map[int]string
	}{
		"both in one file": {
			client: true, files: []string{"new/both.mkv"},
			want: map[int]string{101: "new", 102: "new"},
		},
		"only one of them": {
			client: true, files: []string{"new/101.mkv"},
			want: map[int]string{101: "new", 102: "old"},
		},
		"names that say nothing": {
			client: true, files: []string{"new/a.mkv", "new/b.mkv"},
			inPack: []obj{{"path": "/dl/new/a.mkv", "episodes": []obj{{"id": 101, "seriesId": 1}}, "size": 5}, {"path": "/dl/new/b.mkv", "episodes": []obj{{"id": 102, "seriesId": 1}}, "size": 5}},
			want:   map[int]string{101: "new", 102: "new"},
		},
		"as the app sees them": {
			inPack: []obj{{"path": "/dl/new/both.mkv", "episodes": []obj{{"id": 101, "seriesId": 1}, {"id": 102, "seriesId": 1}}, "size": 5}, {"path": "/dl/new/sample.mkv", "episodes": []obj{{"id": 101, "seriesId": 1}}, "size": 9}},
			want:   map[int]string{101: "new", 102: "new"},
		},
		"only one as the app sees them": {
			inPack: []obj{{"path": "/dl/new/a.mkv", "episodes": []obj{{"id": 101, "seriesId": 1}}, "size": 5}, {"path": "/dl/new/c.mkv", "episodes": []obj{{"id": 103, "seriesId": 1}}, "size": 5}},
			want:   map[int]string{101: "new", 102: "old"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			l, _ := twoOfOld(t, c.client, c.files...)
			l.names["both"] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": 101}, {"id": 102}}, "parsedEpisodeInfo": obj{}}
			l.inPack = c.inPack
			l.goOn(time.Minute)
			l.arrives("new")
			l.goOn(time.Hour)
			for id, from := range c.want {
				if got := l.from(t, id); got != from {
					t.Errorf("%d is from %q, not %q: %q", id, got, from, l.told(t))
				}
			}
			// The old download goes only when neither is from it.
			if there := l.client.more["old"] != nil; c.client && there != (c.want[102] == "old") {
				t.Errorf("the old download is there: %v", there)
			}
		})
	}
}

func TestGivesUpOnWhatCantBeTaken(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		client bool
		do     func(*living)
		say    string
	}{
		"nothing in its folder":      {false, func(*living) {}, "finds no video"},
		"only a sample":              {false, func(l *living) { l.inPack = []obj{{"path": "/dl/new/sample.mkv", "size": 5}} }, "finds no video"},
		"the app doesn't say where":  {false, func(l *living) { l.queue[0]["outputPath"], l.queue[1]["outputPath"] = "", "" }, "doesn't see the download"},
		"nor where the client's are": {true, func(l *living) { l.queue[0]["outputPath"], l.queue[1]["outputPath"] = "", "" }, "doesn't see the download"},
		"no space":                   {true, func(l *living) { l.against = []obj{{"reason": "Not enough free space"}} }, "Not enough free space"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l, key := twoOfOld(t, c.client, "new/101.mkv", "new/102.mkv")
			l.Swaps(t.Context()) // grabs it, and the app doesn't have a path yet
			c.do(l)
			l.arrives("new")
			l.goOn(time.Minute)
			if r, there := l.pending(t, key); !there || !r.Ended.IsZero() {
				t.Fatalf("it gave up at once: %+v", r)
			}
			l.goOn(troubleFor + time.Hour)
			said(t, l, c.say)
			for _, id := range []int{101, 102} {
				if got := l.from(t, id); got != "old" {
					t.Errorf("%d is from %q", id, got)
				}
			}
			for _, w := range l.writes {
				if w == "POST command" {
					t.Error("imported it all the same")
				}
			}
		})
	}
}

// What is in the way can go away.
func TestTakesACopyOnceThereIsSpace(t *testing.T) {
	t.Parallel()
	l, _ := twoOfOld(t, true, "new/101.mkv", "new/102.mkv")
	l.against = []obj{{"reason": "Not enough free space"}}
	l.Swaps(t.Context())
	l.arrives("new")
	l.goOn(10 * time.Minute)
	l.against = nil
	l.goOn(10 * time.Minute)
	if l.from(t, 101) != "new" || l.from(t, 102) != "new" {
		t.Errorf("told %q", l.told(t))
	}
}

func TestLeavesAnAppThatImportsByItself(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
	l.sends("new", 1, []int{0}, "new/new.mkv")
	key := l.swapTo(t, partOf("new", 0))
	l.Swaps(t.Context())
	l.queue[0]["trackedDownloadState"] = "importing"
	l.goOn(10 * time.Minute)
	equal(t, "writes", l.writes, nil)
	l.has(0, "New", "NEW", "/dl/new/new.mkv")
	l.goOn(time.Minute)
	if _, there := l.pending(t, key); there {
		t.Error("the swap is still there")
	}
	said(t, l, "you have new now")
	equal(t, "deleted", l.client.deleted, []string{"old"})
}

// An app that is told to never use a release again has it on record once it's replaced.
func TestNeverUsesAReplacedCopyAgain(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
	l.sends("new", 1, []int{0}, "new/new.mkv")
	key := l.swapTo(t, partOf("new", 0))
	if err := l.editSwap(t.Context(), key, func(r *store.Replacing) bool { r.Never = true; return true }); err != nil {
		t.Fatal(err)
	}
	l.goOn(10 * time.Minute)
	names, err := l.store.SwappedOut(t.Context(), key)
	if err != nil || !slices.Contains(names, "Old old") {
		t.Errorf("won't use %v again, %v", names, err)
	}
}

// Two episodes of one old file go together, or not at all.
func TestKeepsAFileOfTwoEpisodesWhenOneFails(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
	l.named(101, 102)
	for _, e := range l.episodes {
		e["episodeFileId"] = 102 // both in one
	}
	l.sends("new", 1, []int{101, 102}, "new/101.mkv")
	l.swapTo(t, partOf("new", 101, 102))
	l.goOn(time.Hour)
	stayed(t, l, 101, 102)
	said(t, l, "the other episode in the same file didn't work")
	for _, w := range l.writes {
		if w == "POST command" {
			t.Error("imported one, at the cost of the other")
		}
	}
}

func TestPutsAnEpisodeBack(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(l *living)
		want   string
	}{
		"from its download":         {func(*living) {}, "old"},
		"unless it can't be read":   {func(l *living) { l.unread = true }, ""},
		"unless that fails also":    {func(l *living) { l.onImport = nil }, ""},
		"unless nobody knows where": {func(l *living) { l.history[1]["data"] = obj{} }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLiving(t, false, true, map[int]string{101: "old"})
			l.named(101)
			l.sends("new", 1, []int{101}, "new/101.mkv")
			put := l.onImport
			if name == "unless nobody knows where" {
				c.change(l)
			}
			l.onImport = func(f obj) {
				if strings.HasPrefix(f["path"].(string), "/dl/Old") {
					put(f)
					return
				}
				l.episodes[0]["hasFile"], l.episodes[0]["episodeFileId"] = false, 0
				l.past("episodeFileDeleted", "x", "", 101, "")
				c.change(l)
			}
			l.swapTo(t, partOf("new", 101))
			l.goOn(3 * time.Hour)
			if got := l.from(t, 101); got != c.want {
				t.Fatalf("it's from %q, not %q: %q", got, c.want, l.told(t))
			}
			if c.want != "" {
				stayed(t, l, 101)
				return
			}
			said(t, l, "there is no copy of it any more, so it's looked for again")
			if asks, err := l.store.Asks(t.Context(), l.key(t.Context(), kindShow, 1)); err != nil || asks[101].IsZero() {
				t.Errorf("it isn't asked for again: %v, %v", asks, err)
			}
			if l.client.more["old"] == nil {
				t.Error("the old download went, with no copy left")
			}
		})
	}
}

// An app that takes its time isn't asked twice, nor waited for without end.
func TestWaitsForASlowImport(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
	l.sends("new", 1, []int{0}, "new/new.mkv")
	l.busy = true
	put := l.onImport
	var late obj
	l.onImport = func(f obj) { late = f }
	key := l.swapTo(t, partOf("new", 0))
	l.goOn(time.Hour)
	if n := len(slices.DeleteFunc(slices.Clone(l.writes), func(w string) bool { return w != "POST command" })); n != 1 {
		t.Errorf("asked %d times", n)
	}
	kept := l.client.more["old"] != nil
	put(late)
	l.busy = false
	l.goOn(10 * time.Minute)
	if _, there := l.pending(t, key); there || !kept || l.from(t, 0) != "new" {
		t.Errorf("the old one stayed until then: %v; told %q", kept, l.told(t))
	}
}

// An app can import the next file by itself while this one is, and only says a moment later what that is from.
func TestWaitsForTheAppsOwnImportMeanwhile(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
	l.named(101, 102)
	l.sends("new", 1, []int{101, 102}, "new/101.mkv", "new/102.mkv")
	put := l.onImport
	var late []obj
	l.onImport = func(f obj) {
		put(f)
		if l.from(t, 102) == "old" {
			l.has(102, "New", "NEW", "/dl/new/102.mkv")
			last := len(l.history) - 1
			late, l.history = l.history[last:], slices.Clone(l.history[:last])
		}
	}
	l.sleep = func(context.Context, time.Duration) error {
		l.history, late = append(l.history, late...), nil
		return nil
	}
	key := l.swapTo(t, partOf("new", 101, 102))
	l.goOn(10 * time.Minute)
	if _, there := l.pending(t, key); there || l.from(t, 101) != "new" || l.from(t, 102) != "new" || !slices.Equal(l.client.deleted, []string{"old"}) {
		t.Errorf("deleted %v, still there: %t, told %q", l.client.deleted, there, l.told(t))
	}
	if told := fmt.Sprint(l.told(t)); strings.Contains(told, "some other way") {
		t.Errorf("told %s", told)
	}
}

func TestPicksTheFile(t *testing.T) {
	t.Parallel()
	of := func(movie, size int) torrentFile {
		f := torrentFile{video: true}
		f.Movie, f.Size = movie, int64(size)
		return f
	}
	for name, c := range map[string]struct {
		kind   string
		units  int // that the release is for
		videos []torrentFile
		want   int64 // 0 when none is
	}{
		"the biggest":                     {kindFilm, 1, []torrentFile{of(0, 1), of(0, 3), of(0, 2)}, 3},
		"but its own before all":          {kindFilm, 1, []torrentFile{of(0, 9), of(1, 2), of(2, 8)}, 2},
		"none for a film":                 {kindFilm, 1, nil, 0},
		"the only one for one episode":    {kindShow, 1, []torrentFile{of(0, 1)}, 1},
		"the only one for either of two":  {kindShow, 2, []torrentFile{of(0, 1)}, 0},
		"one of two that don't say which": {kindShow, 1, []torrentFile{of(0, 1), of(0, 2)}, 0},
	} {
		m := &mover{swap: store.Replacing{Kind: c.kind, ID: 1}}
		if f, ok := m.fileFor(store.Moving{Episode: 5}, c.videos, c.units); ok != (c.want > 0) || f.Size != c.want {
			t.Errorf("%s: %+v, %v", name, f.File, ok)
		}
	}
}

func TestLooksForAForgottenRelease(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		found []obj
		want  string
		say   string
	}{
		"there still": {[]obj{release("other", 5), with(release("new", 9), obj{"infoHash": "new"})}, "new", "you have new now"},
		"not there":   {[]obj{release("other", 5)}, "old", "your indexers don't have it any more"},
		"elsewhere":   {[]obj{with(release("new", 9), obj{"indexerId": 4})}, "old", "your indexers don't have it any more"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, film := range []bool{true, false} {
				id := 101
				if film {
					id = 0
				}
				l := newLiving(t, film, true, map[int]string{id: "old"})
				if film {
					l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
				}
				l.named(101)
				l.single = map[string][]obj{"movie": c.found, "101": c.found}
				l.sends("new", 1, []int{id}, map[bool]string{true: "new/new.mkv", false: "new/101.mkv"}[film])
				part := partOf("new", id)
				if part.Episode = id; !film {
					part.Season = 1
				}
				l.swapTo(t, part)
				w := &wrong{how: unheard, at: 1, only: "POST /api/v3/release"}
				l.through(t, w)
				w.on = true
				l.goOn(10 * time.Minute)
				if got := l.from(t, id); got != c.want {
					t.Errorf("%d is from %q", id, got)
				}
				said(t, l, c.say)
				if len(l.searches) != 1 {
					t.Errorf("searched %v", l.searches)
				}
			}
		})
	}
}

// An indexer that doesn't say the hash leaves the app to tell which download it is.
func TestFindsADownloadWithoutItsHash(t *testing.T) {
	t.Parallel()
	part := partOf("new", 0)
	part.Release.Hash = ""
	t.Run("once it's on record", func(t *testing.T) {
		l := newLiving(t, true, true, map[int]string{0: "old"})
		l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
		l.sends("new", 1, []int{0}, "new/new.mkv")
		l.swapTo(t, part)
		l.goOn(10 * time.Minute)
		if l.from(t, 0) != "new" || len(l.grabs) != 1 {
			t.Errorf("grabbed %v, told %q", l.grabs, l.told(t))
		}
	})
	t.Run("never on record", func(t *testing.T) {
		l := newLiving(t, true, true, map[int]string{0: "old"})
		l.swapTo(t, part)
		l.goOn(3 * time.Hour)
		if len(l.grabs) != grabTries {
			t.Errorf("grabbed %v", l.grabs)
		}
		said(t, l, "it could not be sent to your client")
		stayed(t, l, 0)
	})
}

func TestGivesUpOnARefusedGrab(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.refuse = map[string]bool{"new": true}
	l.swapTo(t, partOf("new", 0))
	l.goOn(3 * time.Hour)
	if len(l.grabs) != grabTries {
		t.Errorf("grabbed %v", l.grabs)
	}
	said(t, l, "it could not be sent to your client")
	stayed(t, l, 0)
}

// Stopping a swap whose download isn't known takes that along if it can be found, and nothing else.
func TestStopsASwapWithoutAHash(t *testing.T) {
	t.Parallel()
	part := partOf("new", 0)
	part.Release.Hash = ""
	for _, recorded := range []bool{true, false} {
		l := newLiving(t, true, true, map[int]string{0: "old"})
		if recorded {
			l.sends("new", 0.1, []int{0}, "new/new.mkv")
		}
		l.swapTo(t, part)
		l.Swaps(t.Context())
		if err := l.StopSwap(t.Context(), kindFilm, 1); err != nil {
			t.Fatal(err)
		}
		l.goOn(time.Minute)
		if l.from(t, 0) != "old" || l.client.more["old"] == nil {
			t.Error("the old copy went")
		}
		if len(l.queue) > 0 {
			t.Errorf("the app still has it: %v", l.queue)
		}
	}
}

// A title that isn't live is left as it is until it is again.
func TestASwapWaitsInADryRun(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
	l.sends("new", 1, []int{0}, "new/new.mkv")
	key := l.swapTo(t, partOf("new", 0))
	l.cfg.DryRun = true
	l.goOn(time.Hour)
	if len(l.grabs) > 0 || len(l.writes) > 0 || len(l.client.deleted) > 0 || l.client.calls > 0 {
		t.Errorf("grabbed %v, wrote %v, deleted %v", l.grabs, l.writes, l.client.deleted)
	}
	if _, there := l.pending(t, key); !there {
		t.Error("the swap is forgotten")
	}
	l.cfg.DryRun = false
	l.goOn(10 * time.Minute)
	if l.from(t, 0) != "new" {
		t.Errorf("file from %q", l.from(t, 0))
	}
}

// Another swap of the title mustn't lose track of what the last one had to remove.
func TestTheNextSwapRemovesWhatTheLastLeft(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.names["new"], l.names["newer"] = obj{"title": "new", "movie": obj{"id": 1}}, obj{"title": "newer", "movie": obj{"id": 1}}
	l.sends("new", 1, []int{0}, "new/new.mkv")
	l.sends("newer", 1, []int{0}, "newer/newer.mkv")
	put := l.onImport
	l.onImport = func(f obj) { put(f); l.client.down = true }
	l.swapTo(t, partOf("new", 0))
	l.goOn(10 * time.Minute)
	if len(l.client.deleted) > 0 || l.client.more["old"] == nil {
		t.Fatalf("deleted %v", l.client.deleted)
	}
	l.onImport, l.client.down = put, false
	l.swapTo(t, partOf("newer", 0))
	l.goOn(10 * time.Minute)
	slices.Sort(l.client.deleted)
	if want := []string{"new", "old"}; !slices.Equal(l.client.deleted, want) || l.from(t, 0) != "newer" {
		t.Errorf("deleted %v; it's from %q", l.client.deleted, l.from(t, 0))
	}
}

// A torrent that something starts to use isn't looked at until that's done.
func TestDoesntDeleteWhileSomethingIsGrabbed(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: ""})
	if err := l.noteTorrent(t.Context(), "old", false); err != nil {
		t.Fatal(err)
	}
	l.client.more["old"] = lists(1, "old/x.mkv")
	no := func(time.Time) (bool, error) { return false, nil }
	old := leftover{kind: kindFilm, title: "M", hash: "old", name: "old"}
	l.useLock.Lock()
	done, err := l.dropUnused(t.Context(), old, no)
	l.useLock.Unlock()
	if done || err != nil || len(l.client.deleted) > 0 {
		t.Errorf("done %v, error %v, deleted %v", done, err, l.client.deleted)
	}
	if done, err = l.dropUnused(t.Context(), old, no); !done || err != nil || len(l.client.deleted) != 1 {
		t.Errorf("done %v, error %v, deleted %v", done, err, l.client.deleted)
	}
}
