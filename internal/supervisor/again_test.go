package supervisor

import (
	"slices"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
)

// Its app once took the old copy, which mustn't pass for having put it back.
func TestPutsTheOldCopyBackAfterAnError(t *testing.T) {
	t.Parallel()
	for _, call := range []string{"POST manualimport", "GET history/movie"} {
		t.Run(call, func(t *testing.T) {
			l := newLiving(t, true, true, map[int]string{0: "old"})
			l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
			l.sends("new", 1, []int{0}, "new/new.mkv")
			put := l.onImport
			l.onImport = func(f obj) {
				if f["path"] == "/dl/Old old/0.mkv" {
					put(f)
					return
				}
				l.titles = []obj{movie(1, obj{"qualityProfileId": 2})} // it deletes first
				l.past("movieFileDeleted", "x", "", 0, "")
				l.broken = map[string]bool{call: true}
			}
			l.swapTo(t, partOf("new", 0))
			l.goOn(time.Minute)
			if l.titles[0]["hasFile"] != nil {
				t.Fatal("the old copy isn't gone")
			}
			l.broken = nil
			l.goOn(time.Hour)
			if got := l.from(t, 0); got != "old" {
				t.Errorf("file from %q, told %q", got, l.told(t))
			}
			equal(t, "deleted", l.client.deleted, nil)
		})
	}
}

// An old download isn't settled while nobody can say whether something plays from it.
func TestRemovesAnOldDownloadAfterAnError(t *testing.T) {
	t.Parallel()
	l := newLiving(t, true, true, map[int]string{0: "old"})
	l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
	l.sends("new", 1, []int{0}, "new/new.mkv")
	put := l.onImport
	l.onImport = func(f obj) { put(f); l.broken = map[string]bool{"GET history": true} }
	l.swapTo(t, partOf("new", 0))
	l.goOn(time.Minute)
	equal(t, "deleted", l.client.deleted, nil)
	l.broken = nil
	l.goOn(time.Minute)
	equal(t, "deleted", l.client.deleted, []string{"old"})
}

// Radarr being away for a moment doesn't cost the film.
func TestTakesAFilmFromACollectionAfterAnError(t *testing.T) {
	t.Parallel()
	torrents, names := twoFilms()
	r := &fakeArr{titles: []obj{movie(1, obj{"title": "One", "qualityProfileId": 2})}, names: names, single: map[string][]obj{"movie": {films("One.Trilogy.1080p", 50, 7)}}}
	h := newHarness(t, r, nil, []string{"m1"}, withTorrents(torrents.serve(t)))
	h.pass(t)
	r.queue = []obj{{"id": 5, "downloadId": "ABC", "title": "One.Trilogy.1080p", "outputPath": "/downloads/Films", "trackedDownloadState": "importBlocked"}}
	r.broken = map[string]bool{"POST command": true}
	h.pass(t)
	equal(t, "writes", r.writes, nil)
	r.broken = nil
	h.clock = h.clock.Add(time.Minute)
	h.pass(t)
	if !slices.Contains(r.writes, "POST command") {
		t.Errorf("wrote %v", r.writes)
	}
}

// A torrent says what its files are called, and mustn't have the app import one from elsewhere.
func TestStaysInTheDownload(t *testing.T) {
	t.Parallel()
	files := []qbit.File{{Name: "../../etc/x.mkv"}, {Name: "/etc/x.mkv"}, {Name: "Pack/../../x.mkv"}, {Name: "Pack/a.mkv"}}
	got, err := readNames(files, func(string) (arr.Parsed, error) { return arr.Parsed{}, nil })
	if err != nil || len(got) != 1 || got[0].at("/downloads/Pack") != "/downloads/Pack/a.mkv" {
		t.Errorf("took %+v, %v", got, err)
	}
}
