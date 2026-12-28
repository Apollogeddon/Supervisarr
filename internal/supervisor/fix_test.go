package supervisor

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// blocked is a queue with a download that Sonarr can't import, for the episodes with these IDs.
func blocked(hash string, show int, episodes ...int) []obj {
	var out []obj
	for i, id := range episodes {
		out = append(out, obj{
			"id": 50 + i, "seriesId": show, "episodeId": id, "downloadId": hash, "title": "A.Pack", "size": 100, "sizeleft": 0, "status": "completed", "outputPath": "/dl/pack",
			"trackedDownloadState": "importBlocked", "trackedDownloadStatus": "warning",
			"statusMessages": []obj{{"title": "f", "messages": []string{"Episode 1x01 was unexpected considering the A.Pack folder name"}}},
		})
	}
	return out
}

func inFolder(name string, size int, episodes ...int) obj {
	found := []obj{}
	for _, id := range episodes {
		found = append(found, obj{"id": id})
	}
	return obj{"path": "/dl/pack/" + name, "size": size, "episodes": found, "quality": obj{"quality": obj{"id": 7, "name": "Bluray-1080p"}}}
}

// aStuckShow is a show that Sonarr looks after, with a pack of season 2 whose files read as season 1.
func aStuckShow(t *testing.T) (*harness, *fakeArr) {
	t.Helper()
	f := &fakeArr{titles: []obj{series(4, obj{"tags": []int{}, "monitored": true, "title": "A Show", "statistics": obj{"episodeFileCount": 2, "episodeCount": 5}})}}
	for n := 1; n <= 2; n++ {
		f.episodes = append(f.episodes, obj{"id": 10 + n, "seasonNumber": 1, "episodeNumber": n, "airDateUtc": "2020-01-01T00:00:00Z", "hasFile": true})
	}
	for n := 1; n <= 3; n++ {
		f.episodes = append(f.episodes, obj{"id": 20 + n, "seasonNumber": 2, "episodeNumber": n, "airDateUtc": "2021-01-01T00:00:00Z", "monitored": n < 3})
	}
	f.queue = blocked("AB", 4, 21, 22)
	f.inPack = []obj{inFolder("Show 02.mkv", 5, 12), inFolder("Show 01.mkv", 5, 11), inFolder("Extra 10.mkv", 1)}
	f.onImport = func(one obj) {
		ids, _ := one["episodeIds"].([]any)
		for _, id := range ids {
			f.history = append(f.history, obj{"eventType": "downloadFolderImported", "downloadId": "AB", "episodeId": id, "date": time.Now()})
		}
	}
	return newHarness(t, nil, f, nil, nil), f
}

// over waits until a download was dealt with.
func (h *harness) over(t *testing.T, kind, hash string) fixing {
	t.Helper()
	for range 500 {
		if f := h.fixState(kind, hash); !f.working {
			return f
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("still being imported")
	return fixing{}
}

func suggested(files []FixFile) string {
	var out []string
	for _, f := range files {
		out = append(out, fmt.Sprint(f.Name, f.For))
	}
	return strings.Join(out, " ")
}

func TestMatchesFilesThatReadAsAnotherSeason(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	x, err := h.Fix(t.Context(), kindShow, "ab", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := suggested(x.Files); got != "Extra 10.mkv[] Show 01.mkv[21] Show 02.mkv[22]" {
		t.Errorf("suggested %s", got)
	}
	if x.ID != 4 || x.Title != "A Show" || !x.Refused || !x.CanReplace || len(x.Reasons) != 1 || len(x.Choices) != 5 || x.Chosen {
		t.Errorf("fix %+v", x)
	}
	one, two := x.Files[1].ID, x.Files[2].ID
	for want, picks := range map[error]map[string][]int{
		ErrNoFiles: {}, ErrTwice: {one: {21}, two: {21}}, ErrOldChoice: {one: {999}},
	} {
		if err := h.MatchFiles(t.Context(), kindShow, "AB", 0, picks); !errors.Is(err, want) {
			t.Errorf("%v: %v", want, err)
		}
	}
	if err := h.MatchFiles(t.Context(), kindShow, "AB", 0, map[string][]int{"gone": {21}}); !errors.Is(err, ErrOldChoice) {
		t.Errorf("a file that isn't there: %v", err)
	}
	if len(f.writes) != 0 {
		t.Fatalf("wrote %v", f.writes)
	}
	if err := h.MatchFiles(t.Context(), kindShow, "AB", 0, map[string][]int{one: {21}, two: {22}}); err != nil {
		t.Fatal(err)
	}
	if s := h.over(t, kindShow, "AB"); s.failed != "" || s.over.IsZero() {
		t.Errorf("ended as %+v", s)
	}
	if !slices.Equal(f.writes, []string{"POST command", "DELETE queue/50?blocklist=false&removeFromClient=false&skipRedownload=true"}) {
		t.Errorf("wrote %v", f.writes)
	}
	files, _ := f.bodies[0]["files"].([]any)
	if len(files) != 2 {
		t.Fatalf("imported %v", files)
	}
	first, _ := files[0].(obj)
	if first["path"] != "/dl/pack/Show 01.mkv" || fmt.Sprint(first["episodeIds"]) != "[21]" || first["seriesId"] != 4.0 || first["downloadId"] != "AB" {
		t.Errorf("imported %v", first)
	}
	// Sonarr takes a moment to forget it.
	if _, err := h.Fix(t.Context(), kindShow, "AB", 0); !errors.Is(err, ErrNoDownload) {
		t.Errorf("once it's done: %v", err)
	}
	h.clock = h.clock.Add(2 * time.Minute)
	if _, err := h.Fix(t.Context(), kindShow, "AB", 0); err != nil {
		t.Errorf("when it still can't be imported: %v", err)
	}
}

func TestSaysWhenMatchedFilesWereNotTaken(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	f.onImport = nil
	x, err := h.Fix(t.Context(), kindShow, "AB", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.MatchFiles(t.Context(), kindShow, "AB", 0, map[string][]int{x.Files[1].ID: {21}}); err != nil {
		t.Fatal(err)
	}
	if s := h.over(t, kindShow, "AB"); s.failed != "Sonarr didn't take the file. Its own log says why." || len(f.writes) != 1 {
		t.Errorf("ended as %+v after %v", s, f.writes)
	}
	if x, err = h.Fix(t.Context(), kindShow, "AB", 0); err != nil || x.Failed == "" || len(x.Files) != 3 {
		t.Errorf("then %+v, %v", x, err)
	}
}

func TestFixesADownloadOfAnUnknownTitle(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	f.queue = blocked("AB", 0, 0)
	x, err := h.Fix(t.Context(), kindShow, "AB", 0)
	if err != nil || x.ID != 0 || !reflect.DeepEqual(x.Titles, []Page{{kindShow, 4, "A Show"}}) || x.CanReplace || x.Files != nil {
		t.Fatalf("fix %+v, %v", x, err)
	}
	if err := h.MatchFiles(t.Context(), kindShow, "AB", 0, map[string][]int{"x": {21}}); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("without a title: %v", err)
	}
	x, err = h.Fix(t.Context(), kindShow, "AB", 4)
	if err != nil || !x.Chosen || x.CanReplace || len(x.Files) != 3 {
		t.Fatalf("with a title: %+v, %v", x, err)
	}
	if err := h.MatchFiles(t.Context(), kindShow, "AB", 4, map[string][]int{x.Files[1].ID: {21}}); err != nil {
		t.Fatal(err)
	}
	if s := h.over(t, kindShow, "AB"); s.failed != "" {
		t.Error(s.failed)
	}
}

func TestRemovesADownload(t *testing.T) {
	t.Parallel()
	for _, never := range []bool{false, true} {
		h, f := aStuckShow(t)
		if err := h.RemoveDownload(t.Context(), kindShow, "AB", never); err != nil {
			t.Fatal(err)
		}
		if want := "DELETE queue/50?blocklist=" + strconv.FormatBool(never) + "&removeFromClient=true&skipRedownload=true"; !slices.Equal(f.writes, []string{want}) {
			t.Errorf("wrote %v", f.writes)
		}
		if len(f.searches)+len(f.grabs) > 0 {
			t.Error("it looked for something else")
		}
		if d, err := h.Kept(t.Context(), kindShow, 4); err != nil || len(d.Waiting) != 0 {
			t.Errorf("it's still on the page: %+v, %v", d.Waiting, err)
		}
	}
}

func TestRemovesADownloadOfAStream(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	f.titles[0]["tags"] = []int{7}
	d, err := h.Details(t.Context(), kindShow, 4)
	if err != nil || len(d.Waiting) != 1 || !d.Waiting[0].Refused {
		t.Fatalf("on its page: %+v, %v", d.Waiting, err)
	}
	if err := h.RemoveDownload(t.Context(), kindShow, "AB", true); err != nil {
		t.Fatal(err)
	}
	// Without a client nobody can tell whether something plays from it, so it stays there.
	if !slices.Equal(f.writes, []string{"DELETE queue/50?blocklist=false&removeFromClient=false&skipRedownload=true"}) {
		t.Errorf("wrote %v", f.writes)
	}
	if never, _ := h.store.SwappedOut(t.Context(), "series/4"); !slices.Equal(never, []string{"A.Pack"}) {
		t.Errorf("won't pick %v again", never)
	}
}

func TestADryRunFixesNothing(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	h.cfg.DryRun = true
	x, err := h.Fix(t.Context(), kindShow, "AB", 0)
	if err != nil {
		t.Fatal(err)
	}
	err = errors.Join(h.MatchFiles(t.Context(), kindShow, "AB", 0, map[string][]int{x.Files[1].ID: {21}}), h.RemoveDownload(t.Context(), kindShow, "AB", true),
		h.KeepFixing(t.Context(), kindShow, "AB", Picked{}))
	if err != nil || len(f.writes) > 0 {
		t.Errorf("wrote %v, %v", f.writes, err)
	}
}

func TestGetsAnotherCopyForADownload(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	f.season = []obj{
		with(pack("A.Pack", 90, 21, 22), obj{"infoHash": "ab"}), with(pack("better", 50, 21, 22, 23), obj{"infoHash": "cd"}), with(pack("other", 40, 21, 22), obj{"infoHash": "ef"}),
	}
	var o Offered
	for range 500 {
		var err error
		if o, err = h.OfferFix(t.Context(), kindShow, "AB"); err != nil {
			t.Fatal(err)
		}
		if !o.Searching {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var names []string
	for _, c := range slices.Concat(o.Choices, o.TurnedDown) {
		for _, p := range c.Parts {
			names = append(names, p.Title)
		}
	}
	if slices.Contains(names, "A.Pack") || !slices.Contains(names, "better") {
		t.Fatalf("offered %v", names)
	}
	i := slices.IndexFunc(o.Choices, func(c Choice) bool { return c.Single() && c.Parts[0].Title == "better" })
	if err := h.FixWith(t.Context(), kindShow, "AB", Picked{Choice: o.Choices[i].ID}); err != nil {
		t.Fatal(err)
	}
	// Only what the first was for, and only once the other is on its way does that go.
	if !slices.Equal(f.grabs, []string{"better"}) || fmt.Sprint(f.wanted) != "[[21 22]]" {
		t.Errorf("grabbed %v for %v", f.grabs, f.wanted)
	}
	if !slices.Equal(f.writes, []string{"DELETE queue/50?blocklist=false&removeFromClient=true&skipRedownload=true"}) {
		t.Errorf("wrote %v", f.writes)
	}
}

func TestADownloadStaysWhenTheOtherCopyCantBeHad(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	f.season = []obj{with(pack("better", 50, 21, 22), obj{"infoHash": "cd"})}
	f.refuse = map[string]bool{"better": true}
	var o Offered
	for range 500 {
		if o, _ = h.OfferFix(t.Context(), kindShow, "AB"); !o.Searching && len(o.Choices) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := h.FixWith(t.Context(), kindShow, "AB", Picked{Choice: o.Choices[0].ID}); err == nil || len(f.writes) > 0 {
		t.Errorf("wrote %v, error %v", f.writes, err)
	}
}

func TestKeepsLookingInPlaceOfADownload(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	f.season = []obj{with(pack("A.Pack", 90, 21, 22), obj{"infoHash": "ab"})}
	if err := h.KeepFixing(t.Context(), kindShow, "AB", Picked{}); err != nil {
		t.Fatal(err)
	}
	h.clock = h.clock.Add(retryAfter)
	h.pass(t)
	if d, err := h.Kept(t.Context(), kindShow, 4); err != nil || d.Swap == nil || !d.Swap.Looking || len(f.grabs) > 0 {
		t.Fatalf("state %+v, grabbed %v, %v", d.Swap, f.grabs, err)
	}
	f.season = append(f.season, with(pack("better", 50, 21, 22), obj{"infoHash": "cd"}))
	h.clock = h.clock.Add(retryAfter)
	h.pass(t)
	if !slices.Equal(f.grabs, []string{"better"}) || !slices.ContainsFunc(f.writes, func(w string) bool { return strings.Contains(w, "queue/50?blocklist=false&removeFromClient=true") }) {
		t.Errorf("grabbed %v, wrote %v", f.grabs, f.writes)
	}
	if d, err := h.Kept(t.Context(), kindShow, 4); err != nil || d.Swap != nil {
		t.Errorf("it still looks: %+v, %v", d.Swap, err)
	}
	if err := h.KeepFixing(t.Context(), kindShow, "gone", Picked{}); !errors.Is(err, ErrNoDownload) {
		t.Errorf("a download that is gone: %v", err)
	}
}

func TestFixesAFilm(t *testing.T) {
	t.Parallel()
	f := &fakeArr{titles: []obj{movie(3, obj{"tags": []int{}, "title": "A Film"})}, queue: []obj{{
		"id": 8, "movieId": 3, "downloadId": "AB", "title": "a.film", "size": 9, "status": "completed", "outputPath": "/dl/pack", "trackedDownloadState": "importPending", "trackedDownloadStatus": "warning",
	}}, inPack: []obj{inFolder("sample.mkv", 1), inFolder("film.mkv", 9)}}
	f.onImport = func(obj) {
		f.history = append(f.history, obj{"eventType": "downloadFolderImported", "downloadId": "AB", "date": time.Now()})
	}
	h := newHarness(t, f, nil, nil, nil)
	x, err := h.Fix(t.Context(), kindFilm, "AB", 0)
	if err != nil || suggested(x.Files) != "film.mkv[0] sample.mkv[]" {
		t.Fatalf("suggested %s, %v", suggested(x.Files), err)
	}
	if err := h.MatchFiles(t.Context(), kindFilm, "AB", 0, map[string][]int{x.Files[0].ID: {0}}); err != nil {
		t.Fatal(err)
	}
	if s := h.over(t, kindFilm, "AB"); s.failed != "" {
		t.Error(s.failed)
	}
	files, _ := f.bodies[0]["files"].([]any)
	if one, _ := files[0].(obj); len(files) != 1 || one["movieId"] != 3.0 {
		t.Errorf("imported %v", files)
	}
}

func TestSuggest(t *testing.T) {
	t.Parallel()
	e := func(id, season, number int) arr.Episode { return arr.Episode{ID: id, Season: season, Number: number} }
	two := []arr.Episode{e(21, 2, 1), e(22, 2, 2), e(23, 2, 3)}
	have := slices.Clone(two)
	for i := range have {
		have[i].HasFile = true
	}
	for name, c := range map[string]struct {
		found  [][]arr.Episode
		wanted []arr.Episode
		want   string
	}{
		"as they read":             {[][]arr.Episode{{two[0]}, {two[1], two[2]}}, two, "[21] [22 23]"},
		"as the first season":      {[][]arr.Episode{{e(11, 1, 1)}, {e(12, 1, 2)}, nil}, two, "[21] [22] []"},
		"numbered from the start":  {[][]arr.Episode{{e(113, 1, 13)}, {e(114, 1, 14)}, {e(115, 1, 15)}}, two, "[21] [22] [23]"},
		"nothing to go by":         {[][]arr.Episode{nil, nil}, two, "[] []"},
		"in order":                 {[][]arr.Episode{nil, nil, nil}, two, "[21] [22] [23]"},
		"two files of one episode": {[][]arr.Episode{{two[0]}, {two[0]}}, two, "[21] []"},
		"nobody knows what for":    {[][]arr.Episode{{two[0]}}, nil, "[21]"},
		"there, for nobody knows":  {[][]arr.Episode{{have[0]}}, nil, "[]"},
		"there already":            {[][]arr.Episode{{have[0]}, {have[1]}, {have[2]}}, have, "[21] [22] [23]"},
		"there, as the first":      {[][]arr.Episode{{e(11, 1, 1)}, {e(12, 1, 2)}, {e(13, 1, 3)}}, have, "[21] [22] [23]"},
	} {
		files := make([]FixFile, len(c.found))
		for i := range files {
			files[i].Found = c.found[i]
		}
		suggest(files, c.wanted)
		var got []string
		for _, f := range files {
			got = append(got, fmt.Sprint(f.For))
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: %s", name, s)
		}
	}
}

func TestKeptShowPage(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	f.queue = append(f.queue, obj{"id": 60, "seriesId": 4, "episodeId": 21, "downloadId": "ZZ", "size": 100, "sizeleft": 60, "status": "downloading", "trackedDownloadState": "downloading"})
	f.queue[0]["episodeId"] = 22
	f.queue = slices.Delete(f.queue, 1, 2)
	d, err := h.Kept(t.Context(), kindShow, 4)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range d.Seasons {
		for _, e := range s.Episodes {
			got = append(got, fmt.Sprintf("%d:%s", e.ID, e.State))
		}
	}
	if s := strings.Join(got, " "); s != "11:ready 12:ready 21:coming 22:stuck 23:skipped" || d.State != Stuck {
		t.Errorf("%s, as a whole %s", s, d.State)
	}
	if len(d.Waiting) != 2 || !d.Waiting[0].Refused || d.Waiting[1].Percent != 40 || !d.Waiting[1].Known {
		t.Errorf("downloads %+v", d.Waiting)
	}
}

func TestOnlyInPlex(t *testing.T) {
	t.Parallel()
	h := &Supervisor{now: func() time.Time { return testNow }}
	held := func(title string, id string) plex.Held {
		out := plex.Held{Title: title, Episodes: 1}
		if id != "" {
			out.GUIDs = []struct {
				ID string `json:"id"`
			}{{id}}
		}
		return out
	}
	h.onServer = inPlex{at: testNow, has: map[string][]plex.Held{
		kindFilm: {held("Zed", ""), held("Mine", "tmdb://1"), held("a film", "tmdb://2"), held("Mine", ""), {Title: "Offline"}, held("Zed", "")},
		kindShow: {held("A Show", "tvdb://1")},
	}}
	theirs := map[string][]arr.Details{kindFilm: {{Title: "Mine", TMDB: 1}}}
	var got []string
	for _, k := range h.onlyInPlex(context.Background(), theirs, map[string]bool{kindFilm: true}) {
		got = append(got, k.Kind+" "+k.Title)
	}
	if !slices.Equal(got, []string{"movie a film", "movie Zed"}) {
		t.Errorf("only in Plex: %q", got)
	}
}

func TestATrialFixesNothingElse(t *testing.T) {
	t.Parallel()
	h, f := aStuckShow(t)
	h.cfg.Watchlist = config.Watchlist{Mode: config.Stream, Tag: "stream", Only: []string{"tvdb:99"}, Follow: config.FollowOff}
	if err := h.RemoveDownload(t.Context(), kindShow, "AB", false); !errors.Is(err, ErrNotLive) || len(f.writes) > 0 {
		t.Errorf("wrote %v, %v", f.writes, err)
	}
}

func TestRemovesADownloadOfAnUnknownTitle(t *testing.T) {
	t.Parallel()
	for _, trial := range []bool{false, true} {
		h, f := aStuckShow(t)
		f.queue = blocked("AB", 0, 0)
		if trial {
			h.cfg.Watchlist.Only = []string{"tvdb:99"}
		}
		err := h.RemoveDownload(t.Context(), kindShow, "AB", false)
		if trial != errors.Is(err, ErrNotLive) || trial != (len(f.writes) == 0) {
			t.Errorf("in a trial %v: wrote %v, %v", trial, f.writes, err)
		}
	}
}
