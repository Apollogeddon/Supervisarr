package supervisor

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// living is a fake app that keeps its queue, files and history the way the real ones do, with the
// torrent client that goes with it.
type living struct {
	*fakeArr
	*harness
	client *fakeTorrents
	fileID int
	more   obj // of the title
}

func (l *living) past(kind, name, hash string, episode int, path string) {
	at := l.clock
	e := with(event(kind, name, strings.ToUpper(hash), episode, at.Format(time.RFC3339)), obj{"movieId": 1, "seriesId": 1, "data": obj{"droppedPath": path}})
	l.history = append(l.history, e)
}

// lists is the client's files of a torrent.
func lists(progress float64, names ...string) []obj {
	var out []obj
	for i, name := range names {
		out = append(out, file(i, name, progress))
	}
	return out
}

// newLiving returns an app whose title is film, or whose shows have those episodes, each with a file from
// the hash that it maps to.
func newLiving(t *testing.T, film bool, client bool, episodes map[int]string) *living {
	t.Helper()
	return livingWith(t, film, client, episodes, nil, func(*living, *config.Config) {})
}

// livingWith is newLiving with more about the title and the config.
func livingWith(t *testing.T, film bool, client bool, episodes map[int]string, more obj, also func(*living, *config.Config)) *living {
	t.Helper()
	l := &living{more: more, fakeArr: &fakeArr{names: map[string]obj{}}, client: &fakeTorrents{more: map[string][]obj{}}, fileID: 100}
	change := func(c *config.Config) {
		if client {
			c.Torrent.URL = l.client.serve(t)
		}
		also(l, c)
	}
	if film {
		l.titles = []obj{movie(1, with(obj{"qualityProfileId": 2}, more))}
		l.harness = newHarness(t, l.fakeArr, nil, []string{"m1"}, change)
	} else {
		l.titles = []obj{series(1, with(obj{"qualityProfileId": 2}, more))}
		l.harness = newHarness(t, nil, l.fakeArr, []string{"s1"}, change)
	}
	ids := []int{}
	for id := range episodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	l.clock = testNow.Add(-24 * time.Hour)
	for _, id := range ids {
		hash := episodes[id]
		name := "Old " + hash
		if id != 0 {
			l.episodes = append(l.episodes, obj{"id": id, "seasonNumber": id / 100, "episodeNumber": id % 100, "airDateUtc": "2020-01-01T00:00:00Z"})
		}
		if hash == "" {
			continue
		}
		l.past("grabbed", name, hash, id, "")
		l.has(id, name, hash, fmt.Sprintf("/dl/%s/%d.mkv", name, id))
		if more == nil { // its app grabs what it looks after
			if err := l.store.SetSearched(t.Context(), newKey(hash), l.clock); err != nil {
				t.Fatal(err)
			}
		}
		l.client.more[hash] = lists(1, name+"/x.mkv")
	}
	l.clock = testNow
	l.onClear = func(id string) {
		hash := ""
		for _, q := range l.queue {
			if fmt.Sprint(q["id"]) == id {
				hash = fmt.Sprint(q["downloadId"])
			}
		}
		l.queue = slices.DeleteFunc(slices.Clone(l.queue), func(q obj) bool { return q["downloadId"] == hash })
		if strings.Contains(l.writes[len(l.writes)-1], "removeFromClient=true") {
			delete(l.client.more, strings.ToLower(hash))
		}
	}
	l.onImport = func(f obj) {
		hash := fmt.Sprint(f["downloadId"])
		ids := []any{0.0}
		if !film {
			ids, _ = f["episodeIds"].([]any)
		}
		for _, id := range ids {
			n, _ := id.(float64)
			l.has(int(n), "New", hash, fmt.Sprint(f["path"]))
		}
	}
	return l
}

// has gives an episode, or the film, a new file. Others that shared the old one lose it.
func (l *living) has(id int, name, hash, path string) {
	l.fileID++
	l.past("downloadFolderImported", name, hash, id, path)
	if id == 0 {
		l.titles = []obj{movie(1, with(obj{"qualityProfileId": 2, "hasFile": true, "movieFile": obj{"id": l.fileID}}, l.more))}
		return
	}
	for _, e := range l.episodes {
		if e["id"] == id && e["hasFile"] == true {
			old := e["episodeFileId"]
			for _, other := range l.episodes {
				if other["episodeFileId"] == old {
					other["hasFile"], other["episodeFileId"] = false, 0
				}
			}
		}
	}
	for _, e := range l.episodes {
		if e["id"] == id {
			e["hasFile"], e["episodeFileId"] = true, l.fileID
		}
	}
}

// sends has a grab turn up in the queue and the client.
func (l *living) sends(hash string, progress float64, ids []int, files ...string) {
	before := l.onGrab
	l.onGrab = func(guid string) {
		if guid != hash {
			if before != nil {
				before(guid)
			}
			return
		}
		l.client.more[hash] = lists(progress, files...)
		for _, id := range ids {
			l.past("grabbed", hash, hash, id, "")
			l.queue = append(l.queue, obj{
				"id": len(l.grabs)*1000 + id, "movieId": 1, "episodeId": id, "seriesId": 1, "seasonNumber": id / 100, "downloadId": strings.ToUpper(hash), "title": hash,
				"status": "downloading", "size": 100, "sizeleft": 100 * (1 - progress), "outputPath": "/dl/" + hash, "trackedDownloadState": "downloading",
			})
		}
	}
}

// arrives finishes a download, which the app then won't import by itself.
func (l *living) arrives(hash string) {
	for _, f := range l.client.more[hash] {
		f["progress"] = 1
	}
	for _, q := range l.queue {
		if strings.EqualFold(fmt.Sprint(q["downloadId"]), hash) {
			q["status"], q["sizeleft"], q["trackedDownloadState"], q["trackedDownloadStatus"] = "completed", 0, "importPending", "warning"
		}
	}
}

func (l *living) swapTo(t *testing.T, parts ...store.Part) string {
	t.Helper()
	kind, known := kindShow, 1
	if l.radarr != nil {
		kind = kindFilm
	}
	ctx := serverWide(t.Context())
	o, err := l.copiesOf(ctx, kind, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := range parts {
		for j, u := range parts[i].Moving {
			h, ok := o.of(u.Episode)
			if !ok {
				t.Fatalf("no copy of %d", u.Episode)
			}
			parts[i].Moving[j] = h.moving()
		}
	}
	if err := l.begin(ctx, store.Replacing{Kind: kind, ID: 1, Title: o.Title, Known: known, Parts: parts, Theirs: o.theirs}); err != nil {
		t.Fatal(err)
	}
	return kind + "/1"
}

func partOf(hash string, ids ...int) store.Part {
	p := store.Part{Release: arr.Release{GUID: hash, IndexerID: 1, Title: hash, Hash: hash, FullSeason: len(ids) > 1}}
	for _, id := range ids {
		p.Moving = append(p.Moving, store.Moving{Episode: id})
	}
	return p
}

// goOn lets some time go by, with a step now and then.
// goOn looks as often as supervisarr does for ten minutes, and then every five: what is left by then only
// waits for hours to go by, and days of it at 15 seconds each took minutes.
func (l *living) goOn(d time.Duration) {
	start := l.clock
	for end := start.Add(d); l.clock.Before(end); {
		l.Swaps(context.Background())
		step := 15 * time.Second
		if l.clock.Sub(start) >= 10*time.Minute {
			step = min(5*time.Minute, end.Sub(l.clock))
		}
		l.clock = l.clock.Add(step)
	}
}

func (l *living) from(t *testing.T, id int) string {
	t.Helper()
	kind := kindShow
	if id == 0 {
		kind = kindFilm
	}
	file, from, err := l.fileOf(t.Context(), kind, 1, id)
	if err != nil {
		t.Fatal(err)
	}
	if file == 0 {
		return ""
	}
	return strings.ToLower(from.Hash)
}

func (l *living) pending(t *testing.T, key string) (store.Replacing, bool) {
	t.Helper()
	all, err := l.store.Replacing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r, ok := all[key]
	return r, ok
}

func (l *living) told(t *testing.T) (out []string) {
	t.Helper()
	d, err := l.Decisions(t.Context(), 99)
	if err != nil {
		t.Fatal(err)
	}
	for _, one := range slices.Backward(d) {
		out = append(out, one.Action+" "+one.Title+": "+one.Reason)
	}
	return out
}

func TestReplacesAFilmOnlyOnceTheNewCopyIsThere(t *testing.T) {
	t.Parallel()
	for _, client := range []bool{true, false} {
		t.Run(strconv.FormatBool(client), func(t *testing.T) {
			l := newLiving(t, true, client, map[int]string{0: "old"})
			l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
			l.sends("new", 0.5, []int{0}, "new/new.mkv")
			l.inPack = []obj{{"path": "/dl/new/new.mkv", "movie": obj{"id": 1}, "size": 5}}
			key := l.swapTo(t, partOf("new", 0))
			l.goOn(time.Hour)
			if l.from(t, 0) != "old" || len(l.grabs) != 1 {
				t.Fatalf("before it arrived: file from %q, grabbed %v", l.from(t, 0), l.grabs)
			}
			for _, w := range l.writes {
				if strings.HasPrefix(w, "DELETE") || w == "POST command" {
					t.Errorf("wrote %s", w)
				}
			}
			l.arrives("new")
			l.goOn(time.Minute)
			if l.from(t, 0) != "new" {
				t.Errorf("file from %q", l.from(t, 0))
			}
			if _, there := l.pending(t, key); there {
				t.Error("the swap is still there")
			}
			if len(l.queue) != 0 {
				t.Errorf("still in the queue: %v", l.queue)
			}
			if want := map[bool][]string{true: {"old"}}[client]; !slices.Equal(l.client.deleted, want) {
				t.Errorf("deleted %v", l.client.deleted)
			}
		})
	}
}

func TestKeepsTheOldCopyWhenTheNewOneFails(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		do  func(*living)
		say string
	}{
		"gone from the client": {func(l *living) { delete(l.client.more, "new"); l.queue = nil }, "its download is gone"},
		"no video":             {func(l *living) { l.client.more["new"] = lists(1, "new/readme.txt", "new/cover.jpg") }, "no video"},
		"a program":            {func(l *living) { l.client.more["new"] = lists(1, "new/new.mkv", "new/setup.exe") }, "program"},
		"turned down by app": {func(l *living) {
			l.arrives("new")
			l.against = []obj{{"reason": "Sample"}}
		}, "wouldn't take the new copy: Sample"},
		"unreadable":          {func(l *living) { l.arrives("new"); l.unread = true }, "can't read"},
		"import does nothing": {func(l *living) { l.arrives("new"); l.onImport = nil }, "couldn't put the new copy"},
		"stalled": {func(l *living) {
			if err := l.failSwap(context.Background(), kindFilm, 1, "NEW", "it made no progress for 6h"); err != nil {
				panic(err)
			}
		}, "no progress"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLiving(t, true, true, map[int]string{0: "old"})
			l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
			l.sends("new", 0.5, []int{0}, "new/new.mkv")
			key := l.swapTo(t, partOf("new", 0))
			l.goOn(time.Minute)
			c.do(l)
			l.goOn(4 * time.Hour)
			if l.from(t, 0) != "old" {
				t.Errorf("file from %q", l.from(t, 0))
			}
			r, there := l.pending(t, key)
			if !there || !r.Troubled() || r.Ended.IsZero() {
				t.Errorf("the page has nothing to say: %+v", r)
			}
			if told := l.told(t); !strings.Contains(told[len(told)-1], c.say) || !strings.HasPrefix(told[len(told)-1], "not swap M") {
				t.Errorf("told %q", told)
			}
			if _, there := l.client.more["new"]; there {
				t.Error("the new download is still there")
			}
			if _, there := l.client.more["old"]; !there {
				t.Error("the old download is gone")
			}
			l.goOn(tellFor)
			if _, there := l.pending(t, key); there {
				t.Error("still told about it days later")
			}
		})
	}
}

func TestPutsTheOldCopyBackWhenTheNewOneCantBeWritten(t *testing.T) {
	t.Parallel()
	for _, canRestore := range []bool{true, false} {
		l := newLiving(t, true, true, map[int]string{0: "old"})
		l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
		l.sends("new", 1, []int{0}, "new/new.mkv")
		put := l.onImport
		l.onImport = func(f obj) {
			if canRestore && f["path"] == "/dl/Old old/0.mkv" {
				put(f)
				return
			}
			l.titles = []obj{movie(1, obj{"qualityProfileId": 2})} // it deletes first
			l.past("movieFileDeleted", "x", "", 0, "")
		}
		key := l.swapTo(t, partOf("new", 0))
		l.goOn(time.Hour)
		r, _ := l.pending(t, key)
		got := r.Parts[0].Moving[0]
		if canRestore && (l.from(t, 0) != "old" || got.State != store.Kept) || !canRestore && got.State != store.Lost {
			t.Errorf("restores %v: from %q, %+v", canRestore, l.from(t, 0), got)
		}
		if canRestore {
			continue
		}
		// It's looked for again, as the user didn't delete it.
		l.single = map[string][]obj{"movie": {release("other", 50)}}
		l.goOn(time.Minute)
		l.pass(t)
		if !slices.Contains(l.grabs, "other") {
			t.Errorf("grabbed %v", l.grabs)
		}
	}
}

func TestSwapsPartsOnTheirOwn(t *testing.T) {
	t.Parallel()
	old := map[int]string{101: "one", 102: "one", 201: "one", 202: "one", 301: "three", 303: ""}
	l := newLiving(t, false, true, old)
	for _, id := range []int{101, 102, 201, 202, 301} {
		l.names[fmt.Sprint(id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}}
	}
	l.names["one"] = nil
	l.sends("a", 0.5, []int{101, 102}, "a/101.mkv", "a/102.mkv")
	l.sends("b", 0.5, []int{201, 202}, "b/201.mkv", "b/202.mkv")
	l.sends("c", 0.5, []int{301, 303}, "c/301.mkv")
	key := l.swapTo(t, partOf("a", 101, 102), partOf("b", 201, 202), partOf("c", 301))
	l.goOn(time.Minute)
	l.arrives("a")
	l.arrives("c")
	l.goOn(time.Minute)
	if got := []string{l.from(t, 101), l.from(t, 102), l.from(t, 201), l.from(t, 202), l.from(t, 301)}; !slices.Equal(got, []string{"a", "a", "one", "one", "c"}) {
		t.Fatalf("files from %v", got)
	}
	// The pack stays for as long as an episode plays from it.
	if !slices.Equal(l.client.deleted, []string{"three"}) {
		t.Errorf("deleted %v", l.client.deleted)
	}
	l.client.more["b"] = lists(1, "b/b.exe")
	l.read = map[string]readFiles{}
	l.goOn(time.Minute)
	if l.from(t, 201) != "one" || slices.Contains(l.client.deleted, "one") {
		t.Errorf("from %q, deleted %v", l.from(t, 201), l.client.deleted)
	}
	r, _ := l.pending(t, key)
	if !r.Parts[1].Ended || r.Parts[1].Moving[0].State != store.Kept || r.Parts[0].Moving[0].State != store.Moved {
		t.Errorf("parts %+v", r.Parts)
	}
}

func TestPicksUpASwapAfterARestart(t *testing.T) {
	t.Parallel()
	// It stops at each write in turn, and then goes on with what is in the database.
	for stop := range 14 {
		l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
		for _, id := range []int{101, 102} {
			l.names[fmt.Sprint(id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}}
		}
		l.sends("new", 1, []int{101, 102}, "new/101.mkv", "new/102.mkv")
		key := l.swapTo(t, partOf("new", 101, 102))
		saves := 0
		ctx, cancel := context.WithCancel(t.Context())
		l.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
		l.sonarrAllows(func(context.Context) error {
			if saves++; saves == stop {
				cancel()
			}
			return ctx.Err()
		})
		l.Swaps(ctx)
		l.Swaps(ctx)
		l.sonarrAllows(func(context.Context) error { return nil })
		l.read = map[string]readFiles{}
		l.goOn(20 * time.Minute)
		if l.from(t, 101) != "new" || l.from(t, 102) != "new" || len(l.grabs) != 1 {
			r, _ := l.pending(t, key)
			t.Errorf("stopped at %d: from %q and %q, grabbed %v, left %+v", stop, l.from(t, 101), l.from(t, 102), l.grabs, r)
		}
		if _, there := l.pending(t, key); there || !slices.Equal(l.client.deleted, []string{"old"}) {
			t.Errorf("stopped at %d: deleted %v, still there %v", stop, l.client.deleted, there)
		}
		cancel()
	}
}

func (l *living) sonarrAllows(allow func(context.Context) error) { l.Supervisor.sonarr.Allow = allow }

// An app that imports the new copy itself lists the file before its history says where that is from.
func TestWaitsForTheAppToSayWhatAFileIsFrom(t *testing.T) {
	t.Parallel()
	now := arr.Origin{Hash: "NEW"}
	p := &store.Part{Hash: "new"}
	u := store.Moving{Episode: 101, File: 1}
	at := func(file int, from arr.Origin) copies {
		return copies{have: []held{{Episode: arr.Episode{ID: 101}, file: file, from: from}}}
	}
	for name, tt := range map[string]struct {
		o    copies
		u    store.Moving
		want bool
	}{
		"the same file": {at(1, arr.Origin{Hash: "old"}), u, false}, "the new one": {at(2, now), u, false}, "nobody knows": {at(2, arr.Origin{}), u, true},
		"another": {at(2, arr.Origin{Hash: "old"}), u, true}, "none": {copies{}, u, false}, "it's over": {at(2, arr.Origin{}), store.Moving{Episode: 101, File: 1, State: store.Moved}, false},
	} {
		if got := replacedOtherwise(p, tt.u, tt.o); got != tt.want {
			t.Errorf("%s: %t", name, got)
		}
	}
}

func TestStopsASwap(t *testing.T) {
	t.Parallel()
	for _, had := range []bool{false, true} {
		l := newLiving(t, false, true, map[int]string{101: "old", 201: "old"})
		for _, id := range []int{101, 201} {
			l.names[fmt.Sprint(id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}}
		}
		l.sends("a", 1, []int{101}, "a/101.mkv")
		l.sends("b", 0.5, []int{201}, "b/201.mkv")
		key := l.swapTo(t, partOf("a", 101), partOf("b", 201))
		l.goOn(time.Minute)
		if had {
			if err := l.noteTorrent(t.Context(), "b", true); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.StopSwap(t.Context(), kindShow, 1); err != nil {
			t.Fatal(err)
		}
		if l.from(t, 101) != "a" || l.from(t, 201) != "old" || slices.Contains(l.client.deleted, "old") {
			t.Errorf("from %q and %q, deleted %v", l.from(t, 101), l.from(t, 201), l.client.deleted)
		}
		if _, there := l.client.more["b"]; there != had || len(l.queue) != 0 {
			t.Errorf("had it %v: the new one is there %v, queue %v", had, there, l.queue)
		}
		if _, there := l.pending(t, key); there {
			t.Error("the swap is still there")
		}
	}
}

func TestSwapsTheEpisodesOfOneFileTogether(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "old", 102: "old"})
	l.episodes[1]["episodeFileId"] = l.episodes[0]["episodeFileId"]
	for _, id := range []int{101, 102} {
		l.names[fmt.Sprint(id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}}
	}
	l.sends("a", 1, []int{101}, "a/101.mkv")
	l.sends("b", 0.5, []int{102}, "b/102.mkv")
	l.swapTo(t, partOf("a", 101), partOf("b", 102))
	l.goOn(time.Hour)
	if l.from(t, 101) != "old" || l.from(t, 102) != "old" {
		t.Fatalf("from %q and %q", l.from(t, 101), l.from(t, 102))
	}
	l.arrives("b")
	l.goOn(time.Minute)
	if l.from(t, 101) != "a" || l.from(t, 102) != "b" {
		t.Errorf("from %q and %q", l.from(t, 101), l.from(t, 102))
	}
}

func TestSwapsADownloadThatIsStillOnItsWay(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "", 102: ""})
	l.names["101"] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": 101}}}
	if err := l.noteTorrent(t.Context(), "slow", false); err != nil {
		t.Fatal(err)
	}
	l.sends("slow", 0.1, []int{101}, "slow/101.mkv")
	l.onGrab("slow")
	l.sends("new", 0.5, []int{101}, "new/101.mkv")
	l.swapTo(t, partOf("new", 101))
	l.goOn(time.Minute)
	if _, there := l.client.more["slow"]; there || len(l.queue) != 1 || l.queue[0]["title"] != "new" {
		t.Errorf("queue %v", l.queue)
	}
	l.arrives("new")
	l.goOn(time.Minute)
	if l.from(t, 101) != "new" {
		t.Errorf("from %q", l.from(t, 101))
	}
}

func TestStopsASwapOfATitleToKeep(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.cfg.Libraries.Permanent = []config.Library{{Name: "Films", Type: config.Movies}}
	l.sends("new", 0.5, []int{0}, "new/new.mkv")
	key := l.swapTo(t, partOf("new", 0))
	l.goOn(time.Minute)
	if err := l.Keep(t.Context(), kindFilm, 1); err != nil {
		t.Fatal(err)
	}
	if _, there := l.pending(t, key); there || l.client.more["new"] != nil || l.from(t, 0) != "old" {
		t.Errorf("still swapping %v, client %v", there, l.client.more)
	}
}

func TestDropsTheSwapOfATitleThatLeaves(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.sends("new", 0.5, []int{0}, "new/new.mkv")
	key := l.swapTo(t, partOf("new", 0))
	l.goOn(time.Minute)
	l.titles, l.queue = nil, nil
	l.goOn(time.Minute)
	if _, there := l.pending(t, key); there || l.client.more["new"] != nil || l.client.more["old"] == nil {
		t.Errorf("still swapping %v, client %v", there, l.client.more)
	}
}

func TestLeavesASwapAloneOtherwise(t *testing.T) {
	t.Parallel()
	l := newLiving(t, false, true, map[int]string{101: "old", 102: "old", 103: ""})
	for _, id := range []int{101, 102} {
		l.names[fmt.Sprint(id)] = obj{"series": obj{"id": 1}, "episodes": []obj{{"id": id}}}
	}
	l.sends("new", 1, []int{101, 102}, "new/101.mkv", "new/102.mkv")
	l.unread = true // so that it stays pending
	l.swapTo(t, partOf("new", 101, 102))
	l.goOn(time.Minute)
	l.arrives("new")
	l.queue = append(l.queue, with(onItsWay(9, 103, "NEW", "new"), obj{"seriesId": 1}))
	l.season = []obj{pack("another", 50, 101, 102, 103)}
	// Stalled for long enough, in the eyes of what looks at other downloads.
	for range 100 {
		l.clock = l.clock.Add(time.Minute)
		l.pass(t)
	}
	if !slices.Equal(l.grabs, []string{"new"}) || len(l.writes) != 0 {
		t.Errorf("grabbed %v, wrote %v", l.grabs, l.writes)
	}
	d, err := l.Details(t.Context(), kindShow, 1)
	if err != nil || d.Count(Coming) != 0 || d.Count(Ready) != 2 || d.Swap == nil || len(d.Swap.Rows) != 2 {
		t.Errorf("%+v, %v", d.TitleStatus, err)
	}
}

func TestGivesUpOnASwapThatStalls(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.sends("new", 0.5, []int{0}, "new/new.mkv")
	key := l.swapTo(t, partOf("new", 0))
	for range 80 {
		l.clock = l.clock.Add(5 * time.Minute)
		l.pass(t)
	}
	r, _ := l.pending(t, key)
	if !r.Troubled() || l.from(t, 0) != "old" || l.client.more["new"] != nil || len(l.grabs) != 1 {
		t.Errorf("left %+v, grabbed %v", r, l.grabs)
	}
}

// How often a step is tried stands for the time that an app gets, so a pass over many titles doesn't try more often.
func TestAPassTakesASwapOneStepFurther(t *testing.T) {
	t.Parallel()
	steps := func(titles int) int {
		s := &fakeArr{episodes: []obj{episode(1, obj{"hasFile": true, "episodeFileId": 1})}}
		var keys []string
		for id := 1; id <= titles; id++ {
			s.titles, keys = append(s.titles, series(id, nil)), append(keys, "s"+strconv.Itoa(id))
		}
		s.queue = []obj{{"id": 9, "seriesId": 1, "episodeId": 1, "downloadId": "ABC", "size": 100, "sizeleft": 50, "status": "downloading"}}
		h := newHarness(t, nil, s, keys, nil)
		r := store.Replacing{Kind: kindShow, ID: 1, Title: "S", Known: 1, At: testNow, Parts: []store.Part{{Hash: "abc", Grabbed: testNow, Moving: []store.Moving{{Episode: 1, Season: 1, Number: 1, File: 1}}}}}
		if err := h.store.SetReplacing(t.Context(), h.swapKey(t.Context(), kindShow, 1), r); err != nil {
			t.Fatal(err)
		}
		w := &wrong{how: refused, only: "GET /api/v3/episodefile"} // only a step of a swap reads those
		h.through(t, w)
		h.pass(t)
		return w.count
	}
	if one, many := steps(1), steps(20); one == 0 || many != one {
		t.Errorf("%d reads for one title, %d for twenty", one, many)
	}
}

// An indexer that gives no hash can offer the torrent that is there under another name.
func TestASwapToTheSameTorrentIsOnlyDoneOnceItsImported(t *testing.T) {
	t.Parallel()
	for _, works := range []bool{true, false} {
		l := newLiving(t, true, true, map[int]string{0: "old"})
		l.names["other"] = obj{"title": "other", "movie": obj{"id": 1}}
		l.inPack = []obj{{"path": "/dl/old/x.mkv", "movie": obj{"id": 1}, "size": 5}}
		l.onGrab = func(string) {
			l.past("grabbed", "other", "old", 0, "")
			l.queue = []obj{with(onItsWay(5, 0, "old", "other"), obj{"trackedDownloadState": "importPending", "status": "completed", "sizeleft": 0, "outputPath": "/dl/old"})}
		}
		if !works {
			l.onImport = nil
		}
		file := l.fileID
		p := partOf("other", 0)
		p.Release.Hash = ""
		key := l.swapTo(t, p)
		l.goOn(4 * time.Hour)
		r, there := l.pending(t, key)
		if moved := !there || r.Parts[0].Moving[0].State == store.Moved; moved != works || (l.fileID != file) != works {
			t.Errorf("works %t: called moved %t with file %d, was %d: %+v", works, moved, l.fileID, file, r.Parts)
		}
		if l.from(t, 0) != "old" || len(l.client.deleted) != 0 {
			t.Errorf("works %t: has %q, deleted %v", works, l.from(t, 0), l.client.deleted)
		}
	}
}
