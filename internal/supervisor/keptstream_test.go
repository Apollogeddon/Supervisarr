package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// plexDisk is a Plex server whose libraries show what is on the disk.
type plexDisk struct {
	*disked
	keys    []string // of the files, by when they were first listed
	refuses int      // the status of a delete, or 0 when that is allowed
	plays   string   // the file that someone watches
	deleted []string
}

func (p *plexDisk) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for _, f := range slices.Sorted(maps.Keys(p.disk)) {
		if !slices.Contains(p.keys, f) {
			p.keys = append(p.keys, f)
		}
	}
	list := func(in string) (out []obj) {
		for i, f := range p.keys {
			if _, ok := p.disk[f]; ok && strings.HasPrefix(f, in) {
				out = append(out, obj{"ratingKey": fmt.Sprint(i + 1), "Media": []obj{{"id": i + 100, "Part": []obj{{"file": f}}}}})
			}
		}
		return out
	}
	kind := map[bool]string{true: "movie", false: "show"}[p.film]
	c := obj{}
	switch {
	case r.Method == http.MethodDelete:
		if p.refuses != 0 {
			w.WriteHeader(p.refuses)
			return
		}
		var n int
		_, _ = fmt.Sscanf(path.Base(r.URL.Path), "%d", &n)
		p.deleted = append(p.deleted, p.keys[n-1])
		delete(p.disk, p.keys[n-1])
		return
	case r.URL.Path == "/library/sections":
		c["Directory"] = []obj{
			{"key": "1", "type": kind, "Location": []obj{{"path": strings.TrimSuffix(streamIn, "/")}}},
			{"key": "2", "type": "movie", "title": "Films", "Location": []obj{{"path": "/films"}}},
			{"key": "3", "type": "show", "title": "Series", "Location": []obj{{"path": "/series"}}},
		}
	case r.URL.Path == "/library/sections/1/all":
		c["Metadata"] = list(streamIn)
	case r.URL.Path == "/status/sessions" && p.plays != "":
		c["Metadata"] = []obj{{"ratingKey": fmt.Sprint(slices.Index(p.keys, p.plays) + 1)}}
	case r.URL.Path != "/status/sessions":
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(obj{"MediaContainer": c})
}

func newWatched(t *testing.T, film bool, episodes map[int]string) *plexDisk {
	t.Helper()
	p := &plexDisk{}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	p.disked = newStreamed(t, film, episodes, func(c *config.Config) { c.Plex.URL, c.Plex.Token = srv.URL, "token" })
	return p
}

// arrives has a download of episodes come in for good.
func (p *plexDisk) arrives(hash string, ids ...int) {
	for _, id := range ids {
		p.past("grabbed", "New "+hash, hash, id, "")
		p.past("downloadFolderImported", "New "+hash, hash, id, fmt.Sprintf("/dl/%s/%d.mkv", hash, id))
		p.disk[fmt.Sprintf("%s/%d.mkv", p.folder(), id)] = onFile{[]int{id}, hash, 2000}
	}
	p.scan()
}

func (p *plexDisk) left(t *testing.T) int {
	t.Helper()
	all, err := p.store.LeftStreams(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range all {
		n += len(l.Files)
	}
	return n
}

// moved keeps a title whose stream isn't good enough, up to where its app looks for another copy.
func (p *plexDisk) moved(t *testing.T) {
	t.Helper()
	p.about["quality"] = obj{"quality": obj{"id": 1}}
	p.scan()
	p.keepIt(t)
	p.passes(t, 2)
	p.clock = p.clock.Add(letGoWithin)
	p.passes(t, 3)
}

const anotherFile = "/streams/Another/x.mkv"

func TestRemovesTheStreamOnceAnotherCopyIsKept(t *testing.T) {
	t.Parallel()
	p := newWatched(t, true, map[int]string{0: "old"})
	p.disk[anotherFile] = onFile{}
	stream := streamIn + "Signal Hill/0.mkv"
	p.moved(t)
	if _, ok := p.disk[stream]; !ok || len(p.client.deleted) != 0 || p.left(t) != 1 {
		t.Fatalf("before there is a copy: has %s, deleted %v, left %d", p.holds(), p.client.deleted, p.left(t))
	}
	p.arrives("new", 0)
	p.plays = stream
	p.passes(t, 2)
	if len(p.deleted) != 0 || len(p.client.deleted) != 0 {
		t.Fatalf("while it plays: deleted %v and %v", p.deleted, p.client.deleted)
	}
	p.plays = ""
	p.passes(t, 2)
	equal(t, "files", p.deleted, []string{stream})
	equal(t, "torrents", p.client.deleted, []string{"old"})
	if _, ok := p.disk[anotherFile]; !ok || p.left(t) != 0 || !strings.Contains(p.holds(), "/films/Signal Hill/0.mkv=new") {
		t.Errorf("has %s, left %d", p.holds(), p.left(t))
	}
	if got := p.reasons(t); !strings.Contains(got, "the copy you keep is in place") {
		t.Errorf("told %s", got)
	}
}

// Each torrent's streams go once there is a copy of every episode that is from it.
func TestRemovesTheStreamsOfEachTorrentTogether(t *testing.T) {
	t.Parallel()
	p := newWatched(t, false, map[int]string{101: "old", 102: "old", 201: "other"})
	p.moved(t)
	p.arrives("new", 101, 201)
	p.passes(t, 2)
	equal(t, "files", p.deleted, []string{streamIn + "Signal Hill/201.mkv"})
	equal(t, "torrents", p.client.deleted, []string{"other"})
	p.arrives("new", 102)
	p.passes(t, 2)
	slices.Sort(p.deleted)
	equal(t, "files", p.deleted, []string{streamIn + "Signal Hill/101.mkv", streamIn + "Signal Hill/102.mkv", streamIn + "Signal Hill/201.mkv"})
	equal(t, "torrents", p.client.deleted, []string{"other", "old"})
	if p.left(t) != 0 {
		t.Errorf("left %d", p.left(t))
	}
}

// The torrent is the download now, so only what the streaming library has of it goes.
func TestRemovesTheStreamOfASavedCopy(t *testing.T) {
	t.Parallel()
	for _, film := range []bool{true, false} {
		had, want := map[int]string{0: "old"}, "/films/Signal Hill/0.mkv=old"
		if !film {
			had, want = map[int]string{101: "old", 102: "old"}, "/series/Signal Hill/101.mkv=old /series/Signal Hill/102.mkv=old"
		}
		p := newWatched(t, film, had)
		p.keepIt(t)
		p.passes(t, 2)
		if len(p.deleted) != 0 {
			t.Fatalf("film %t: deleted %v before it was saved", film, p.deleted)
		}
		p.saved()
		p.passes(t, 4)
		if p.holds() != want || len(p.deleted) != len(had) || len(p.client.deleted) != 0 || p.left(t) != 0 {
			t.Errorf("film %t: has %s, deleted %v and %v, left %d", film, p.holds(), p.deleted, p.client.deleted, p.left(t))
		}
		p.isDone(t, fmt.Sprintf("film %t", film))
	}
}

func TestLeavesStreamsUntilPlexDeletesThem(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusForbidden, http.StatusServiceUnavailable} {
		p := newWatched(t, true, map[int]string{0: "old"})
		p.refuses = status
		p.moved(t)
		p.arrives("new", 0)
		p.passes(t, 2)
		if p.left(t) != 1 || len(p.deleted) != 0 || len(p.client.deleted) != 0 || strings.Contains(p.reasons(t), "the copy you keep is in place") {
			t.Errorf("%d: left %d, deleted %v and %v: %s", status, p.left(t), p.deleted, p.client.deleted, p.reasons(t))
		}
		p.refuses = 0
		p.passes(t, 1)
		if p.left(t) != 0 || len(p.deleted) != 1 || !slices.Equal(p.client.deleted, []string{"old"}) {
			t.Errorf("%d: left %d, deleted %v and %v once it may", status, p.left(t), p.deleted, p.client.deleted)
		}
	}
}

// One that is streamed again needs them.
func TestLeavesTheStreamsOfATitleThatIsStreamedAgain(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*plexDisk){
		"again": func(p *plexDisk) { with(p.titles[0], obj{"tags": []int{7}, "path": streamIn + "Signal Hill"}) },
		"gone":  func(p *plexDisk) { p.titles = nil },
	} {
		p := newWatched(t, true, map[int]string{0: "old"})
		p.moved(t)
		change(p)
		lib, err := p.library(t.Context(), nil)
		if err := errors.Join(err, p.clearStreams(t.Context(), lib)); err != nil {
			t.Fatal(err)
		}
		if p.left(t) != 0 || len(p.deleted) != 0 || len(p.client.deleted) != 0 {
			t.Errorf("%s: left %d, deleted %v and %v", name, p.left(t), p.deleted, p.client.deleted)
		}
	}
}
