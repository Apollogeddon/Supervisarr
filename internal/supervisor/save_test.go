package supervisor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

const savedIn = "/saved"

// newStreamed returns a disked with a title that is streamed, and good enough to keep.
func newStreamed(t *testing.T, film bool, episodes map[int]string, change func(*config.Config)) *disked {
	t.Helper()
	d := newDisked(t, film, false, episodes, func(c *config.Config) {
		c.Torrent.SaveFolder = savedIn + "/"
		c.Radarr.KeepProfile, c.Sonarr.KeepProfile = "default", "default"
		if change != nil {
			change(c)
		}
	})
	d.titles[0]["tags"], d.titles[0]["monitored"], d.titles[0]["path"] = []int{7}, false, streamIn+"Signal Hill"
	d.about, d.size = obj{"quality": obj{"quality": obj{"id": 3, "name": "WEBDL-1080p"}}, "customFormats": []obj{{"id": 5}, {"id": 6}}, "releaseGroup": "GRP"}, 1000
	d.free = 1e12
	disk := map[string]onFile{keptIn + "Another/x.mkv": {}}
	for p, f := range d.disk {
		disk[strings.Replace(p, keptIn, streamIn, 1)] = f
	}
	d.disk = disk
	d.scan()
	d.client.infos = map[string]obj{}
	ids := []int{}
	for _, id := range slices.Sorted(maps.Keys(episodes)) {
		if ids = append(ids, id); episodes[id] == "" {
			continue
		}
		hash := episodes[id]
		if d.client.infos[hash] == nil {
			d.client.infos[hash], d.client.more[hash] = obj{"state": "stalledUP", "save_path": "/cloud", "content_path": "/cloud/Old " + hash, "progress": 1, "size": 1000}, nil
		}
		d.has(hash, id, 1)
	}
	d.named(ids...)
	return d
}

// has gives a torrent the file of an episode.
func (d *disked) has(hash string, id, priority int) {
	files := d.client.more[hash]
	d.client.more[hash] = append(files, with(file(len(files), fmt.Sprintf("Old %s/%d.mkv", hash, id), 1), obj{"size": 1000, "priority": priority}))
}

// saved has the client be done with all that it was told to save.
func (d *disked) saved() {
	for hash, i := range d.client.infos {
		if i["state"] == "moving" {
			with(i, obj{"state": "uploading", "save_path": i["to"], "content_path": path.Join(fmt.Sprint(i["to"]), "Old "+hash), "progress": 1})
		}
	}
}

func (d *disked) keepIt(t *testing.T) {
	t.Helper()
	if err := d.Keep(t.Context(), d.kind(), 1); err != nil {
		t.Fatal(err)
	}
}

func (d *disked) passes(t *testing.T, n int) {
	t.Helper()
	for range n {
		d.pass(t)
		d.clock = d.clock.Add(5 * time.Minute)
	}
}

func (d *disked) savingOf(t *testing.T) *Saving {
	t.Helper()
	s, err := d.savingState(t.Context(), d.kind(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (d *disked) searched() (out []string) {
	for _, b := range d.bodies {
		if name := fmt.Sprint(b["name"]); strings.HasSuffix(name, "Search") {
			out = append(out, strings.TrimSpace(strings.ReplaceAll(fmt.Sprint(name, b["seasonNumber"], b["episodeIds"]), "<nil>", "")))
		}
	}
	return out
}

// isDone checks that nothing is left to do of it.
func (d *disked) isDone(t *testing.T, name string) {
	t.Helper()
	keeps, err := d.store.Keeps(t.Context())
	savings, err2 := d.store.Savings(t.Context())
	if err := errors.Join(err, err2); err != nil || len(keeps) != 0 || len(savings) != 0 {
		t.Errorf("%s: left %v and %v, error %v", name, keeps, savings, err)
	}
	if d.folder() != keptIn+"Signal Hill" && d.folder() != "/films/Signal Hill" && d.folder() != "/series/Signal Hill" || fmt.Sprint(d.titles[0]["tags"]) != "[]" {
		t.Errorf("%s: isn't kept: %v", name, d.titles[0])
	}
	if len(d.client.deleted) != 0 {
		t.Errorf("%s: deleted %v", name, d.client.deleted)
	}
}

func TestKeepsTheCopyThatIsStreamed(t *testing.T) {
	t.Parallel()
	for _, film := range []bool{true, false} {
		name := fmt.Sprintf("film %t", film)
		had, want := map[int]string{0: "old"}, "/films/Signal Hill/0.mkv=old /streams/Signal Hill/0.mkv=old"
		places := []string{"old /saved"}
		if !film {
			had = map[int]string{101: "old", 102: "old", 201: "other"}
			want = "/series/Signal Hill/101.mkv=old /series/Signal Hill/102.mkv=old /series/Signal Hill/201.mkv=other " +
				"/streams/Signal Hill/101.mkv=old /streams/Signal Hill/102.mkv=old /streams/Signal Hill/201.mkv=other"
			places = append(places, "other /saved")
		}
		d := newStreamed(t, film, had, nil)
		before := d.holds()
		d.keepIt(t)
		d.passes(t, 2)
		if s := d.savingOf(t); s == nil || s.Adding || !s.Known || s.Percent != 75 && s.Percent != 25 || d.holds() != before || d.folder() != streamIn+"Signal Hill" {
			t.Errorf("%s: meanwhile it's at %+v, in %s with %s", name, s, d.folder(), d.holds())
		}
		if used, err := d.inUse(t.Context(), "old"); err != nil || !used {
			t.Errorf("%s: its torrent may be deleted: %v", name, err)
		}
		slices.Sort(d.client.places)
		equal(t, name+" saved", d.client.places, places)
		d.saved()
		d.passes(t, 2)
		if d.holds() != want {
			t.Errorf("%s: has %s: %q", name, d.holds(), d.told(t))
		}
		d.isDone(t, name)
		if got := d.searched(); len(got) != 0 || len(d.grabs) != 0 {
			t.Errorf("%s: looked for another: %v, %v", name, got, d.grabs)
		}
		if film && d.titles[0]["monitored"] != true {
			t.Errorf("%s: it isn't monitored", name)
		}
		writes := len(d.writes)
		d.passes(t, 2)
		if len(d.writes) != writes || len(d.client.places) != len(places) {
			t.Errorf("%s: went on: %v, %v", name, d.writes[writes:], d.client.places)
		}
	}
}

// A client whose own folder is the one to save in has nothing to move, and its app took the stream from there.
func TestImportsAStreamFromTheFolderForSaving(t *testing.T) {
	t.Parallel()
	for _, film := range []bool{true, false} {
		for _, restart := range []bool{false, true} {
			name := fmt.Sprintf("film %t, restart %t", film, restart)
			had, want := map[int]string{0: "old"}, "/films/Signal Hill/0.mkv=old /streams/Signal Hill/0.mkv=old"
			if !film {
				had = map[int]string{101: "old", 102: "old"}
				want = "/series/Signal Hill/101.mkv=old /series/Signal Hill/102.mkv=old /streams/Signal Hill/101.mkv=old /streams/Signal Hill/102.mkv=old"
			}
			d := newStreamed(t, film, had, nil)
			with(d.client.infos["old"], obj{"save_path": savedIn, "content_path": savedIn + "/Old old"})
			d.history = nil
			for id := range had {
				d.past("downloadFolderImported", "Old old", "old", id, fmt.Sprintf("%s/Old old/%d.mkv", savedIn, id))
			}
			imports, take := 0, d.onImport
			d.onImport = func(f obj) {
				if imports++; restart && imports == 1 {
					return // it was stopped halfway
				}
				take(f)
			}
			d.keepIt(t)
			for range 6 {
				d.passes(t, 1)
				if restart {
					d.restarts()
				}
				if keeps, _ := d.store.Keeps(t.Context()); len(keeps) == 0 && d.holds() != want {
					t.Fatalf("%s: called kept with %s", name, d.holds())
				}
			}
			if imports == 0 || d.holds() != want || len(d.client.places) != 0 {
				t.Errorf("%s: asked for %d imports, has %s, moved %v: %q", name, imports, d.holds(), d.client.places, d.told(t))
			}
			d.isDone(t, name)
		}
	}
}

// What wasn't streamed is downloaded, and what the user deleted isn't.
func TestKeepsAShowThatIsPartlyStreamed(t *testing.T) {
	t.Parallel()
	d := newStreamed(t, false, map[int]string{101: "old", 102: "old", 103: "", 104: "", 105: "", 201: "", 202: ""}, nil)
	d.has("old", 103, 1)
	d.has("old", 104, 0)
	d.has("old", 105, 0)
	d.past("downloadFolderImported", "Old old", "old", 103, "/dl/old/103.mkv") // and since deleted
	d.past("downloadFolderImported", "Old old", "old", 201, "/dl/old/201.mkv")
	d.episodes[4]["airDateUtc"] = "2999-01-01T00:00:00Z"
	d.keepIt(t)
	d.passes(t, 1)
	for i, want := range []int{1, 1, 0, 1, 0} {
		if got := d.client.more["old"][i]["priority"]; got != want {
			t.Errorf("the file of episode %d has priority %v", i+1, got)
		}
	}
	d.saved()
	d.passes(t, 2)
	want := "/series/Signal Hill/101.mkv=old /series/Signal Hill/102.mkv=old /series/Signal Hill/104.mkv=old /streams/Signal Hill/101.mkv=old /streams/Signal Hill/102.mkv=old"
	if d.holds() != want {
		t.Errorf("has %s: %q", d.holds(), d.told(t))
	}
	d.isDone(t, "partly")
	if got := d.orders(); got != "monitored true [101 102 104 105 202]; monitored false [103 201]; EpisodeSearch [202]" {
		t.Errorf("Sonarr was told: %s", got)
	}
}

// Whenever the copy can't be kept, another is downloaded as without all this, and the page says why.
func TestDownloadsWhatCantBeSaved(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		set   func(*disked)
		later func(*disked)
		why   string
		back  bool
	}{
		"score too low":      {set: func(d *disked) { d.about["customFormats"] = []obj{{"id": 5}} }, why: whyNotGood},
		"quality not taken":  {set: func(d *disked) { d.about["quality"] = obj{"quality": obj{"id": 1}} }, why: whyNotGood},
		"torrent is gone":    {set: func(d *disked) { delete(d.client.more, "old") }, why: whyNoTorrent},
		"not allowed":        {set: func(d *disked) { d.client.refuse = http.StatusForbidden }, why: whyCantSave},
		"no such folder":     {set: func(d *disked) { d.client.refuse = http.StatusConflict }, why: whyCantSave},
		"doesn't know how":   {set: func(d *disked) { d.client.refuse = http.StatusNotFound }, why: whyCantSave},
		"fails":              {later: func(d *disked) { d.client.infos["old"]["state"] = "error" }, why: whySaveFailed, back: true},
		"stalls":             {later: func(*disked) {}, why: whySaveSlow, back: true},
		"app can't see it":   {later: func(d *disked) { d.saved(); d.unread = true }, why: "Radarr can't use the saved copy. Downloading it again.", back: true},
		"app turns it down":  {later: func(d *disked) { d.saved(); d.against = []obj{{"reason": "Sample"}} }, why: "Radarr can't use the saved copy. Downloading it again.", back: true},
		"torrent goes later": {later: func(d *disked) { delete(d.client.more, "old") }, why: whyNoTorrent, back: true},
	} {
		d := newStreamed(t, true, map[int]string{0: "old"}, nil)
		if tt.set != nil {
			tt.set(d)
			d.scan()
		}
		d.keepIt(t)
		d.passes(t, 1)
		if tt.later != nil {
			for range 4 {
				tt.later(d)
				d.passes(t, 1)
			}
			d.clock = d.clock.Add(7 * time.Hour)
		}
		d.passes(t, 4)
		if s := d.savingOf(t); s == nil || s.Why != tt.why {
			t.Errorf("%s: says %+v: %q", name, s, d.told(t))
		}
		d.clock = d.clock.Add(time.Hour)
		d.passes(t, 2)
		if keeps, err := d.store.Keeps(t.Context()); err != nil || len(keeps) != 0 || !slices.Equal(d.searched(), []string{"MoviesSearch"}) || d.folder() != "/films/Signal Hill" {
			t.Errorf("%s: left %v, looked for %v, in %s", name, keeps, d.searched(), d.folder())
		}
		if got := len(d.client.places) > 0 && d.client.places[len(d.client.places)-1] == "old /cloud"; got != tt.back {
			t.Errorf("%s: put back is %t: %v", name, got, d.client.places)
		}
		if d.holds() != "/streams/Signal Hill/0.mkv=old" || len(d.client.deleted) != 0 {
			t.Errorf("%s: has %s, deleted %v", name, d.holds(), d.client.deleted)
		}
	}
}

func TestStaysAStreamWithoutRoom(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before, later int64
		back          bool
	}{
		"from the start": {before: 500},
		"next to none":   {before: saveSpare},
		"filled since":   {before: 1e12, later: 500, back: true},
	} {
		d := newStreamed(t, true, map[int]string{0: "old"}, nil)
		d.free = tt.before
		d.keepIt(t)
		d.passes(t, 1)
		if tt.back {
			d.free = tt.later
			for range 4 {
				if d.client.infos["old"]["state"] == "moving" {
					with(d.client.infos["old"], obj{"state": "error", "progress": 0})
				}
				d.passes(t, 1)
			}
		}
		d.passes(t, 3)
		keeps, err := d.store.Keeps(t.Context())
		if s := d.savingOf(t); err != nil || s == nil || s.Why != whyNoRoom || !s.Stopped || len(keeps) != 0 {
			t.Errorf("%s: says %+v, left %v: %q", name, s, keeps, d.told(t))
		}
		if len(d.searched()) != 0 || len(d.grabs) != 0 || d.folder() != streamIn+"Signal Hill" || fmt.Sprint(d.titles[0]["tags"]) != "[7]" {
			t.Errorf("%s: looked for %v, in %s with %v", name, d.searched(), d.folder(), d.titles[0]["tags"])
		}
		if got := len(d.client.places) > 0 && d.client.places[len(d.client.places)-1] == "old /cloud"; got != tt.back {
			t.Errorf("%s: put back is %t: %v", name, got, d.client.places)
		}
		// asked for again once there is room
		d.free, d.clock = 1e12, d.clock.Add(time.Minute)
		d.client.infos["old"]["state"] = "stalledUP"
		d.keepIt(t)
		d.passes(t, 1)
		d.saved()
		d.passes(t, 2)
		d.isDone(t, name)
	}
}

// What the user deleted of a show stays that way however it's kept.
func TestDownloadsAllButWhatWasDeleted(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		folder  string
		deleted []int
		want    string
	}{
		"not good enough": {savedIn, []int{103, 201}, "monitored true [101 102 202]; monitored false [103 201]; SeasonSearch 1; EpisodeSearch [202]"},
		"not set":         {"", []int{103, 201}, "monitored true [101 102 202]; monitored false [103 201]; SeasonSearch 1; EpisodeSearch [202]"},
		"nothing deleted": {"", nil, "SeriesSearch "},
	} {
		d := newStreamed(t, false, map[int]string{101: "old", 102: "old", 103: "", 201: "", 202: ""}, func(c *config.Config) { c.Torrent.SaveFolder = tt.folder })
		d.about["quality"] = obj{"quality": obj{"id": 1}}
		for _, id := range tt.deleted {
			d.past("downloadFolderImported", "Old old", "old", id, fmt.Sprintf("/dl/old/%d.mkv", id))
		}
		d.scan()
		d.keepIt(t)
		d.passes(t, 1)
		d.clock = d.clock.Add(time.Hour)
		d.passes(t, 3)
		if got := d.orders(); got != tt.want {
			t.Errorf("%s: Sonarr was told: %s", name, got)
		}
		if keeps, err := d.store.Keeps(t.Context()); err != nil || len(keeps) != 0 {
			t.Errorf("%s: left %v, error %v", name, keeps, err)
		}
	}
}

func TestStopsSavingACopy(t *testing.T) {
	t.Parallel()
	d := newStreamed(t, true, map[int]string{0: "old"}, nil)
	before := d.holds()
	d.keepIt(t)
	d.passes(t, 1)
	d.turnOff(t)
	d.passes(t, 2)
	equal(t, "places", d.client.places, []string{"old /saved", "old /cloud"})
	if s := d.savingOf(t); s != nil || d.holds() != before || d.folder() != streamIn+"Signal Hill" || len(d.searched()) != 0 {
		t.Errorf("at %+v, in %s with %s", s, d.folder(), d.holds())
	}
	// And it can be kept after all.
	d.saved()
	d.keepIt(t)
	d.passes(t, 1)
	d.saved()
	d.busy = true
	d.passes(t, 1)
	if s := d.savingOf(t); s == nil || !s.Adding {
		t.Errorf("at %+v", s)
	}
	if err := d.KeepOff(t.Context(), kindFilm, 1); !errors.Is(err, ErrStillComing) {
		t.Errorf("stopped too late: %v", err)
	}
	d.busy = false
	d.passes(t, 1)
	d.isDone(t, "kept after all")
}

// Being kept is what counts for a title that is off the watchlist meanwhile, and nothing else of it is removed.
func TestSavesATitleThatLeftTheWatchlist(t *testing.T) {
	t.Parallel()
	d := newStreamed(t, true, map[int]string{0: "old"}, nil)
	d.plex = plex.New(servePlex(t, "m9"), "token")
	d.keepIt(t)
	d.passes(t, 3)
	d.saved()
	d.passes(t, 2)
	d.isDone(t, "off the watchlist")
	if !strings.Contains(d.holds(), "/films/Signal Hill/0.mkv=old") {
		t.Errorf("has %s", d.holds())
	}
}

func TestForgetsWhatIsSavedOfARemovedTitle(t *testing.T) {
	t.Parallel()
	d := newStreamed(t, true, map[int]string{0: "old"}, nil)
	d.mayErase = true
	if err := d.store.SetSearched(t.Context(), newKey("old"), testNow.Add(-300*time.Hour)); err != nil {
		t.Fatal(err)
	}
	d.keepIt(t)
	d.passes(t, 1)
	if err := d.Remove(t.Context(), kindFilm, 1); err != nil && !errors.Is(err, ErrRemovingLater) {
		t.Fatal(err)
	}
	d.passes(t, 3)
	if savings, err := d.store.Savings(t.Context()); err != nil || len(savings) != 0 || !slices.Equal(d.client.deleted, []string{"old"}) {
		t.Errorf("left %v, deleted %v, error %v", savings, d.client.deleted, err)
	}
}

func TestSavesNothingInADryRun(t *testing.T) {
	t.Parallel()
	d := newStreamed(t, true, map[int]string{0: "old"}, func(c *config.Config) { c.DryRun = true })
	d.keepIt(t)
	d.passes(t, 2)
	if savings, err := d.store.Savings(t.Context()); err != nil || len(savings) != 0 || len(d.client.places) != 0 || len(d.writes) != 0 {
		t.Errorf("saved %v, %v, wrote %v, error %v", savings, d.client.places, d.writes, err)
	}
}

func TestGoesOnSavingAfterARestart(t *testing.T) {
	t.Parallel()
	const want = "/series/Signal Hill/101.mkv=old /series/Signal Hill/102.mkv=old /streams/Signal Hill/101.mkv=old /streams/Signal Hill/102.mkv=old"
	for _, done := range []bool{false, true} {
		for stop := 1; ; stop++ {
			name := fmt.Sprintf("stopped at %d, done %t", stop, done)
			d := newStreamed(t, false, map[int]string{101: "old", 102: "old"}, nil)
			ctx, cancel := context.WithCancel(t.Context())
			writes := 0
			d.flaky = func() (before, after bool) {
				if writes++; writes < stop {
					return false, false
				}
				cancel()
				return writes != stop || !done, writes == stop && done
			}
			d.keepIt(t)
			for range 5 {
				_ = d.Pass(ctx)
				d.saved()
				d.writing.Lock() // a write that was given up on may still be going
				d.clock = d.clock.Add(5 * time.Minute)
				d.writing.Unlock()
			}
			over := ctx.Err() == nil
			cancel()
			d.writing.Lock()
			d.flaky, d.read = nil, map[string]readFiles{}
			d.writing.Unlock()
			d.passes(t, 4)
			if d.holds() != want || len(d.searched()) != 0 {
				t.Errorf("%s: has %s, looked for %v: %q", name, d.holds(), d.searched(), d.told(t))
			}
			d.isDone(t, name)
			if over {
				if stop < 5 {
					t.Errorf("only %d writes", stop)
				}
				break
			}
		}
	}
}

func TestSavesWhatIsStreamedMeanwhile(t *testing.T) {
	t.Parallel()
	d := newStreamed(t, false, map[int]string{101: "old", 102: ""}, nil)
	d.keepIt(t)
	d.passes(t, 1)
	d.past("downloadFolderImported", "Old late", "late", 102, "/dl/late/102.mkv")
	d.disk[streamIn+"Signal Hill/102.mkv"] = onFile{[]int{102}, "late", 1000}
	d.scan()
	d.client.infos["late"] = obj{"state": "stalledUP", "save_path": "/cloud", "content_path": "/cloud/Old late", "progress": 1, "size": 1000}
	d.has("late", 102, 1)
	d.saved()
	d.passes(t, 1)
	if s := d.savingOf(t); s == nil || s.Adding || d.folder() != streamIn+"Signal Hill" {
		t.Errorf("at %+v, in %s", s, d.folder())
	}
	d.passes(t, 1)
	d.saved()
	d.passes(t, 2)
	equal(t, "places", d.client.places, []string{"old /saved", "late /saved"})
	if want := "/series/Signal Hill/101.mkv=old /series/Signal Hill/102.mkv=late"; !strings.HasPrefix(d.holds(), want) {
		t.Errorf("has %s", d.holds())
	}
	d.isDone(t, "meanwhile")
}

// The title has moved by then, so there is no going back, and nothing is deleted that isn't in its place.
func TestDownloadsWhatIsNeverImported(t *testing.T) {
	t.Parallel()
	for _, film := range []bool{true, false} {
		had, want := map[int]string{0: "old"}, []string{"MoviesSearch"}
		if !film {
			had, want = map[int]string{101: "old", 102: "old"}, []string{"SeasonSearch1"}
		}
		d := newStreamed(t, film, had, nil)
		before := d.holds()
		d.onImport = nil
		d.keepIt(t)
		d.passes(t, 1)
		d.saved()
		d.passes(t, 2)
		if used, err := d.inUse(t.Context(), "old"); err != nil || !used {
			t.Errorf("film %t: its torrent may be deleted: %v", film, err)
		}
		d.passes(t, 2)
		d.clock = d.clock.Add(letGoWithin) // as Sonarr doesn't notice in an empty root folder
		d.passes(t, 2)
		imports := 0
		for _, b := range d.bodies {
			if b["name"] == "ManualImport" {
				imports++
			}
		}
		if imports != saveTries || d.holds() != before || !slices.Equal(d.searched(), want) {
			t.Errorf("film %t: %d imports, has %s, looked for %v", film, imports, d.holds(), d.searched())
		}
		d.isDone(t, fmt.Sprintf("film %t", film))
	}
}

// Two films can be from one torrent, which only one of them has saved.
func TestLeavesATorrentThatAnotherTitleNeeds(t *testing.T) {
	t.Parallel()
	d := newStreamed(t, true, map[int]string{0: "old"}, nil)
	d.keepIt(t)
	d.passes(t, 1)
	all, err := d.store.Savings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		r.ID, r.Known, r.Title = 9, 9, "Another"
		if err := errors.Join(d.store.SetSaving(t.Context(), "movie/9", r), d.store.AddKeep(t.Context(), "movie/9", store.Keep{Kind: kindFilm, ID: 9, At: d.clock})); err != nil {
			t.Fatal(err)
		}
	}
	d.turnOff(t)
	if err := d.endSavings(t.Context()); err != nil {
		t.Fatal(err)
	}
	equal(t, "places", d.client.places, []string{"old /saved"})
}

// A client that restarts lists no torrents for a while, however often that is.
func TestGoesOnSavingWhenTheClientRestarts(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		good, times int
		over        bool
	}{"now and then": {2, 5, false}, "clicked meanwhile": {0, 5, false}, "for good": {0, 50, true}} {
		d := newStreamed(t, true, map[int]string{0: "old"}, nil)
		d.keepIt(t)
		d.passes(t, 2)
		info, files, apps := d.client.infos["old"], d.client.more["old"], d.client.apps
		for range c.times {
			d.client.apps, d.client.infos, d.client.more = nil, map[string]obj{}, map[string][]obj{}
			d.pass(t)
			d.clock = d.clock.Add(20 * time.Second)
			if c.good > 0 {
				d.client.apps, d.client.infos["old"], d.client.more["old"] = apps, info, files
				d.passes(t, c.good)
			}
		}
		if over := strings.Contains(d.reasons(t), "not save: "); over != c.over {
			t.Errorf("%s: gave up %t: %s", name, over, d.reasons(t))
		}
	}
}
