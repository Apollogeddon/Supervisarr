package supervisor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// everyRequest runs ask with each of its requests refused in turn, and with each table gone.
func everyRequest(t *testing.T, tables []string, set func(t *testing.T) *harness, ask func(ctx context.Context, h *harness) error, check func(t *testing.T, h *harness, err error)) {
	t.Helper()
	failed := 0
	try := func(how string, at int) bool {
		h := set(t)
		w := &wrong{how: how, at: at}
		h.through(t, w)
		var err error
		if at == 0 {
			w.table(how, how+"_lost")
			err = ask(t.Context(), h)
		} else if !w.during(func(ctx context.Context) { err = ask(ctx, h) }) {
			if err != nil {
				t.Errorf("with nothing wrong: %v", err)
			}
			return false
		}
		if check(t, h, err); t.Failed() {
			t.Fatalf("%s, request %d, %s", how, at, w.where)
		}
		failed++
		return true
	}
	for at := 1; try(refused, at); at++ {
	}
	for _, table := range tables {
		try(table, 0)
	}
	if failed == 0 {
		t.Error("nothing went wrong")
	}
}

// unharmed checks that nothing was removed from an app or the client.
func unharmed(t *testing.T, h *harness, client *fakeTorrents) {
	t.Helper()
	for _, a := range []*fakeArr{h.radarr, h.sonarr} {
		if a == nil {
			continue
		}
		for _, w := range a.writes {
			if strings.HasPrefix(w, "DELETE") {
				t.Errorf("wrote %s", w)
			}
		}
	}
	if len(client.deleted) > 0 {
		t.Errorf("deleted %v", client.deleted)
	}
}

// both is a Radarr and a Sonarr that a torrent of supervisarr's could have been for, though nothing came from it.
func both(t *testing.T, kind string) (*harness, *fakeTorrents) {
	t.Helper()
	client := &fakeTorrents{more: map[string][]obj{"abc": lists(0.5, "x.mkv")}}
	imported := func(id string) obj {
		return obj{"eventType": "downloadFolderImported", "movieId": 1, "seriesId": 1, "episodeId": 1, "downloadId": id, "date": testNow.Add(-48 * time.Hour)}
	}
	r := &fakeArr{titles: []obj{movie(1, obj{"hasFile": kind == kindFilm, "movieFile": obj{"id": 5}})}, files: []obj{{"id": 5, "dateAdded": "2020-01-01T00:00:00Z"}}, others: []obj{imported("ABC")}}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, obj{"hasFile": kind == kindShow, "episodeFileId": 5})}, files: r.files, others: r.others}
	if kind == kindFilm {
		r.others = nil
	} else {
		s.others = nil
	}
	h := newHarness(t, r, s, nil, withTorrents(client.serve(t)))
	if err := h.noteTorrent(t.Context(), "abc", false); err != nil {
		t.Fatal(err)
	}
	return h, client
}

// guardTables are what says whether a torrent may go.
var guardTables = []string{"searches", "replacing", "packs"}

// Whatever can't be read could have been the reason to keep a torrent.
func TestKeepsATorrentWhenItCantTell(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{kindFilm, kindShow} {
		client := map[*harness]*fakeTorrents{}
		set := func(t *testing.T) *harness {
			h, c := both(t, kind)
			client[h] = c
			return h
		}
		t.Run("given up on/"+kind, func(t *testing.T) {
			goes := false
			everyRequest(t, guardTables, set, func(ctx context.Context, h *harness) error {
				stays, err := h.mustStay(ctx, kind, 1, "abc")
				goes = goes || err == nil && !stays
				return err
			}, func(t *testing.T, _ *harness, err error) {
				if err == nil {
					t.Error("no error")
				}
			})
			if !goes {
				t.Error("with nothing wrong it stays, so none of this says anything")
			}
		})
		t.Run("dropped/"+kind, func(t *testing.T) {
			everyRequest(t, guardTables, set, func(ctx context.Context, h *harness) error {
				return h.drop(ctx, kind, 1, arr.Download{QueueID: 3, Hash: "abc"})
			}, func(t *testing.T, h *harness, err error) {
				if err == nil {
					t.Error("no error")
				}
				unharmed(t, h, client[h])
			})
		})
		t.Run("left over/"+kind, func(t *testing.T) {
			goes, done := false, false
			everyRequest(t, guardTables, set, func(ctx context.Context, h *harness) (err error) {
				done, err = h.dropUnused(ctx, leftover{kind: kind, title: "M", hash: "abc", name: "abc", key: "x"}, func(ours time.Time) (bool, error) { return h.untraced(ctx, kind, 1, ours) })
				goes = goes || done && err == nil && len(client[h].deleted) == 1
				return err
			}, func(t *testing.T, h *harness, err error) {
				if err == nil || done {
					t.Errorf("done %v, error %v", done, err)
				}
				unharmed(t, h, client[h])
			})
			if !goes {
				t.Error("with nothing wrong it stays, so none of this says anything")
			}
		})
		t.Run("in use/"+kind, func(t *testing.T) {
			everyRequest(t, guardTables, set, func(ctx context.Context, h *harness) error {
				used, err := h.inUse(ctx, "abc")
				if used && err == nil {
					return errors.New("in use")
				}
				return err
			}, func(t *testing.T, _ *harness, err error) {
				if err == nil {
					t.Error("nothing plays from it, for sure")
				}
			})
		})
	}
}

// Each of these is reason enough by itself.
func TestReasonsToKeepATorrent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	swap := func(h *harness, kind string, r store.Replacing) error {
		r.Kind, r.ID = kind, 9
		return h.store.SetReplacing(ctx, kind+"/9", r)
	}
	for name, c := range map[string]struct {
		do func(t *testing.T, h *harness) error
		// late is whether it only counts for one that is left over, or only for one that is given up on.
		left, given bool
	}{
		"its client had it before": {do: func(t *testing.T, h *harness) error { return h.noteTorrent(ctx, "ABC", true) }},
		"an app is importing from it": {do: func(t *testing.T, h *harness) error {
			return h.takes(ctx, "ABC", nil)
		}},
		"a film came from it": {do: func(t *testing.T, h *harness) error {
			h.radarr.titles = []obj{movie(1, obj{"hasFile": true, "movieFile": obj{"id": 5}})}
			h.radarr.others = []obj{{"eventType": "downloadFolderImported", "movieId": 1, "downloadId": "ABC", "date": testNow}}
			h.radarr.history = h.radarr.others
			return nil
		}},
		"an episode came from it": {do: func(t *testing.T, h *harness) error {
			h.sonarr.episodes = []obj{episode(1, obj{"hasFile": true, "episodeFileId": 5})}
			h.sonarr.history = []obj{importedEvent(1, "ABC")}
			h.sonarr.others = nil
			return nil
		}},
		"an episode of long ago is from it": {do: func(t *testing.T, h *harness) error {
			h.sonarr.episodes = []obj{episode(1, obj{"hasFile": true, "episodeFileId": 5})}
			h.sonarr.history = []obj{with(importedEvent(1, "ABC"), obj{"date": "2020-01-01T00:00:00Z"})}
			h.sonarr.others = nil
			return nil
		}},
		"its film has a file from who knows where": {do: func(t *testing.T, h *harness) error {
			h.radarr.files = []obj{{"id": 5, "dateAdded": testNow.Add(time.Hour)}}
			h.client(t).more["abc"] = lists(1, "x.mkv")
			return nil
		}},
		"another title has it as a pack": {do: func(t *testing.T, h *harness) error {
			return h.store.KeepPack(ctx, "series/4", store.Pack{Hash: "ABC", Name: "x", Path: "/x"})
		}},
		"a swap that can't be read has it": {do: func(t *testing.T, h *harness) error {
			(&living{harness: h}).spoil(t, "series/8", `{"Parts": "abc"}`)
			return nil
		}},
		"a swap that can't be read may have it": {do: func(t *testing.T, h *harness) error {
			(&living{harness: h}).spoil(t, "series/8", `{"Parts": [{"Ha`)
			return nil
		}},
		"another swap waits for it": {left: true, do: func(t *testing.T, h *harness) error {
			return swap(h, kindShow, store.Replacing{Parts: []store.Part{{Hash: "ABC"}}})
		}},
		"another swap may have to put it back": {left: true, do: func(t *testing.T, h *harness) error {
			return swap(h, kindShow, store.Replacing{Parts: []store.Part{{Hash: "x", Moving: []store.Moving{{Hash: "ABC", State: store.Checked}}}}})
		}},
		"Radarr is still at it": {left: true, do: func(t *testing.T, h *harness) error {
			h.radarr.queue = []obj{{"id": 1, "movieId": 1, "downloadId": "ABC"}}
			return nil
		}},
		"Sonarr is still at it": {left: true, do: func(t *testing.T, h *harness) error {
			h.sonarr.queue = []obj{onItsWay(1, 1, "ABC", "x")}
			return nil
		}},
		"the client doesn't have it": {given: true, do: func(t *testing.T, h *harness) error {
			h.client(t).more, h.client(t).gone = nil, true
			h.radarr.files = []obj{{"id": 5}}
			return nil
		}},
		"Radarr forgot the title": {given: true, do: func(t *testing.T, h *harness) error {
			h.radarr.titles = []obj{}
			h.client(t).more["abc"] = lists(1, "x.mkv")
			return nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, way := range []string{"given up on", "left over"} {
				if c.left && way == "given up on" || c.given && way == "left over" {
					continue
				}
				h, client := both(t, kindFilm)
				if err := c.do(t, h); err != nil {
					t.Fatal(err)
				}
				if way == "given up on" {
					stays, err := h.mustStay(ctx, kindFilm, 1, "abc")
					if !stays || err != nil {
						t.Errorf("%s: it stays %v, %v", way, stays, err)
					}
					if err := h.drop(ctx, kindFilm, 1, arr.Download{QueueID: 3, Hash: "abc"}); err != nil {
						t.Error(err)
					}
					equal(t, "writes", h.radarr.writes, []string{"DELETE queue/3" + dropQuery})
					continue
				}
				_, err := h.dropUnused(ctx, leftover{kind: kindFilm, title: "M", hash: "abc", name: "abc", key: "x"}, func(ours time.Time) (bool, error) { return h.untraced(ctx, kindFilm, 1, ours) })
				if err != nil {
					t.Errorf("%s: %v", way, err)
				}
				unharmed(t, h, client)
			}
		})
	}
	t.Run("none", func(t *testing.T) {
		h, client := both(t, kindFilm)
		if err := h.drop(ctx, kindFilm, 1, arr.Download{QueueID: 3, Hash: "abc"}); err != nil {
			t.Error(err)
		}
		if len(h.radarr.writes) != 1 || !strings.Contains(h.radarr.writes[0], "removeFromClient=true") {
			t.Errorf("wrote %v", h.radarr.writes)
		}
		if at, err := h.store.LastSearch(ctx, droppedKey("abc")); err != nil || at.IsZero() {
			t.Errorf("no note of it: %v, %v", at, err)
		}
		h.cfg.DryRun = true
		left := leftover{kind: kindFilm, title: "M", hash: "abc", name: "abc", key: "x"}
		no := func(time.Time) (bool, error) { return false, nil }
		if _, err := h.dropUnused(ctx, left, no); err != nil || len(client.deleted) > 0 {
			t.Errorf("a dry run deleted %v, %v", client.deleted, err)
		}
	})
}

// Nothing is wrong with these but whose they are.
func TestRemovesOnlyWhatItBrought(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, c := range map[string]struct {
		note func(h *harness) error
		goes bool
	}{
		"brought by supervisarr":    {func(h *harness) error { return h.noteTorrent(ctx, "abc", false) }, true},
		"in the client before":      {func(h *harness) error { return h.noteTorrent(ctx, "abc", true) }, false},
		"nothing is known about it": {func(h *harness) error { return h.store.ForgetSearches(ctx, newKey("abc"), hadKey("abc")) }, false},
		"only that it was once gone": {func(h *harness) error {
			return errors.Join(h.store.ForgetSearches(ctx, newKey("abc")), h.store.SetSearched(ctx, droppedKey("abc"), testNow))
		}, false},
	} {
		h, client := both(t, kindFilm)
		if err := c.note(h); err != nil {
			t.Fatal(err)
		}
		left := leftover{kind: kindFilm, title: "M", hash: "abc", name: "abc", key: "x"}
		done, err := h.dropUnused(ctx, left, func(time.Time) (bool, error) { return false, nil })
		if !done || err != nil || (len(client.deleted) > 0) != c.goes {
			t.Errorf("%s: settled %v, deleted %v, %v", name, done, client.deleted, err)
		}
	}
}

// client is the torrent client of a harness.
func (h *harness) client(t *testing.T) *fakeTorrents {
	t.Helper()
	f, _ := fakeClients.Load(h.cfg.TorrentClient.URL)
	client, ok := f.(*fakeTorrents)
	if !ok {
		t.Fatal("no torrent client")
	}
	return client
}

func TestDropsFromUsenet(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		q      arr.Download
		titles []obj
		others []obj
		remove bool
	}{
		"nothing came from it":     {q: arr.Download{QueueID: 3, Hash: "nzb", Protocol: "usenet"}, titles: []obj{movie(1, nil)}, remove: true},
		"the film did":             {q: arr.Download{QueueID: 3, Hash: "nzb", Protocol: "usenet"}, titles: []obj{movie(1, nil)}, others: []obj{{"eventType": "downloadFolderImported", "movieId": 1, "downloadId": "nzb", "date": testNow}}},
		"the title is gone":        {q: arr.Download{QueueID: 3, Hash: "nzb", Protocol: "usenet"}, titles: []obj{}},
		"it is being imported":     {q: arr.Download{QueueID: 3, Hash: "nzb", Protocol: "usenet", State: "importing"}, titles: []obj{movie(1, nil)}},
		"nobody knows its torrent": {q: arr.Download{QueueID: 3}, titles: []obj{movie(1, nil)}},
	} {
		t.Run(name, func(t *testing.T) {
			r := &fakeArr{titles: c.titles, others: c.others}
			h := newHarness(t, r, nil, nil, nil)
			if err := h.drop(t.Context(), kindFilm, 1, c.q); err != nil {
				t.Fatal(err)
			}
			if want := fmt.Sprintf("removeFromClient=%v", c.remove); len(r.writes) != 1 || !strings.Contains(r.writes[0], want) {
				t.Errorf("wrote %v, want %s", r.writes, want)
			}
		})
	}
}

// What reads from the apps says so when one doesn't answer, and changes nothing.
func TestSaysWhenAnAppDoesntAnswer(t *testing.T) {
	t.Parallel()
	client := map[*harness]*fakeTorrents{}
	set := func(t *testing.T) *harness {
		torrents, s := inUse()
		s.queue = []obj{with(onItsWay(1, 4, "ABC", "s1"), nil)}
		s.history = append(s.history, grabbedEvent(4, "ABC", "s1"))
		s.files = []obj{{"id": 1}, {"id": 2}, {"id": 3}}
		r := &fakeArr{
			titles: []obj{movie(1, obj{"hasFile": true, "movieFile": obj{"id": 5}}), movie(2, nil), movie(3, nil)}, files: []obj{{"id": 5}},
			queue: []obj{{"id": 9, "movieId": 2, "downloadId": "DEF", "title": "x"}},
		}
		torrents.files[1]["progress"], torrents.files[2]["priority"] = 0.5, 0
		h := newHarness(t, r, s, nil, threeAhead(torrents.serve(t), config.Stream))
		client[h] = torrents
		for hash, show := range map[string]int{"abc": 2, "gone": 2} { // of a show with nothing else in it
			if err := h.store.KeepPack(t.Context(), h.key(t.Context(), kindShow, show), store.Pack{Hash: hash, Name: "s1", Path: "/x"}); err != nil {
				t.Fatal(err)
			}
		}
		return h
	}
	for name, c := range map[string]struct {
		ask    func(ctx context.Context, h *harness) error
		tables []string
	}{
		"copies of a film": {ask: func(ctx context.Context, h *harness) error { _, err := h.copiesOf(ctx, kindFilm, 1); return err }},
		"copies of a film on its way": {ask: func(ctx context.Context, h *harness) error {
			_, err := h.copiesOf(ctx, kindFilm, 2)
			return err
		}},
		"copies of a show":      {ask: func(ctx context.Context, h *harness) error { _, err := h.copiesOf(ctx, kindShow, 1); return err }, tables: []string{"against"}},
		"a film's download":     {ask: func(ctx context.Context, h *harness) error { _, err := h.item(ctx, kindFilm, 2, 0); return err }},
		"an episode's download": {ask: func(ctx context.Context, h *harness) error { _, err := h.item(ctx, kindShow, 1, 4); return err }, tables: []string{"against", "asks"}},
		"whether a release lacks": {ask: func(ctx context.Context, h *harness) error {
			_, err := h.lacksWanted(ctx, store.Target{Kind: kindShow, ID: 1}, arr.Release{Title: "s1", Hash: "abc", Wanted: []int{5}})
			return err
		}, tables: []string{"swapped", "packs"}},
		"what an episode is for": {ask: func(ctx context.Context, h *harness) error {
			return h.noteLacks(ctx, grabbed{kind: kindShow, id: 1, hash: "abc", name: "s1", wanted: map[int]bool{5: true}})
		}, tables: []string{"swapped"}},
		"a film that waits": {ask: func(ctx context.Context, h *harness) error {
			_, err := h.otherFilmWaits(ctx, grabbed{kind: kindFilm, id: 2, hash: "abc"})
			return err
		}, tables: []string{"packs"}},
		"the files of a new download": {ask: func(ctx context.Context, h *harness) error { _, err := h.newFiles(ctx, "abc"); return err }},
		"fetching all of the packs":   {ask: func(ctx context.Context, h *harness) error { return h.wholeAgain(ctx, 2) }, tables: []string{"packs"}},
		"episodes from a pack": {ask: func(ctx context.Context, h *harness) error {
			_, err := h.fromTorrent(ctx, arr.Series{ID: 1, Details: arr.Details{Title: "S"}}, storePack("s1", "/x"), map[int]string{1: "S S01E01", 2: "S S01E02", 3: "S S01E03"}, map[int]bool{1: true})
			return err
		}, tables: []string{"searches"}},
		"a download in use": {ask: func(ctx context.Context, h *harness) error {
			// Sonarr is still to import another from it.
			return h.clearUnused(ctx, grabbed{kind: kindShow, id: 1, hash: "abc", wanted: map[int]bool{5: true}})
		}, tables: []string{"against"}},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "what an episode is for" {
				h := set(t)
				w := &wrong{t: t, dir: h.dir}
				w.table("swapped", "lost")
				if c.ask(t.Context(), h) == nil {
					t.Error("no error")
				}
				return
			}
			everyRequest(t, c.tables, set, c.ask, func(t *testing.T, h *harness, err error) {
				if err == nil {
					t.Error("no error")
				}
				unharmed(t, h, client[h])
			})
		})
	}
}

// Nothing else is taken for a title that supervisarr looks after.
func TestUnknownTitles(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, obj{"hasFile": true}), movie(5, obj{"tags": []int{}})}}
	s := &fakeArr{titles: []obj{series(1, nil), series(5, obj{"tags": []int{}})}, episodes: sixEpisodes(1)}
	h := newHarness(t, r, s, nil, nil)
	films := newHarness(t, r, nil, nil, nil)
	shows := newHarness(t, nil, s, nil, nil)
	for name, c := range map[string]struct {
		h           *harness
		kind        string
		id, episode int
		want        error
	}{
		"no such film":           {h, kindFilm, 9, 0, ErrUnknownTitle},
		"somebody else's film":   {h, kindFilm, 5, 0, ErrUnknownTitle},
		"no such show":           {h, kindShow, 9, 1, ErrUnknownTitle},
		"somebody else's show":   {h, kindShow, 5, 1, ErrUnknownTitle},
		"no such episode":        {h, kindShow, 1, 99, ErrUnknownTitle},
		"no Radarr":              {shows, kindFilm, 1, 0, ErrUnknownTitle},
		"no Sonarr":              {films, kindShow, 1, 1, ErrUnknownTitle},
		"a kind that isn't one":  {h, "album", 1, 0, ErrUnknownTitle},
		"a film that is there":   {h, kindFilm, 1, 0, ErrNothingToSwap},
		"an episode not on call": {h, kindShow, 1, 2, ErrNothingToSwap},
	} {
		if _, err := c.h.item(t.Context(), c.kind, c.id, c.episode); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if errors.Is(c.want, ErrUnknownTitle) && c.episode != 99 {
			if _, err := c.h.copiesOf(t.Context(), c.kind, c.id); !errors.Is(err, c.want) {
				t.Errorf("copies of %s: %v", name, err)
			}
		}
	}
	if known, err := shows.knows(t.Context(), kindFilm, 1); known || err != nil {
		t.Errorf("without Radarr: %v, %v", known, err)
	}
	if known, err := films.knows(t.Context(), kindShow, 1); known || err != nil {
		t.Errorf("without Sonarr: %v, %v", known, err)
	}
}
