package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
)

// finds is both apps, with permanent libraries, after a search and a pass.
func finds(t *testing.T) *harness {
	t.Helper()
	r, s := &fakeArr{adds: true, roots: []string{"/temp/films", "/films", "/cartoons"}}, &fakeArr{adds: true, roots: []string{"/temp/series", "/series"}}
	h := newHarness(t, r, s, nil, keeping(t, nil))
	if _, err := h.Offer(t.Context(), "x"); err != nil {
		t.Fatal(err)
	}
	h.pass(t)
	return h
}

func TestKeepsANewShow(t *testing.T) {
	t.Parallel()
	h := finds(t)
	if err := h.KeepNew(t.Context(), kindShow, 20); err != nil {
		t.Fatal(err)
	}
	b := h.sonarr.sent(t, "tvdbId", 2.0)
	if tags, ok := b["tags"].([]any); !ok || len(tags) != 0 || b["rootFolderPath"] != "/series" {
		t.Errorf("sent %v", b)
	}
	got, err := h.Offer(t.Context(), "x")
	i := slices.IndexFunc(got.Titles, func(o Offer) bool { return o.Kind == kindShow })
	if err != nil || i < 0 || !got.Titles[i].There || !got.Titles[i].Keeping {
		t.Errorf("offers %+v, %v", got.Titles, err)
	}
	if err := h.KeepNew(t.Context(), kindShow, 20); !errors.Is(err, ErrHaveIt) {
		t.Errorf("a second time: %v", err)
	}
	if err := h.KeepNew(t.Context(), kindShow, 21); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("one that no search found: %v", err)
	}
}

// One of supervisarr's isn't offered.
func TestDoesntOfferItsOwnShow(t *testing.T) {
	t.Parallel()
	h := finds(t)
	h.sonarr.titles = []obj{series(2, nil)}
	got, err := h.Offer(t.Context(), "x")
	if err != nil || slices.ContainsFunc(got.Titles, func(o Offer) bool { return o.Kind == kindShow }) {
		t.Errorf("offers %+v, %v", got.Titles, err)
	}
}

func TestSaysWhenAPickGoesWrong(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		do     func(ctx context.Context, h *harness) error
		tables []string
	}{
		"keep a film": {do: func(ctx context.Context, h *harness) error { return h.KeepNew(ctx, kindFilm, 2) }, tables: []string{"keeps", "picks"}},
		"keep a show": {do: func(ctx context.Context, h *harness) error { return h.KeepNew(ctx, kindShow, 20) }},
		"undo":        {do: func(ctx context.Context, h *harness) error { return h.Undo(ctx, kindFilm, 2) }, tables: []string{"picks"}},
		"offer": {do: func(ctx context.Context, h *harness) error {
			_, err := h.Offer(ctx, "x")
			return err
		}, tables: []string{"keeps", "picks"}},
	} {
		t.Run(name, func(t *testing.T) {
			set := func(t *testing.T) *harness {
				h := finds(t)
				if err := h.Stream(t.Context(), kindFilm, 2); err != nil {
					t.Fatal(err)
				}
				return h
			}
			ask := func(ctx context.Context, h *harness) error {
				// A search and a pass before the restart said these.
				h.found = map[titleKey]arr.Details{{kindFilm, 2}: {Title: "Two", TMDB: 2}, {kindShow, 20}: {Title: "Looked up", TMDB: 20, TVDB: 2}}
				h.permanent = map[string]string{"Films": "/films", "Series": "/series"}
				return c.do(ctx, h)
			}
			everyRequest(t, c.tables, set, ask, func(t *testing.T, _ *harness, err error) {
				if err == nil {
					t.Error("no error")
				}
			})
		})
	}
}

// The app may not have the title yet, although it took it.
func TestKeepsOnlyWhatTheAppHas(t *testing.T) {
	t.Parallel()
	h := finds(t)
	h.radarr.adds = false
	if err := h.KeepNew(t.Context(), kindFilm, 2); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("error %v", err)
	}
	if keeps, err := h.store.Keeps(t.Context()); err != nil || len(keeps) > 0 {
		t.Errorf("keeps %v, %v", keeps, err)
	}
}

func TestPosterOfAFind(t *testing.T) {
	t.Parallel()
	h := finds(t)
	if _, err := h.FoundPoster(t.Context(), kindFilm, 99); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("one that no search found: %v", err)
	}
	// An address from an app isn't followed to just anywhere.
	var d arr.Details
	if err := json.Unmarshal([]byte(`{"images": [{"coverType": "poster", "remoteUrl": "http://127.0.0.1/poster.jpg"}]}`), &d); err != nil || d.Poster() == "" {
		t.Fatalf("no poster in %+v, %v", d, err)
	}
	h.found[titleKey{kindFilm, 2}] = d
	if _, err := h.FoundPoster(t.Context(), kindFilm, 2); err == nil || !strings.Contains(err.Error(), "isn't where posters are kept") {
		t.Errorf("error %v", err)
	}
}

func TestNoRoomKnownWhenAnAppIsDown(t *testing.T) {
	t.Parallel()
	h := finds(t)
	h.radarr.broken = map[string]bool{"GET rootfolder": true}
	if room := h.roomFor(t.Context(), TitleStatus{Kind: kindFilm, KeepsIn: "Films"}); room != (Room{}) {
		t.Errorf("room %+v", room)
	}
}

// A dry run says what it would do about a download, a collection and a pack, and leaves them alone.
func TestADryRunLeavesDownloadsAlone(t *testing.T) {
	t.Parallel()
	dry := func(torrents *fakeTorrents, t *testing.T) func(*config.Config) {
		return func(c *config.Config) {
			threeAhead(torrents.serve(t), config.Stream)(c)
			c.DryRun = true
		}
	}
	quiet := func(t *testing.T, a *fakeArr, client *fakeTorrents) {
		t.Helper()
		equal(t, "writes", a.writes, nil)
		equal(t, "grabs", a.grabs, nil)
		equal(t, "deleted", client.deleted, nil)
		if client.calls > 0 {
			t.Errorf("chose files %d times", client.calls)
		}
	}
	t.Run("a film from a collection", func(t *testing.T) {
		torrents, names := twoFilms()
		r := &fakeArr{titles: []obj{movie(1, obj{"title": "One", "qualityProfileId": 2})}, names: names}
		r.queue = []obj{{"id": 5, "downloadId": "ABC", "title": "One.Trilogy.1080p", "outputPath": "/downloads/Films", "trackedDownloadState": "importBlocked"}}
		h := newHarness(t, r, nil, []string{"m1"}, dry(torrents, t))
		if err := h.store.KeepPack(t.Context(), h.key(serverWide(t.Context()), kindFilm, 1), storePack("One.Trilogy.1080p", "/downloads/Films")); err != nil {
			t.Fatal(err)
		}
		h.pass(t)
		quiet(t, r, torrents)
	})
	t.Run("a stalled download", func(t *testing.T) {
		torrents, s := lateEpisode("S01E01.mkv")
		h := newHarness(t, nil, s, []string{"s1"}, dry(torrents, t))
		for range 30 {
			h.pass(t)
			h.clock = h.clock.Add(h.cfg.Releases.StalledAfter / 10)
		}
		h.dropDownload(t, 1)
		quiet(t, s, torrents)
	})
	t.Run("the wrong files", func(t *testing.T) {
		torrents, s := lateEpisode("setup.exe")
		h := newHarness(t, nil, s, []string{"s1"}, dry(torrents, t))
		h.pass(t)
		h.pass(t)
		quiet(t, s, torrents)
	})
}
