package supervisor

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func episodeOf(season, number int, date string) obj {
	return obj{"parentIndex": season, "index": number, "title": "Part", "originallyAvailableAt": date}
}

func TestSuggestion(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{
		watchlist: []string{"s1"}, similar: map[string][]string{"s1": {"s2", "s3", "s4"}}, genres: map[string]string{"s2": "Science Fiction"},
		episodes: map[string][]obj{"s2": {
			episodeOf(0, 1, "2020-01-01"), episodeOf(2, 1, ""), episodeOf(1, 2, testNow.AddDate(0, 0, 9).Format("2006-01-02")), episodeOf(1, 1, "2020-01-01"),
		}},
	}
	h := f.harness(t, nil, &fakeArr{}, nil)
	h.refresh(t)
	got, err := h.Suggestion(t.Context(), kindShow, "s2")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Title s2" || got.Overview != "About s2." || got.Score != 7.9 || got.Certification != "M" || got.Runtime != 50 || !slices.Equal(got.Genres, []string{"Sci-Fi"}) || got.Mark != "" || got.Ready {
		t.Errorf("got %+v", got)
	}
	// In order, without the special.
	var states []State
	for _, s := range got.Seasons {
		for _, e := range s.Episodes {
			states = append(states, e.State)
		}
	}
	if len(got.Seasons) != 2 || got.Seasons[0].Number != 1 || !slices.Equal(states, []State{Later, Unaired, Unaired}) {
		t.Errorf("seasons: %+v", got.Seasons)
	}

	// Looking at a page again asks nothing.
	f.asked = nil
	if _, err := h.Suggestion(t.Context(), kindShow, "s2"); err != nil || len(f.asked) != 0 {
		t.Errorf("asked for %v, %v", f.asked, err)
	}

	if err := h.Dismiss(t.Context(), kindShow, "s2", store.Seen); err != nil {
		t.Fatal(err)
	}
	if got, err := h.Suggestion(t.Context(), kindShow, "s2"); err != nil || got.Mark != store.Seen {
		t.Errorf("after an answer: %q, %v", got.Mark, err)
	}
	if _, err := h.Suggestion(t.Context(), kindShow, "s99"); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("one that isn't suggested: %v", err)
	}

	// The rest is there without the episodes, but not without the title.
	f.broken = "/library/metadata/s3/grandchildren"
	if got, err := h.Suggestion(t.Context(), kindShow, "s3"); err != nil || got.Overview == "" || got.Seasons != nil {
		t.Errorf("without episodes: %+v, %v", got, err)
	}
	f.broken = "/library/metadata/s4"
	if _, err := h.Suggestion(t.Context(), kindShow, "s4"); err == nil {
		t.Error("no error with Plex down")
	}
}

func TestSuggestionThatIsNotLive(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{watchlist: []string{"f1"}, similar: map[string][]string{"f1": {"f2", "f3", "f4"}}}
	h := f.harness(t, &fakeArr{}, nil, func(c *config.Config) { c.Watchlist.Only = []string{"tmdb:3"} })
	h.refresh(t)
	for id, want := range map[string]bool{"f2": true, "f3": false} {
		if got, err := h.Suggestion(t.Context(), kindFilm, id); err != nil || got.NotLive != want || got.Seasons != nil {
			t.Errorf("%s: not live is %v, %v", id, got.NotLive, err)
		}
	}
}

func TestResult(t *testing.T) {
	t.Parallel()
	f := &fakeCatalogue{episodes: map[string][]obj{"s2": {episodeOf(1, 1, "2020-01-01")}}}
	r, s := &fakeArr{titles: []obj{movie(1, nil)}}, &fakeArr{genres: []string{"Science Fiction"}}
	h := f.harness(t, r, s, nil)
	if _, err := h.Result(t.Context(), kindShow, 20); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("before a search: %v", err)
	}
	if _, err := h.Offer(t.Context(), "x"); err != nil {
		t.Fatal(err)
	}
	if got, err := h.Result(t.Context(), kindFilm, 2); err != nil || got.Ours || got.Title != "Looked up" || got.Seasons != nil {
		t.Errorf("a film: %+v, %v", got, err)
	}
	if got, err := h.Result(t.Context(), kindFilm, 1); err != nil || !got.Ours || got.ID != 1 {
		t.Errorf("a film that is supervisarr's: %+v, %v", got, err)
	}

	// Plex doesn't have the show, or can't say.
	f.broken = "/library/search"
	got, err := h.Result(t.Context(), kindShow, 20)
	if err != nil || got.Title != "Looked up" || !slices.Equal(got.Genres, []string{"Sci-Fi"}) || got.Seasons != nil {
		t.Errorf("with Plex down: %+v, %v", got, err)
	}
	if !slices.ContainsFunc(f.asked, func(p string) bool { return strings.HasPrefix(p, "/library/search") }) {
		t.Error("didn't look for the show on Plex")
	}
}

func TestSeasonsOfNothing(t *testing.T) {
	if got := seasonsOf([]plex.Episode{{Season: 0, Number: 3}}, testNow); got != nil {
		t.Errorf("got %+v", got)
	}
}

func TestEpisodeInfo(t *testing.T) {
	t.Parallel()
	rated := with(episodeOf(1, 1, "2020-01-01"), obj{
		"summary": "Plex says so.", "Summary": []obj{{"text": "Another"}}, "rating": 6.0, "ratingImage": "imdb://image.rating",
		"Rating": []obj{{"image": "imdb://image.rating", "value": 6.0}, {"image": "themoviedb://image.rating", "value": 8.2}},
	})
	alone := with(episodeOf(1, 2, "2020-01-08"), obj{"summary": "Only Plex.", "rating": 7.4, "ratingImage": "themoviedb://image.rating"})
	f := &fakeCatalogue{episodes: map[string][]obj{"s2": {rated, alone}}}
	ep := func(id, number int, overview string) obj {
		return obj{"id": id, "seasonNumber": 1, "episodeNumber": number, "overview": overview}
	}
	s := &fakeArr{
		titles:   []obj{series(1, obj{"title": "Title s2", "tvdbId": 2}), series(5, obj{"title": "Title s2", "tvdbId": 77})},
		episodes: []obj{ep(11, 1, "Sonarr says so."), ep(12, 2, ""), ep(13, 3, "Not on Plex.")},
	}
	h := f.harness(t, nil, s, nil)
	for _, c := range []struct {
		series, episode int
		want            EpisodeInfo
		err             error
	}{
		{1, 11, EpisodeInfo{"Sonarr says so.", 8.2}, nil},
		{1, 12, EpisodeInfo{"Only Plex.", 7.4}, nil},
		{1, 13, EpisodeInfo{"Not on Plex.", 0}, nil},
		{5, 11, EpisodeInfo{"Sonarr says so.", 0}, nil}, // a show that Plex lacks
		{1, 99, EpisodeInfo{}, ErrUnknownTitle},
		{9, 11, EpisodeInfo{}, ErrUnknownTitle},
	} {
		got, err := h.EpisodeInfo(t.Context(), c.series, c.episode)
		if !errors.Is(err, c.err) || err == nil && got != c.want {
			t.Errorf("%d of %d: %+v, %v", c.episode, c.series, got, err)
		}
	}
	if got, err := h.PlexEpisodeInfo(t.Context(), "s2", 1, 1); err != nil || got != (EpisodeInfo{"Plex says so.", 8.2}) {
		t.Errorf("on Plex: %+v, %v", got, err)
	}
	if _, err := h.PlexEpisodeInfo(t.Context(), "s2", 4, 1); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("an episode that Plex lacks: %v", err)
	}

	// The description is worth having without the rating.
	h = f.harness(t, nil, s, nil)
	f.broken = "/library/search"
	if got, err := h.EpisodeInfo(t.Context(), 1, 11); err != nil || got != (EpisodeInfo{"Sonarr says so.", 0}) {
		t.Errorf("with Plex down: %+v, %v", got, err)
	}
}
