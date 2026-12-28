package supervisor

import (
	"errors"
	"slices"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

func TestOffer(t *testing.T) {
	t.Parallel()
	const gb = 1_000_000_000
	free := int64(50 * gb)
	keptFilm := func(id int) obj {
		return movie(id, obj{"tags": []int{}, "hasFile": true, "sizeOnDisk": 6 * gb, "runtime": 100})
	}
	whole := obj{"seasonNumber": 1, "statistics": obj{"totalEpisodeCount": 8, "episodeFileCount": 8, "sizeOnDisk": 12 * gb}}
	part := obj{"seasonNumber": 2, "statistics": obj{"totalEpisodeCount": 8, "episodeFileCount": 1, "sizeOnDisk": gb}}
	r := &fakeArr{roots: []string{"/temp/films", "/films", "/cartoons"}, free: free, titles: []obj{movie(1, nil), keptFilm(2), keptFilm(5), keptFilm(6)}}
	s := &fakeArr{roots: []string{"/temp/series", "/series"}, titles: []obj{
		series(5, obj{"tags": []int{}, "seasons": []obj{whole, part}}), series(6, obj{"tags": []int{}, "seasons": []obj{whole}}),
	}}
	h := newHarness(t, r, s, []string{"m1"}, keeping(t, nil))
	h.pass(t)

	got, err := h.Offer(t.Context(), "x")
	if err != nil || !got.Streams || got.DryRun {
		t.Fatalf("got %+v, error %v", got, err)
	}
	// Movie 1 is on the watchlist, so it's on the page already.
	if len(got.Titles) != 2 || got.Titles[0].Kind != "series" || got.Titles[1].TMDB != 2 {
		t.Fatalf("offered %+v", got.Titles)
	}
	show, film := got.Titles[0], got.Titles[1]
	if show.There || show.Asked || show.KeepsIn != "Series" || show.Room.Needs != 0 {
		t.Errorf("two whole seasons are too few to judge by: %+v", show)
	}
	if !film.There || film.ID != 2 || film.Keeping || film.KeepsIn != "Films" || film.Room.Free == nil || *film.Room.Free != free {
		t.Errorf("film: %+v", film)
	}

	shelves, err := h.readShelves(t.Context(), kindFilm, kindShow)
	if err != nil {
		t.Fatal(err)
	}
	d := film.Details
	d.Runtime = 150
	if room := shelves.room("movie", d, "/films"); room.Needs != 9*gb {
		t.Errorf("a film half as long again needs %d", room.Needs)
	}

	// Keeping a film has nothing to do with Sonarr, so that may be down.
	h.sonarr.broken = map[string]bool{"GET series": true}
	if room := h.roomFor(t.Context(), shelves, TitleStatus{Kind: "movie", KeepsIn: "Films", About: d}); room.Needs != 9*gb || room.Free == nil || *room.Free != free {
		t.Errorf("with Sonarr down, a film takes %+v", room)
	}
	h.sonarr.broken = nil

	// One app down still leaves the other's.
	h.radarr.broken = map[string]bool{"GET movie/lookup": true}
	if got, err := h.Offer(t.Context(), "x"); err == nil || len(got.Titles) != 1 {
		t.Errorf("with Radarr down: %+v, error %v", got.Titles, err)
	}
}

func TestStreamAndUndo(t *testing.T) {
	t.Parallel()
	r := &fakeArr{}
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	h.pass(t)
	asked := func() bool {
		t.Helper()
		got, err := h.Offer(t.Context(), "x")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(got.Titles, func(o Offer) bool { return o.TMDB == 2 })
		return i >= 0 && got.Titles[i].Asked
	}
	watchlist := func() int {
		t.Helper()
		items, err := h.plex.Watchlist(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	if asked() {
		t.Error("asked for before anyone did")
	}
	if err := h.Stream(t.Context(), "movie", 2); err != nil || !asked() || watchlist() != 2 {
		t.Errorf("after picking it: error %v, asked %v, %d on the watchlist", err, asked(), watchlist())
	}
	if err := h.Undo(t.Context(), "movie", 2); err != nil || asked() || watchlist() != 1 {
		t.Errorf("after undoing it: error %v, asked %v, %d on the watchlist", err, asked(), watchlist())
	}
	if err := h.Undo(t.Context(), "series", 9); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("undoing what was never found: %v", err)
	}
}

func TestKeepNew(t *testing.T) {
	t.Parallel()
	r, s := &fakeArr{adds: true, roots: []string{"/temp/films", "/films", "/cartoons"}}, &fakeArr{roots: []string{"/temp/series", "/series"}}
	h := newHarness(t, r, s, nil, keeping(t, nil))
	if _, err := h.Offer(t.Context(), "x"); err != nil {
		t.Fatal(err)
	}
	if err := h.KeepNew(t.Context(), "movie", 2); !errors.Is(err, ErrNowhereToKeep) {
		t.Errorf("before a pass has found the folders: %v", err)
	}
	h.pass(t)
	if err := h.KeepNew(t.Context(), "movie", 2); err != nil {
		t.Fatal(err)
	}
	b := r.sent(t, "tmdbId", 2.0)
	if tags, ok := b["tags"].([]any); !ok || len(tags) != 0 || b["rootFolderPath"] != "/films" || b["qualityProfileId"] != 1.0 || b["monitored"] != false {
		t.Errorf("sent %v", b)
	}
	keeping := func() bool {
		t.Helper()
		got, err := h.Offer(t.Context(), "x")
		i := slices.IndexFunc(got.Titles, func(o Offer) bool { return o.TMDB == 2 })
		if err != nil || i < 0 {
			t.Fatal(got, err)
		}
		page, err := h.Kept(t.Context(), "movie", got.Titles[i].ID)
		if err != nil || !page.Kept {
			t.Fatal(page, err)
		}
		if !got.Titles[i].There || got.Titles[i].Keeping != page.Keeping {
			t.Errorf("the search says %+v and the page %v", got.Titles[i], page.Keeping)
		}
		return page.Keeping
	}
	if !keeping() {
		t.Error("in the library before anything was downloaded")
	}
	if err := h.KeepNew(t.Context(), "movie", 2); !errors.Is(err, ErrHaveIt) {
		t.Errorf("a second time: %v", err)
	}
	h.pass(t)
	r.sent(t, "name", "MoviesSearch")
	if slices.ContainsFunc(r.writes, func(w string) bool { return w == "DELETE movie/2" }) {
		t.Error("removed it for not being on the watchlist")
	}
	if keeps, err := h.store.Keeps(t.Context()); err != nil || len(keeps) != 0 {
		t.Errorf("still to keep: %v, error %v", keeps, err)
	}
	if !keeping() {
		t.Error("in the library when it was only handed over")
	}
	r.titles = []obj{movie(2, obj{"tags": []int{}, "hasFile": true})}
	if keeping() {
		t.Error("still keeping it once it was downloaded")
	}
	if _, err := h.Kept(t.Context(), "movie", 9); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("a film that isn't there: %v", err)
	}
}

func TestDryRunPicksNothing(t *testing.T) {
	t.Parallel()
	r := &fakeArr{}
	h := newHarness(t, r, nil, nil, func(c *config.Config) { c.DryRun = true })
	if _, err := h.Offer(t.Context(), "x"); err != nil {
		t.Fatal(err)
	}
	for name, do := range map[string]error{
		"stream": h.Stream(t.Context(), "movie", 2), "keep": h.KeepNew(t.Context(), "movie", 2), "undo": h.Undo(t.Context(), "movie", 2),
	} {
		if !errors.Is(do, ErrDryRun) {
			t.Errorf("%s: %v", name, do)
		}
	}
	if len(r.writes) != 0 {
		t.Errorf("wrote %v", r.writes)
	}
}
