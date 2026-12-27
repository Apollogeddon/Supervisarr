package supervisor

import (
	"testing"
	"time"
)

// Its app once took the old copy, which mustn't pass for having put it back.
func TestPutsTheOldCopyBackAfterAnError(t *testing.T) {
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
