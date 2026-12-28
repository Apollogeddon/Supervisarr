package supervisor

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func (h *harness) listed(t *testing.T) (out []string) {
	t.Helper()
	items, err := h.plex.Watchlist(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range items {
		out = append(out, i.RatingKey)
	}
	return out
}

func (h *harness) pending(t *testing.T) map[string]store.Removal {
	t.Helper()
	all, err := h.store.Removals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func filmAt(id int, extra obj) obj {
	return with(movie(id, obj{"title": "Signal Hill", "path": "/films/Signal Hill", "hasFile": true, "sizeOnDisk": 4_200_000_000}), extra)
}

func fakeFilms(titles ...obj) *fakeArr {
	return &fakeArr{titles: titles, roots: []string{"/films"}, mayErase: true, adds: true, broken: map[string]bool{}}
}

// aRemovable has a film that was downloaded from the torrent "own", which it had supervisarr grab.
func aRemovable(t *testing.T, extra obj, change func(*config.Config)) (*harness, *fakeArr, *fakeTorrents) {
	t.Helper()
	f := fakeFilms(filmAt(1, extra))
	f.history = []obj{
		{"eventType": "grabbed", "downloadId": "OWN", "sourceTitle": "Signal.Hill-GRP", "movieId": 1, "date": "2026-05-01T00:00:00Z"},
		{"eventType": "downloadFolderImported", "downloadId": "OWN", "movieId": 1, "date": "2026-05-01T01:00:00Z"},
	}
	f.onAdd = func(o obj) { o["title"] = "Signal Hill" }
	client := &fakeTorrents{more: map[string][]obj{"own": {file(0, "x.mkv", 1)}}}
	h := newHarness(t, f, nil, []string{"m1", "m2"}, func(c *config.Config) {
		c.Watchlist.Mode, c.Download.MinFreeSpaceGB = config.Download, 0
		c.TorrentClient = config.TorrentClient{URL: client.serve(t)}
		if change != nil {
			change(c)
		}
	})
	return h, f, client
}

// forgets has the app drop the history of a title along with it, as the real ones do.
func (f *fakeArr) forgets() {
	if len(f.titles) == 0 || !slices.ContainsFunc(f.titles, func(o obj) bool { return o["id"] == 1 }) {
		f.history = nil
	}
}

func TestRemovesATitleForGood(t *testing.T) {
	t.Parallel()
	for name, tags := range map[string][]int{"from the watchlist": {7}, "downloaded for good": {}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, f, client := aRemovable(t, obj{"tags": tags}, nil)
			if len(tags) > 0 {
				if err := h.noteTorrent(t.Context(), "own", false); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.store.AddKeep(t.Context(), "movie/1", store.Keep{Kind: kindFilm, ID: 1}); err != nil {
				t.Fatal(err)
			}
			if err := h.Remove(t.Context(), kindFilm, 1); err != nil {
				t.Fatal(err)
			}
			equal(t, "watchlist", h.listed(t), []string{"m2"})
			equal(t, "writes", f.writes, []string{"DELETE movie/1"})
			equal(t, "torrents", client.deleted, []string{"own"})
			want := "unlist: you removed the title\ndelete: you asked to; its files too, 4.2 GB\nremove old: nothing uses it any more: Signal.Hill-GRP"
			if got := h.reasons(t); got != want {
				t.Errorf("got %s", got)
			}
			if keeps, err := h.store.Keeps(t.Context()); err != nil || len(keeps) > 0 {
				t.Errorf("still keeps %v, %v", keeps, err)
			}
			// Pressed twice.
			if err := h.Remove(t.Context(), kindFilm, 1); err != nil {
				t.Error(err)
			}
			if err := h.Remove(t.Context(), kindFilm, 9); !errors.Is(err, ErrUnknownTitle) {
				t.Errorf("another: %v", err)
			}
			h.clock = h.clock.Add(time.Hour)
			h.pass(t)
			if left := h.pending(t); len(left) > 0 {
				t.Errorf("still has %v", left)
			}
		})
	}
}

// A pass that read the watchlist before the title was taken off it must not add it again.
func TestDoesntBringARemovedTitleBack(t *testing.T) {
	t.Parallel()
	h, f, _ := aRemovable(t, nil, nil)
	ctx := t.Context()
	readAt := h.clock
	items, err := h.plex.Watchlist(ctx)
	if err != nil {
		t.Fatal(err)
	}
	early := h.resolve(ctx, items[:1])
	h.clock = h.clock.Add(time.Second)
	if err := h.Remove(ctx, kindFilm, 1); err != nil {
		t.Fatal(err)
	}
	f.writes = nil
	if _, err := h.followTitles(ctx, early, readAt); err != nil || len(f.writes) > 0 {
		t.Errorf("wrote %v, %v", f.writes, err)
	}
	// Nor does one that is already fetching get another copy of it.
	if err := h.grab(ctx, &h.Supervisor.radarr.Client, store.Target{Kind: kindFilm, ID: 1}, arr.Release{GUID: "late"}, ""); !errors.Is(err, errRemoved) || len(f.grabs) > 0 {
		t.Errorf("grabbed %v, %v", f.grabs, err)
	}
	// Asked for again, it's added at once.
	if err := h.wantBack(ctx, kindFilm, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.followTitles(ctx, early, h.clock); err != nil || !slices.Contains(f.writes, "POST movie") {
		t.Errorf("wrote %v, %v", f.writes, err)
	}
}

func TestAddsARemovedTitleThatIsPutBackOnTheWatchlist(t *testing.T) {
	t.Parallel()
	h, f, _ := aRemovable(t, nil, nil)
	if err := h.Remove(t.Context(), kindFilm, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.plex.AddToWatchlist(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	h.clock = h.clock.Add(5 * time.Minute)
	h.pass(t)
	if f.sent(t, "tmdbId", float64(1)); len(h.pending(t)) > 0 {
		t.Errorf("still has %v", h.pending(t))
	}
}

func TestRemovesNothingWithoutPlex(t *testing.T) {
	t.Parallel()
	h, f, client := aRemovable(t, nil, nil)
	working := h.plex
	for name, broken := range map[string]string{"the list": http.MethodGet, "taking it off": http.MethodPut} {
		list := servePlex(t, "m1")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == broken {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			http.Redirect(w, r, list+r.URL.RequestURI(), http.StatusTemporaryRedirect)
		}))
		t.Cleanup(srv.Close)
		h.plex = plex.New(srv.URL, "token")
		if err := h.Remove(t.Context(), kindFilm, 1); !errors.Is(err, ErrNoPlex) {
			t.Errorf("%s: %v", name, err)
		}
		if len(f.writes) > 0 || len(client.deleted) > 0 || len(h.pending(t)) > 0 {
			t.Errorf("%s: wrote %v, deleted %v, has %v", name, f.writes, client.deleted, h.pending(t))
		}
	}
	h.plex = working
	h.pass(t)
	if slices.Contains(f.writes, "DELETE movie/1") {
		t.Errorf("wrote %v", f.writes)
	}
}

func TestFinishesARemovalThatWasCutShort(t *testing.T) {
	t.Parallel()
	h, f, client := aRemovable(t, nil, nil)
	if err := h.noteTorrent(t.Context(), "own", false); err != nil {
		t.Fatal(err)
	}
	f.broken["DELETE movie/1"] = true
	if err := h.Remove(t.Context(), kindFilm, 1); !errors.Is(err, ErrRemovingLater) {
		t.Fatal(err)
	}
	equal(t, "watchlist", h.listed(t), []string{"m2"})
	if d, err := h.Details(t.Context(), kindFilm, 1); err != nil || !d.Removing || d.OnDisk != 4_200_000_000 {
		t.Errorf("got %+v, %v", d, err)
	}
	// Until then it doesn't leave with its files kept, which would leave them behind.
	h.pass(t)
	if slices.Contains(f.writes, "DELETE movie/1") || len(client.deleted) > 0 {
		t.Fatalf("wrote %v, deleted %v", f.writes, client.deleted)
	}
	f.broken["DELETE movie/1"], client.down = false, true
	h.pass(t)
	if !slices.Contains(f.writes, "DELETE movie/1") || len(h.pending(t)["movie/1"].Torrents) != 1 {
		t.Fatalf("wrote %v, has %v", f.writes, h.pending(t))
	}
	f.forgets()
	client.down = false
	h.pass(t)
	equal(t, "torrents", client.deleted, []string{"own"})
}

func TestKeepsATitleThatIsWantedAgainBeforeItWasDeleted(t *testing.T) {
	t.Parallel()
	h, f, _ := aRemovable(t, nil, nil)
	f.broken["DELETE movie/1"] = true
	if err := h.Remove(t.Context(), kindFilm, 1); !errors.Is(err, ErrRemovingLater) {
		t.Fatal(err)
	}
	f.broken["DELETE movie/1"] = false
	if err := h.plex.AddToWatchlist(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	h.clock = h.clock.Add(5 * time.Minute)
	h.pass(t)
	if slices.Contains(f.writes, "DELETE movie/1") || len(h.pending(t)) > 0 {
		t.Errorf("wrote %v, has %v", f.writes, h.pending(t))
	}
}

func TestLeavesTorrentsThatOthersUse(t *testing.T) {
	t.Parallel()
	other := func(has bool) obj {
		return filmAt(2, obj{"title": "Low Tide", "path": "/films/Low Tide", "movieFile": obj{"id": 5}, "hasFile": has})
	}
	for name, c := range map[string]struct {
		set  func(*harness, *fakeArr)
		want []string
	}{
		"another film plays from it": {func(_ *harness, f *fakeArr) {
			f.titles = append(f.titles, other(true))
			f.others = []obj{{"eventType": "downloadFolderImported", "downloadId": "OWN", "movieId": 2, "date": "2026-05-01T01:00:00Z"}}
		}, nil},
		"the client had it before": {func(h *harness, _ *fakeArr) {
			_ = h.noteTorrent(t.Context(), "own", true)
		}, nil},
		"another film waits for it": {func(_ *harness, f *fakeArr) {
			f.titles = append(f.titles, other(false))
			f.queue = []obj{{"id": 30, "movieId": 1, "downloadId": "OWN"}, {"id": 31, "movieId": 2, "downloadId": "OWN"}}
		}, nil},
		"nothing does": {func(*harness, *fakeArr) {}, []string{"own"}},
	} {
		h, f, client := aRemovable(t, nil, nil)
		if err := h.noteTorrent(t.Context(), "own", false); err != nil {
			t.Fatal(err)
		}
		c.set(h, f)
		if err := h.Remove(t.Context(), kindFilm, 1); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !slices.Equal(client.deleted, c.want) || !slices.Equal(f.writes, []string{"DELETE movie/1"}) {
			t.Errorf("%s: deleted %v, wrote %v", name, client.deleted, f.writes)
		}
	}
}

func TestDropsWhatIsOnItsWayForARemovedTitle(t *testing.T) {
	t.Parallel()
	h, f, _ := aRemovable(t, obj{"hasFile": false}, nil)
	f.history = nil
	f.queue = []obj{{"id": 30, "movieId": 1, "downloadId": "OWN", "protocol": "torrent", "trackedDownloadState": "importing"}}
	f.onClear = func(string) { f.queue = nil }
	if err := h.noteTorrent(t.Context(), "own", false); err != nil {
		t.Fatal(err)
	}
	if err := h.Remove(t.Context(), kindFilm, 1); !errors.Is(err, ErrRemovingLater) || len(f.writes) > 0 {
		t.Fatalf("wrote %v, %v", f.writes, err)
	}
	f.queue[0]["trackedDownloadState"] = "downloading"
	h.pass(t)
	if len(f.writes) < 2 || !strings.HasPrefix(f.writes[0], "DELETE queue/30?") || f.writes[1] != "DELETE movie/1" {
		t.Errorf("wrote %v", f.writes)
	}
}

func TestOnlyDeletesAFolderOfItsOwn(t *testing.T) {
	t.Parallel()
	for path, others := range map[string]string{
		"/films/":            "/films/Low Tide",
		"/":                  "/films/Low Tide",
		"":                   "/films/Low Tide",
		"/films/Signal Hill": "/films/Signal Hill/Low Tide",
		"/films/Low Tide":    "/films/Low Tide",
	} {
		h, f, client := aRemovable(t, obj{"path": path}, nil)
		f.titles = append(f.titles, filmAt(2, obj{"path": others}))
		if err := h.Remove(t.Context(), kindFilm, 1); !errors.Is(err, ErrSharedFolder) {
			t.Errorf("%q: %v", path, err)
		}
		if len(f.writes) > 0 || len(client.deleted) > 0 || len(h.listed(t)) != 2 || len(h.pending(t)) > 0 {
			t.Errorf("%q: wrote %v, deleted %v", path, f.writes, client.deleted)
		}
	}
}

func TestADryRunRemovesNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(*config.Config)
		want   error
	}{
		"dry_run": {func(c *config.Config) { c.DryRun = true }, ErrDryRun},
		"only":    {func(c *config.Config) { c.Watchlist.Only = config.Values{"tmdb:99"} }, ErrNotLive},
	} {
		h, f, client := aRemovable(t, nil, c.change)
		if err := h.Remove(t.Context(), kindFilm, 1); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if err := h.Unrequest(t.Context(), kindFilm, 1); !errors.Is(err, c.want) {
			t.Errorf("%s, through the API: %v", name, err)
		}
		if len(f.writes) > 0 || len(client.deleted) > 0 || len(h.listed(t)) != 2 || len(h.pending(t)) > 0 {
			t.Errorf("%s: wrote %v, deleted %v", name, f.writes, client.deleted)
		}
	}
}

func TestDoesntSuggestARemovedTitle(t *testing.T) {
	t.Parallel()
	h, _, _ := aRemovable(t, nil, func(c *config.Config) { c.ForYou = true })
	if err := h.Remove(t.Context(), kindFilm, 1); err != nil {
		t.Fatal(err)
	}
	marks, err := h.store.Marks(t.Context())
	if err != nil || len(marks) != 1 || marks[0].ID != "m1" || marks[0].Mark != store.Had {
		t.Errorf("got %+v, %v", marks, err)
	}
}

func TestTakesARequestBack(t *testing.T) {
	t.Parallel()
	h, f, client := aRemovable(t, obj{"tags": []int{}}, nil)
	for range 2 { // it's fine when it's gone already
		if err := h.Unrequest(t.Context(), kindFilm, 1); err != nil {
			t.Fatal(err)
		}
	}
	equal(t, "watchlist", h.listed(t), []string{"m2"})
	h.pass(t)
	if slices.Contains(f.writes, "DELETE movie/1") || len(client.deleted) > 0 {
		t.Errorf("wrote %v, deleted %v", f.writes, client.deleted)
	}
	for _, id := range []int{0, -1} {
		if err := h.Unrequest(t.Context(), kindFilm, id); !errors.Is(err, ErrUnknownTitle) {
			t.Errorf("%d: %v", id, err)
		}
	}
	if err := h.Unrequest(t.Context(), kindShow, 1); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("without Sonarr: %v", err)
	}
}

func TestRemovesAShow(t *testing.T) {
	t.Parallel()
	f := &fakeArr{titles: []obj{series(4, obj{"path": "/tv/Harbour Lights", "tags": []int{}})}, mayErase: true}
	h := newHarness(t, nil, f, []string{"s4", "s2"}, nil)
	if err := h.store.SetReplacing(t.Context(), "series/4", store.Replacing{Kind: kindShow, ID: 4, Known: 4, Looking: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.Remove(t.Context(), kindShow, 4); err != nil {
		t.Fatal(err)
	}
	equal(t, "writes", f.writes, []string{"DELETE series/4"})
	equal(t, "watchlist", h.listed(t), []string{"s2"})
	if swaps, err := h.store.Replacing(t.Context()); err != nil || len(swaps) > 0 {
		t.Errorf("still swaps %v, %v", swaps, err)
	}
}
