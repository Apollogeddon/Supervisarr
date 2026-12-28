package supervisor

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/logs"
)

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestAddsWhatIsMissing(t *testing.T) {
	t.Parallel()
	r, s := &fakeArr{}, &fakeArr{}
	newHarness(t, r, s, []string{"m1", "s2"}, nil).pass(t)
	equal(t, "radarr", r.writes, []string{"POST movie"})
	equal(t, "sonarr", s.writes, []string{"POST series"})
	for _, body := range []obj{r.bodies[0], s.bodies[0]} {
		// A monitored title would be fetched by the app itself, whatever the user deleted.
		if body["monitored"] != false || body["qualityProfileId"] != 2.0 || body["rootFolderPath"] != "/tv" {
			t.Errorf("added with %v", body)
		}
	}
	if s.bodies[0]["seasons"] == nil {
		t.Error("Sonarr's lookup result was not sent back whole")
	}
}

func TestLeavesPermanentTitlesAlone(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, obj{"tags": []int{}}), movie(2, obj{"tags": []int{}})}}
	newHarness(t, r, nil, []string{"m1"}, nil).pass(t)
	equal(t, "writes", r.writes, nil)
	equal(t, "searches", r.searches, nil)
}

func TestRemovesWhatLeftTheWatchlist(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, obj{"hasFile": true}), movie(2, obj{"hasFile": true})}}
	s := &fakeArr{titles: []obj{series(10, nil), series(11, nil)}}
	newHarness(t, r, s, []string{"m1", "s10"}, nil).pass(t)
	equal(t, "radarr", r.writes, []string{"DELETE movie/2"})
	equal(t, "sonarr", s.writes, []string{"DELETE series/11"})
}

func TestDoubtfulWatchlistRemovesNothing(t *testing.T) {
	t.Parallel()
	var many []obj
	for i := 1; i <= 20; i++ {
		many = append(many, movie(i, obj{"hasFile": true}))
	}
	for name, watchlist := range map[string][]string{
		"empty": {}, "far shorter": {"m1"}, "unknown title": {"m1", "m2", "m3", "m4", "m5", "m6", "m7", "m8", "m9", "m10", "m0"},
	} {
		t.Run(name, func(t *testing.T) {
			r := &fakeArr{titles: many}
			newHarness(t, r, nil, watchlist, nil).pass(t)
			equal(t, "writes", r.writes, nil)
		})
	}
}

func TestChoosesAMovieRelease(t *testing.T) {
	t.Parallel()
	rejected := with(release("cam", 900), obj{"approved": false})
	for name, tc := range map[string]struct {
		found []obj
		want  []string
	}{
		"best with enough seeders":  {[]obj{release("best", 10), release("popular", 900)}, []string{"best"}},
		"best has too few":          {[]obj{release("best", 2), release("popular", 900)}, []string{"popular"}},
		"all have too few":          {[]obj{release("best", 1), release("unknown", nil), release("more", 5)}, []string{"more"}},
		"rejected by the profile":   {[]obj{rejected}, nil},
		"grab fails, next is tried": {[]obj{release("refused", 50), release("next", 50)}, []string{"refused", "next"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := &fakeArr{titles: []obj{movie(1, nil)}, single: map[string][]obj{"movie": tc.found}, refuse: map[string]bool{"refused": true}}
			newHarness(t, r, nil, []string{"m1"}, nil).pass(t)
			equal(t, "grabs", r.grabs, tc.want)
		})
	}
}

func TestSkipsMoviesThatNeedNoSearch(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]*fakeArr{
		"has a file":     {titles: []obj{movie(1, obj{"hasFile": true})}},
		"not out yet":    {titles: []obj{movie(1, obj{"isAvailable": false})}},
		"already queued": {titles: []obj{movie(1, nil)}, queue: []obj{{"movieId": 1}}},
	} {
		t.Run(name, func(t *testing.T) {
			newHarness(t, r, nil, []string{"m1"}, nil).pass(t)
			equal(t, "searches", r.searches, nil)
		})
	}
}

func TestDeletedMovieStaysDeleted(t *testing.T) {
	t.Parallel()
	r := &fakeArr{
		titles:  []obj{movie(1, obj{"monitored": true})},
		history: []obj{{"eventType": "downloadFolderImported"}},
		single:  map[string][]obj{"movie": {release("a", 50)}},
	}
	newHarness(t, r, nil, []string{"m1"}, nil).pass(t)
	equal(t, "searches", r.searches, nil)
	equal(t, "writes", r.writes, []string{"PUT movie/editor"})
}

func TestFailedDownloadIsNotADeletion(t *testing.T) {
	t.Parallel()
	r := &fakeArr{
		titles:  []obj{movie(1, nil)},
		history: []obj{{"eventType": "grabbed"}, {"eventType": "downloadFailed"}},
		single:  map[string][]obj{"movie": {release("a", 50)}},
	}
	newHarness(t, r, nil, []string{"m1"}, nil).pass(t)
	equal(t, "grabs", r.grabs, []string{"a"})
}

func TestWaitsBeforeSearchingAgain(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, nil)}}
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {5 * time.Minute, 1}, {retryAfter, 2}} {
		h.clock = h.clock.Add(step.after)
		h.pass(t)
		if len(r.searches) != step.want {
			t.Fatalf("after %s: %d searches, want %d", step.after, len(r.searches), step.want)
		}
	}
}

func TestNewEpisodeIsRetriedSooner(t *testing.T) {
	t.Parallel()
	aired := testNow.Add(-time.Hour).Format(time.RFC3339)
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, obj{"airDateUtc": aired})}}
	h := newHarness(t, nil, s, []string{"s1"}, nil)
	h.pass(t)
	h.clock = h.clock.Add(time.Hour)
	h.pass(t)
	if len(s.searches) != 2 {
		t.Errorf("%d searches, want 2", len(s.searches))
	}
}

func TestWhenToSearchAgainCanBeSet(t *testing.T) {
	t.Parallel()
	aired := testNow.Add(-time.Hour).Format(time.RFC3339)
	r := &fakeArr{titles: []obj{movie(1, nil)}}
	s := &fakeArr{titles: []obj{series(1, nil)}, episodes: []obj{episode(1, obj{"airDateUtc": aired})}}
	h := newHarness(t, r, s, []string{"m1", "s1"}, func(c *config.Config) {
		c.Releases.RetryAfter, c.Releases.RetryNew = 12*time.Hour, 3*time.Hour
	})
	for _, step := range []struct {
		after      time.Duration
		films, eps int
	}{{0, 1, 1}, {2 * time.Hour, 1, 1}, {time.Hour, 1, 2}, {4 * time.Hour, 1, 3}, {5 * time.Hour, 2, 4}} {
		h.clock = h.clock.Add(step.after)
		h.pass(t)
		if len(r.searches) != step.films || len(s.searches) != step.eps {
			t.Fatalf("after another %s: %d film and %d episode searches, want %d and %d", step.after, len(r.searches), len(s.searches), step.films, step.eps)
		}
	}
}

func TestFetchesShows(t *testing.T) {
	t.Parallel()
	two := []obj{episode(1, nil), episode(2, nil)}
	three := []obj{episode(1, nil), episode(2, nil), episode(3, nil)}
	hadFirst := []obj{{"episodeId": 1, "eventType": "episodeFileDeleted"}}
	for name, tc := range map[string]struct {
		fake fakeArr
		want []string
	}{
		"seeded pack before episodes": {fakeArr{episodes: two, season: []obj{release("e1", 50, 1), pack("pack", 50, 1, 2)}}, []string{"pack"}},
		"seeded episodes before a weak pack": {
			fakeArr{episodes: two, season: []obj{pack("pack", 1, 1, 2), release("e1", 50, 1), release("e2", 50, 2)}}, []string{"e1", "e2"},
		},
		"episode the season search missed": {
			fakeArr{episodes: two, season: []obj{release("e1", 50, 1)}, single: map[string][]obj{"2": {release("e2", 50, 2)}}}, []string{"e1", "e2"},
		},
		"deleted episode stays deleted": {
			fakeArr{episodes: two, history: hadFirst, single: map[string][]obj{"1": {release("e1", 50, 1)}, "2": {release("e2", 50, 2)}}}, []string{"e2"},
		},
		"pack would bring back a deleted episode": {
			fakeArr{episodes: three, history: hadFirst, season: []obj{pack("pack", 50, 1, 2, 3), release("e2", 50, 2), release("e3", 50, 3)}},
			[]string{"e2", "e3"},
		},
		"nothing to fetch": {
			fakeArr{episodes: []obj{
				episode(1, obj{"airDateUtc": "2999-01-01T00:00:00Z"}), episode(2, obj{"seasonNumber": 0}),
				episode(3, obj{"hasFile": true}), episode(4, obj{"airDateUtc": nil}),
			}}, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := &tc.fake
			s.titles = []obj{series(1, nil)}
			newHarness(t, nil, s, []string{"s1"}, nil).pass(t)
			equal(t, "grabs", s.grabs, tc.want)
		})
	}
}

func TestDownloadMode(t *testing.T) {
	t.Parallel()
	var ten []obj
	single := map[string][]obj{}
	for i := 1; i <= 10; i++ {
		ten = append(ten, episode(i, nil))
		single[fmt.Sprint(i)] = []obj{release(fmt.Sprintf("e%d", i), 50, i)}
	}
	all := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	download := func(c *config.Config) { c.Watchlist.Mode = config.Download }

	t.Run("fetches a few episodes, not the pack", func(t *testing.T) {
		s := &fakeArr{titles: []obj{series(1, nil)}, episodes: ten, single: single, season: []obj{pack("pack", 50, all...)}, free: 1e12}
		newHarness(t, nil, s, []string{"s1"}, download).pass(t)
		equal(t, "grabs", s.grabs, []string{"e1", "e2", "e3"})
	})
	t.Run("takes the pack when it needs most of the season", func(t *testing.T) {
		s := &fakeArr{titles: []obj{series(1, nil)}, episodes: ten[:5], season: []obj{pack("pack", 50, 1, 2, 3, 4, 5)}, free: 1e12}
		newHarness(t, nil, s, []string{"s1"}, download).pass(t)
		equal(t, "grabs", s.grabs, []string{"pack"})
	})
	t.Run("moves on as episodes are deleted", func(t *testing.T) {
		s := &fakeArr{
			titles: []obj{series(1, nil)}, episodes: ten, single: single, free: 1e12,
			history: []obj{{"episodeId": 1, "eventType": "downloadFolderImported"}},
		}
		newHarness(t, nil, s, []string{"s1"}, download).pass(t)
		equal(t, "grabs", s.grabs, []string{"e2", "e3", "e4"})
	})
	t.Run("waits for free space", func(t *testing.T) {
		s := &fakeArr{titles: []obj{series(1, nil)}, episodes: ten, single: single, free: 1e9}
		newHarness(t, nil, s, []string{"s1"}, download).pass(t)
		equal(t, "searches", s.searches, nil)
	})
}

func TestNewestTitleGoesFirst(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, obj{"added": "2026-01-01T00:00:00Z"}), movie(2, obj{"added": "2026-05-01T00:00:00Z"})}}
	newHarness(t, r, nil, []string{"m1", "m2"}, nil).pass(t)
	equal(t, "searches", r.searches, []string{"movieId=2", "movieId=1"})
}

func TestDryRunChangesNothing(t *testing.T) {
	t.Parallel()
	r := &fakeArr{
		titles: []obj{movie(1, nil), movie(2, nil)},
		single: map[string][]obj{"movie": {release("a", 50)}},
	}
	s := &fakeArr{noTag: true}
	h := newHarness(t, r, s, []string{"m1", "s3"}, func(c *config.Config) { c.DryRun = true })
	h.pass(t)
	h.pass(t) // reports nothing new
	for _, f := range []*fakeArr{r, s} {
		equal(t, "writes", f.writes, nil)
		equal(t, "grabs", f.grabs, nil)
	}
	decisions, err := h.store.Decisions(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range decisions {
		if !d.DryRun {
			t.Errorf("%s is not marked as a dry run", d.Action)
		}
		got = append(got, d.Action+" "+d.Title)
	}
	equal(t, "decisions", got, []string{"grab M", "remove movie M", "add show s3"})

	// Going live must not wait out the dry run's searches.
	h.cfg.DryRun = false
	h.pass(t)
	equal(t, "grabs once live", r.grabs, []string{"a"})
}

// The Logs page has decisions from the database, so the log it keeps only has those that never got there.
func TestDecisionsAreNotKeptTwice(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, nil, nil, nil)
	kept, err := logs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = kept.Close() }()
	h.log = slog.New(kept.Handler())
	for want := range 2 {
		if err := h.act(t.Context(), "add movie", kindFilm, "Pell", "why", nil); err != nil {
			t.Fatal(err)
		}
		var n int
		for _, line := range kept.Lines() {
			if line.Text == "add movie" {
				n++
			}
		}
		if n != want {
			t.Errorf("kept %d times, want %d", n, want)
		}
		_ = h.store.Close() // so that the next can't be recorded
	}
}

func TestSlowSeasonSearchFallsBackToEpisodes(t *testing.T) {
	t.Parallel()
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil), episode(2, nil)}, slow: true,
		single: map[string][]obj{"1": {release("e1", 50, 1)}, "2": {release("e2", 50, 2)}},
	}
	newHarness(t, nil, s, []string{"s1"}, nil).pass(t)
	equal(t, "grabs", s.grabs, []string{"e1", "e2"})
}

func TestFailedReleaseIsTriedOnce(t *testing.T) {
	t.Parallel()
	bad := release("refused", 50, 1)
	s := &fakeArr{
		titles: []obj{series(1, nil)}, episodes: []obj{episode(1, nil), episode(2, nil)}, refuse: map[string]bool{"refused": true},
		season: []obj{bad}, single: map[string][]obj{"1": {bad}, "2": {release("e2", 50, 2)}},
	}
	newHarness(t, nil, s, []string{"s1"}, nil).pass(t)
	equal(t, "grabs", s.grabs, []string{"refused", "e2"})
}
