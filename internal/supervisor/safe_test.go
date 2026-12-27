package supervisor

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
)

// named has the app know the episodes by the names of their files.
func (l *living) named(ids ...int) {
	for _, id := range ids {
		l.names[fmt.Sprint(id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}}
	}
}

// leaves has the title go from the app, which forgets all about it. The files stay in the library.
func (l *living) leaves() { l.titles, l.queue, l.history = nil, nil, nil }

// deletes is the user deleting the file of an episode in the app, or of the film with 0.
func (l *living) deletes(id int) {
	kind := "episodeFileDeleted"
	if id == 0 {
		kind, l.titles = "movieFileDeleted", []obj{movie(1, obj{"qualityProfileId": 2})}
	}
	for _, e := range l.episodes {
		if e["id"] == id {
			e["hasFile"], e["episodeFileId"] = false, 0
		}
	}
	l.past(kind, "x", "", id, "")
}

func (l *living) stays(t *testing.T, hash string) {
	t.Helper()
	if _, there := l.client.more[hash]; !there {
		t.Errorf("%s is gone from the client", hash)
	}
}

// states are those of the episodes of a swap, in order.
func (l *living) states(t *testing.T, key string) (out []string) {
	t.Helper()
	r, _ := l.pending(t, key)
	for _, p := range r.Parts {
		for _, u := range p.Moving {
			out = append(out, u.State)
		}
	}
	return out
}

func TestKeepsTheNewCopyOfATitleThatLeaves(t *testing.T) {
	t.Parallel()
	t.Run("some episodes have moved", func(t *testing.T) {
		l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
		l.named(101, 102)
		l.sends("new", 0.5, []int{101, 102}, "new/101.mkv", "new/102.mkv")
		key := l.swapTo(t, partOf("new", 101, 102))
		l.goOn(time.Minute)
		l.client.more["new"][0]["progress"] = 1
		l.goOn(time.Minute)
		if got := l.states(t, key); !slices.Equal(got, []string{store.Moved, store.Waiting}) {
			t.Fatalf("states %q", got)
		}
		l.leaves()
		l.goOn(time.Hour)
		l.stays(t, "new")
		l.stays(t, "old")
		if _, there := l.pending(t, key); there {
			t.Error("the swap is still there")
		}
	})
	t.Run("a film was imported since the last look", func(t *testing.T) {
		l := newLiving(t, true, true, map[int]string{0: "old"})
		l.sends("new", 0.5, []int{0}, "new/new.mkv")
		l.swapTo(t, partOf("new", 0))
		l.goOn(time.Minute)
		l.arrives("new")
		l.has(0, "new", "new", "/dl/new/new.mkv")
		l.leaves()
		l.goOn(time.Hour)
		l.stays(t, "new")
	})
	t.Run("a film was being imported", func(t *testing.T) {
		l := newLiving(t, true, true, map[int]string{0: "old"})
		l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
		l.sends("new", 1, []int{0}, "new/new.mkv")
		l.onImport = func(obj) { l.leaves() }
		l.swapTo(t, partOf("new", 0))
		l.goOn(time.Hour)
		l.stays(t, "new")
		l.stays(t, "old")
	})
}

func TestKeepsAnOldPackThatMayBeInUse(t *testing.T) {
	t.Parallel()
	// The old pack waits, as the app still has it in its queue.
	waiting := func(t *testing.T) *living {
		l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
		l.named(101)
		l.queue = []obj{with(onItsWay(9, 103, "OLD", "Old old"), obj{"seriesId": 1, "trackedDownloadState": "importPending"})}
		l.sends("new", 1, []int{101}, "new/101.mkv")
		key := l.swapTo(t, partOf("new", 101))
		l.goOn(time.Minute)
		if r, there := l.pending(t, key); !there || !r.Parts[0].Ended || !slices.Equal(r.Leave, []string{"OLD"}) || l.from(t, 101) != "new" {
			t.Fatalf("pending %v: %+v", there, r)
		}
		return l
	}
	t.Run("the title left", func(t *testing.T) {
		l := waiting(t)
		l.leaves()
		l.goOn(time.Hour)
		l.stays(t, "old")
		l.stays(t, "new")
		if _, there := l.pending(t, kindShow+"/1"); there {
			t.Error("the swap is still there")
		}
	})
	t.Run("the app doesn't know where a file is from", func(t *testing.T) {
		l := waiting(t)
		// As after the show was removed and added again.
		l.history = slices.DeleteFunc(l.history, func(h obj) bool { return h["episodeId"] == 102 })
		l.queue = nil
		l.goOn(time.Hour)
		l.stays(t, "old")
	})
	t.Run("the app is importing from it", func(t *testing.T) {
		l := newLiving(t, false, true, map[int]string{101: "old", 102: "old", 103: ""})
		l.named(101, 102, 103)
		l.client.more["old"] = lists(1, "old/101.mkv", "old/102.mkv", "old/103.mkv")
		if err := l.store.KeepPack(t.Context(), kindShow+"/1", store.Pack{Hash: "old", Name: "Old old", Path: "/dl/old"}); err != nil {
			t.Fatal(err)
		}
		l.sends("new", 0.5, []int{101, 102}, "new/101.mkv", "new/102.mkv")
		l.swapTo(t, partOf("new", 101, 102))
		put := l.onImport
		var slow obj
		l.onImport = func(f obj) {
			if f["downloadId"] == "old" {
				slow = f // the app takes a while
				return
			}
			put(f)
		}
		l.pass(t)
		l.arrives("new")
		l.goOn(time.Minute)
		if slow == nil || l.from(t, 102) != "new" {
			t.Fatalf("imported %v, 102 from %q", slow, l.from(t, 102))
		}
		l.stays(t, "old")
		put(slow)
		l.goOn(3 * time.Hour)
		if l.from(t, 103) != "old" {
			t.Errorf("103 from %q", l.from(t, 103))
		}
		l.stays(t, "old")
	})
}

// Without a torrent client nothing tells whether something plays from a download.
func TestRemovesNothingWithoutATorrentClient(t *testing.T) {
	t.Parallel()
	kept := func(t *testing.T, l *living) {
		t.Helper()
		cleared := false
		for _, w := range l.writes {
			if strings.HasPrefix(w, "DELETE queue") {
				cleared = true
				if !strings.Contains(w, "removeFromClient=false") {
					t.Errorf("wrote %s", w)
				}
			}
		}
		if !cleared {
			t.Errorf("wrote %v", l.writes)
		}
	}
	t.Run("the new copy", func(t *testing.T) {
		l := newLiving(t, true, false, map[int]string{0: "old"})
		l.sends("new", 0.5, []int{0}, "new/new.mkv")
		l.swapTo(t, partOf("new", 0))
		l.goOn(time.Minute)
		if err := l.StopSwap(t.Context(), kindFilm, 1); err != nil {
			t.Fatal(err)
		}
		kept(t, l)
	})
	t.Run("the old copy on its way", func(t *testing.T) {
		l := newLiving(t, false, false, map[int]string{101: ""})
		l.sends("slow", 0.1, []int{101}, "slow/101.mkv")
		l.onGrab("slow")
		l.sends("new", 0.5, []int{101}, "new/101.mkv")
		l.swapTo(t, partOf("new", 101))
		l.goOn(time.Minute)
		kept(t, l)
	})
	t.Run("a download of the user's", func(t *testing.T) {
		l := newLiving(t, false, false, map[int]string{101: ""})
		l.sends("slow", 0.1, []int{101}, "slow/101.mkv")
		l.onGrab("slow")
		l.dropDownload(t, 101)
		kept(t, l)
	})
}

// One that supervisarr didn't add may have been there before, for a title that has left.
func TestKeepsATorrentThatItKnowsNothingAbout(t *testing.T) {
	t.Parallel()
	for done, stays := range map[float64]bool{0.4: false, 1: true} {
		l := newLiving(t, false, true, map[int]string{101: "", 102: ""})
		l.sends("theirs", 0.4, []int{101}, "theirs/101.mkv", "theirs/102.mkv")
		l.onGrab("theirs")
		l.client.more["theirs"][1]["progress"] = done
		l.dropDownload(t, 101)
		if _, there := l.client.more["theirs"]; there != stays || len(l.queue) != 0 {
			t.Errorf("at %v it is there %v, queue %v", done, there, l.queue)
		}
	}
}

// sharing is a show with two episodes in one file, for which the user chose a copy each.
func sharing(t *testing.T) (*living, string) {
	l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
	l.episodes[1]["episodeFileId"] = l.episodes[0]["episodeFileId"]
	l.named(101, 102)
	l.sends("a", 1, []int{101}, "a/101.mkv")
	l.sends("b", 1, []int{102}, "b/102.mkv")
	key := l.swapTo(t, partOf("a", 101), partOf("b", 102))
	put := l.onImport
	l.onImport = func(f obj) {
		if f["downloadId"] == "b" { // which is done first, as the other had to wait for it
			l.past("episodeFileDeleted", "x", "", 101, "")
			l.past("episodeFileDeleted", "x", "", 102, "")
			put(f)
		}
	}
	return l, key
}

func TestFindsAnEpisodeWhoseFileWentWithAnother(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(*testing.T, *living){
		"stopped": func(t *testing.T, l *living) {
			if err := l.StopSwap(t.Context(), kindShow, 1); err != nil {
				t.Fatal(err)
			}
		},
		"turned down": func(_ *testing.T, l *living) { l.against = []obj{{"reason": "Sample"}} },
	} {
		t.Run(name, func(t *testing.T) {
			l, key := sharing(t)
			for range 9 {
				if l.from(t, 102) != "b" {
					l.Swaps(t.Context())
				}
			}
			if l.from(t, 101) != "" || l.from(t, 102) != "b" {
				t.Fatalf("from %q and %q", l.from(t, 101), l.from(t, 102))
			}
			// It isn't the user who deleted it.
			if had, err := l.had(t.Context(), 1); err != nil || had[101] {
				t.Errorf("taken for deleted: %v, %v", had, err)
			}
			stop(t, l)
			l.goOn(10 * time.Minute)
			if r, there := l.pending(t, key); there && r.Parts[0].Moving[0].State != store.Lost {
				t.Errorf("left %+v", r.Parts[0])
			}
			l.against = nil
			l.season = []obj{pack("other", 50, 101, 102)}
			l.goOn(2 * time.Minute)
			l.pass(t)
			if !slices.Contains(l.grabs, "other") {
				t.Errorf("grabbed %v", l.grabs)
			}
		})
	}
}

func TestLooksAgainBeforeEachImport(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		meanwhile func(*living)
		from      string
	}{
		"the user deleted it":  {func(l *living) { l.deletes(102) }, ""},
		"the app got a better": {func(l *living) { l.has(102, "Better", "better", "/dl/better/102.mkv") }, "better"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLiving(t, false, true, map[int]string{101: "old", 102: "old", 103: "old"})
			l.named(101, 102, 103)
			l.sends("new", 1, []int{101, 102, 103}, "new/101.mkv", "new/102.mkv", "new/103.mkv")
			put := l.onImport
			l.onImport = func(f obj) {
				if put(f); strings.HasSuffix(fmt.Sprint(f["path"]), "101.mkv") {
					tc.meanwhile(l)
				}
			}
			l.swapTo(t, partOf("new", 101, 102, 103))
			l.goOn(10 * time.Minute)
			if got := []string{l.from(t, 101), l.from(t, 102), l.from(t, 103)}; !slices.Equal(got, []string{"new", tc.from, "new"}) {
				t.Errorf("from %q", got)
			}
		})
	}
}

func TestADeletionByTheUserWins(t *testing.T) {
	t.Parallel()
	for _, film := range []bool{true, false} {
		id, kind := 101, kindShow
		if film {
			id, kind = 0, kindFilm
		}
		l := newLiving(t, film, true, map[int]string{id: "old"})
		l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
		l.named(101)
		l.sends("new", 1, []int{id}, map[bool]string{true: "new/new.mkv", false: "new/101.mkv"}[film])
		put := l.onImport
		l.onImport = func(f obj) {
			put(f)
			if f["downloadId"] == "new" {
				l.deletes(id)
			}
		}
		l.swapTo(t, partOf("new", id))
		l.goOn(time.Hour)
		if from := l.from(t, id); from != "" {
			t.Errorf("%s: it came back from %q", kind, from)
		}
		l.single = map[string][]obj{"movie": {release("other", 50)}, "101": {release("other", 50)}}
		l.pass(t)
		if !slices.Equal(l.grabs, []string{"new"}) {
			t.Errorf("%s: grabbed %v", kind, l.grabs)
		}
	}
}

// spoil saves a swap that can't be read.
func (l *living) spoil(t *testing.T, key, text string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(l.dir, "supervisarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), "INSERT OR REPLACE INTO replacing VALUES (?, ?)", key, text); err != nil {
		t.Fatal(err)
	}
}

func TestGoesOnPastASwapThatCantBeRead(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		text  string
		stays bool
	}{
		"of another": {`{"Kind": 5, "Parts": [{"Hash": "zz"}]}`, false},
		"of it":      {`{"Kind": 5, "Leave": ["OLD"]}`, true},
		"cut short":  {`{"Kind": "series", "Par`, true}, // so nobody knows
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLiving(t, false, true, map[int]string{101: "old"})
			l.named(101)
			l.sends("new", 1, []int{101}, "new/101.mkv")
			l.spoil(t, "series/77", tc.text)
			l.swapTo(t, partOf("new", 101))
			l.goOn(time.Minute)
			l.pass(t)
			if l.from(t, 101) != "new" {
				t.Errorf("from %q", l.from(t, 101))
			}
			l.goOn(leaveFor + time.Hour)
			if _, there := l.client.more["old"]; there != tc.stays {
				t.Errorf("the old one is there: %v", there)
			}
		})
	}
}

// A show that was removed and added again while a pack was on its way has files that Sonarr can't place.
func TestKeepsATorrentThatFilesMayBeFrom(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		added time.Time
		stays bool
	}{"from before it": {testNow.Add(-time.Hour), false}, "from after it": {testNow.Add(time.Hour), true}, "nobody knows": {time.Time{}, true}} {
		l := newLiving(t, false, true, map[int]string{101: "old", 102: ""})
		l.history = nil
		if err := l.noteTorrent(t.Context(), "slow", false); err != nil {
			t.Fatal(err)
		}
		l.sends("slow", 1, []int{102}, "slow/101.mkv", "slow/102.mkv")
		l.onGrab("slow")
		l.files = []obj{{"id": l.fileID, "dateAdded": tc.added.Format(time.RFC3339)}}
		l.dropDownload(t, 102)
		if _, there := l.client.more["slow"]; there != tc.stays {
			t.Errorf("%s: it is there %v", name, there)
		}
	}
}

func TestDropsAUsenetDownloadThatNothingCameFrom(t *testing.T) {
	t.Parallel()
	for _, imported := range []bool{false, true} {
		l := newLiving(t, false, false, map[int]string{101: "", 102: ""})
		l.sends("slow", 0.4, []int{101}, "x")
		l.onGrab("slow")
		l.queue[0]["protocol"] = "usenet"
		if imported {
			l.has(102, "slow", "SLOW", "/dl/slow/102.mkv")
		}
		l.dropDownload(t, 101)
		if len(l.writes) != 1 || strings.Contains(l.writes[0], "removeFromClient=true") == imported {
			t.Errorf("imported %v: wrote %v", imported, l.writes)
		}
	}
}

// Deleting it within the minute after its import counts as well.
func TestLeavesWhatTheUserDeletesAfterASwap(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "old"})
	l.named(101)
	l.sends("new", 1, []int{101}, "new/101.mkv")
	l.swapTo(t, partOf("new", 101))
	for range 4 {
		l.Swaps(t.Context())
	}
	if l.from(t, 101) != "new" {
		t.Fatalf("from %q", l.from(t, 101))
	}
	l.clock = l.clock.Add(20 * time.Second)
	l.deletes(101)
	l.season = []obj{pack("other", 50, 101)}
	l.clock = l.clock.Add(time.Hour)
	l.pass(t)
	if !slices.Equal(l.grabs, []string{"new"}) {
		t.Errorf("grabbed %v", l.grabs)
	}
}

// Importing one episode of an old file would take the other with it.
func TestKeepsAFileWithAnEpisodeThatIsNotPartOfTheSwap(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "", 102: ""})
	l.named(101)
	l.sends("slow", 1, []int{101, 102}, "slow/both.mkv")
	l.onGrab("slow")
	l.sends("new", 0.5, []int{101}, "new/101.mkv")
	if err := l.noteTorrent(t.Context(), "slow", true); err != nil {
		t.Fatal(err)
	}
	key := l.swapTo(t, partOf("new", 101))
	// The old one got here first, as one file.
	l.has(101, "slow", "SLOW", "/dl/slow/both.mkv")
	l.has(102, "slow", "SLOW", "/dl/slow/both.mkv")
	l.episodes[1]["episodeFileId"] = l.episodes[0]["episodeFileId"]
	l.queue = nil
	l.goOn(time.Minute)
	l.arrives("new")
	l.goOn(time.Minute)
	if got := l.states(t, key); l.from(t, 101) != "slow" || l.from(t, 102) != "slow" || !slices.Equal(got, []string{store.Kept}) {
		t.Errorf("from %q and %q, states %q", l.from(t, 101), l.from(t, 102), got)
	}
}

// The same, with both new files in one download.
func TestFindsAnEpisodeWhoseFileWentWithAnotherOfThePack(t *testing.T) {
	t.Parallel()
	for _, deleted := range []bool{false, true} { // whether the user deletes the one that came right away
		l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
		l.episodes[1]["episodeFileId"] = l.episodes[0]["episodeFileId"]
		l.named(101, 102)
		l.sends("new", 1, []int{101, 102}, "new/101.mkv", "new/102.mkv")
		put := l.onImport
		l.onImport = func(f obj) {
			l.past("episodeFileDeleted", "x", "", 101, "")
			l.past("episodeFileDeleted", "x", "", 102, "")
			put(f)
			if deleted {
				l.deletes(102)
			}
			l.against = []obj{{"reason": "Sample"}} // for the other
		}
		key := l.swapTo(t, partOf("new", 101, 102))
		l.goOn(10 * time.Minute)
		want := []string{store.Lost, map[bool]string{false: store.Moved, true: store.Gone}[deleted]}
		if got := l.states(t, key); !slices.Equal(got, want) {
			t.Errorf("deleted %v: states %q, want %q", deleted, got, want)
		}
	}
}
