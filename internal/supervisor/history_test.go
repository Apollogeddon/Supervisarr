package supervisor

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// watchedSoFar is the history as lines such as "s2 3/6".
func (h *harness) watchedSoFar(t *testing.T) (out []string) {
	t.Helper()
	all, err := h.History(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range all {
		line := v.ID
		if v.Kind == kindShow {
			line += fmt.Sprintf(" %d/%d", v.Seen, v.Of)
		}
		for name, on := range map[string]bool{" ticked": v.Ticked, " gone": v.Gone, " app": v.App != 0, " undated": v.At.IsZero()} {
			if on {
				line += name
			}
		}
		out = append(out, sortedWords(line))
	}
	return out
}

func sortedWords(line string) string {
	words := strings.Fields(line)
	slices.Sort(words[1:])
	return strings.Join(words, " ")
}

func played(show string, season, number, daysAgo int) obj {
	return obj{"accountID": 1, "type": "episode", "grandparentTitle": "Title " + show, "parentIndex": season, "index": number, "viewedAt": lastSeen(daysAgo)}
}

func TestListsWhatWasWatched(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		episodes: map[string][]obj{"s2": someEpisodes("s2", 6), "s5": someEpisodes("s5", 3)},
		held:     []obj{{"ratingKey": "81", "guid": "plex://movie/f1", "type": "movie", "title": "Title f1", "year": 2020, "Media": []obj{{"Part": []obj{{"key": "x"}}}}, "viewCount": 1, "lastViewedAt": lastSeen(9)}, {"ratingKey": "82", "guid": "plex://movie/f2", "type": "movie", "title": "Title f2", "year": 2020}},
		history: []obj{
			{"accountID": 1, "type": "movie", "ratingKey": "81", "title": "Title f1", "originallyAvailableAt": "2020-01-01", "viewedAt": lastSeen(9)},
			{"accountID": 1, "type": "movie", "title": "Title f4", "originallyAvailableAt": "2020-01-01", "viewedAt": lastSeen(3)},
			{"accountID": 1, "type": "movie", "title": "Title f8", "originallyAvailableAt": "2020-01-01", "viewedAt": lastSeen(1500)}, // before what For You learns from
			played("s2", 1, 1, 6), played("s2", 1, 2, 5),
		},
	}
	h := f.harness(t, &fakeArr{}, &fakeArr{}, nil)
	h.refresh(t)
	equal(t, "at first", h.watchedSoFar(t), []string{"f4 gone", "s2 2/6 gone", "f1", "f8 gone"})

	if err := h.SeeTitle(t.Context(), kindShow, "s5", Part{}); err != nil {
		t.Fatal(err)
	}
	all, err := h.History(t.Context())
	if err != nil || len(all) != 5 || all[0].ID != "s5" || !all[0].Ticked || !all[0].CanUndo || all[0].Title != "Title s5" || all[0].Seen != 3 || all[0].Genre != "Drama" || all[0].Score == 0 {
		t.Fatalf("got %+v, %v", all, err)
	}
	if all[2].Year != 2020 || all[4].Genre != "Drama" {
		t.Errorf("knows too little of %+v and %+v", all[2], all[4])
	}
	if all[1].CanUndo || !all[3].CanUndo {
		t.Error("what was only played can be taken back, or what is on the server can't")
	}

	ctx := t.Context()
	if err := errors.Join(h.Unwatch(ctx, kindShow, "s5", Part{Season: 1, Episode: 2})); err != nil {
		t.Fatal(err)
	}
	equal(t, "from an episode on", h.watchedSoFar(t), []string{"s5 1/0 gone ticked", "f4 gone", "s2 2/6 gone", "f1", "f8 gone"})
	if err := errors.Join(h.Unwatch(ctx, kindShow, "s5", Part{}), h.Unwatch(ctx, kindFilm, "f1", Part{})); err != nil {
		t.Fatal(err)
	}
	equal(t, "taken back", h.watchedSoFar(t), []string{"f4 gone", "s2 2/6 gone", "f8 gone"})
	for _, err := range []error{h.Unwatch(ctx, kindFilm, "f4", Part{}), h.Unwatch(ctx, kindFilm, "f9", Part{})} {
		if !errors.Is(err, ErrUnknownTitle) {
			t.Errorf("got %v", err)
		}
	}
	if err := h.tellSeen(ctx, h.onServer.has); err != nil {
		t.Fatal(err)
	}
	h.now = func() time.Time { return testNow.Add(feedEvery) }
	h.refresh(t)
	equal(t, "and stays so, though Plex keeps what was played", h.watchedSoFar(t), []string{"f4 gone", "s2 2/6 gone", "f8 gone"})

	// Played again since.
	f.history = append(f.history, obj{"accountID": 1, "originallyAvailableAt": "2020-01-01", "type": "movie", "ratingKey": "81", "title": "Title f1", "viewedAt": testNow.Add(time.Hour).Unix()})
	h.now = func() time.Time { return testNow.Add(2 * feedEvery) }
	equal(t, "played again", h.watchedSoFar(t), []string{"f1", "f4 gone", "s2 2/6 gone", "f8 gone"})
}

func TestUnwatchesWhatAnAppHas(t *testing.T) {
	t.Parallel()
	f := &ticks{held: []int{3}, account: tickedAt(ago(4), 1, 2), server: tickedAt(ago(2), 3)}
	h := watching(t, f, nil, threeShows(3))
	h.cfg.ForYou.Enabled = true
	h.pass(t)
	h.mark(t, Stretch{Episode: 4, Along: true}, true)
	ctx := t.Context()
	all, err := h.History(ctx)
	if err != nil || len(all) != 1 || all[0].App != 1 || all[0].Seen != 4 || !all[0].CanUndo {
		t.Fatalf("got %+v, %v", all, err)
	}
	id := all[0].ID
	show, parts, err := h.HistoryEpisodes(ctx, id)
	if err != nil || show.App != 1 || len(parts) == 0 || parts[0] != (Part{1, 1}) {
		t.Fatalf("got %+v %v, %v", show, parts, err)
	}
	if err := h.Unwatch(ctx, kindShow, id, Part{Season: 9, Episode: 1}); !errors.Is(err, ErrNoSeason) {
		t.Errorf("got %v", err)
	}
	if err := h.Unwatch(ctx, kindShow, id, Part{Season: 2}); err != nil {
		t.Fatal(err)
	}
	equal(t, "seen", seenOnes(t, h), []string{"1", "2"})
	if all, err = h.History(ctx); err != nil || len(all) != 1 || all[0].Seen != 2 {
		t.Errorf("got %+v, %v", all, err)
	}
	if err := h.Unwatch(ctx, kindShow, id, Part{}); err != nil {
		t.Fatal(err)
	}
	if all, err = h.History(ctx); err != nil || len(all) != 0 {
		t.Errorf("got %+v, %v", all, err)
	}
}

func TestADryRunUnwatchesNothing(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{held: []obj{{"ratingKey": "81", "guid": "plex://movie/f1", "type": "movie", "title": "Title f1", "year": 2020, "Media": []obj{{"Part": []obj{{"key": "x"}}}}, "viewCount": 1, "lastViewedAt": lastSeen(9)}}}
	h := f.harness(t, &fakeArr{}, nil, func(c *config.Config) { c.DryRun = true })
	if err := h.Unwatch(t.Context(), kindFilm, "f1", Part{}); !errors.Is(err, ErrDryRun) {
		t.Errorf("got %v", err)
	}
	h.now = func() time.Time { return testNow.Add(time.Hour) }
	equal(t, "still there", h.watchedSoFar(t), []string{"f1 ticked"})
}
