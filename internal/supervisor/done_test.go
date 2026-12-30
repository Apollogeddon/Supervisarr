package supervisor

import (
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// Only the latest episode that is out counts, whoever says that it was watched.
func TestWhichKeptTitlesAreFinished(t *testing.T) {
	t.Parallel()
	guid := func(id string) []struct {
		ID string `json:"id"`
	} {
		return []struct {
			ID string `json:"id"`
		}{{id}}
	}
	seen := testNow.Add(-time.Hour)
	h := newHarness(t,
		&fakeArr{titles: []obj{movie(1, obj{"tags": []int{}, "hasFile": true, "tmdbId": 11}), movie(2, obj{"tags": []int{}, "hasFile": true, "tmdbId": 12})}},
		&fakeArr{titles: []obj{series(1, obj{"tags": []int{}, "tvdbId": 1, "statistics": obj{"episodeFileCount": 3, "episodeCount": 3}})}, episodes: []obj{
			episode(11, obj{"seasonNumber": 1, "episodeNumber": 1, "hasFile": true}),
			episode(21, obj{"seasonNumber": 2, "episodeNumber": 1, "hasFile": true}),
			episode(22, obj{"seasonNumber": 2, "episodeNumber": 2, "hasFile": true}),
			episode(23, obj{"seasonNumber": 2, "episodeNumber": 3, "airDateUtc": testNow.AddDate(0, 0, 7)}),
			episode(1, obj{"seasonNumber": 0, "episodeNumber": 9, "hasFile": true}),
		}}, nil, func(*config.Config) {})
	watch := func(views int, episodes ...plex.Episode) {
		h.onServer = inPlex{at: testNow, has: map[string][]plex.Held{
			kindFilm: {{RatingKey: "5", GUIDs: guid("tmdb://11"), Views: views, LastViewed: seen.Unix()}},
			kindShow: {{RatingKey: "8", GUIDs: guid("tvdb://1"), Episodes: 3, Viewed: len(episodes), LastViewed: seen.Unix()}},
		}}
		h.leaves["8"] = leaves{3, len(episodes), seen.Unix(), episodes}
	}
	check := func(what string, film, show bool) {
		t.Helper()
		lib, err := h.library(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		h.readDone(t.Context(), lib)
		titles, err := h.KeptTitles(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range titles {
			want := k.Kind == kindShow && show || k.Kind == kindFilm && k.ID == 1 && film
			if !k.OnlyPlex && k.Finished != want {
				t.Errorf("%s: %s %d finished: %t", what, k.Kind, k.ID, k.Finished)
			}
		}
	}
	at := func(season, number int) plex.Episode {
		return plex.Episode{Season: season, Number: number, Views: 1, LastViewed: seen.Unix()}
	}
	watch(0)
	check("nothing", false, false)
	watch(1, at(2, 1))
	check("not the latest", true, false)
	watch(1, at(2, 1), at(2, 2))
	check("the latest, and not all", true, true)
	// A mark made here counts at once, and over what Plex said before.
	if err := h.MarkWatched(t.Context(), kindShow, 1, Stretch{Episode: 22}, false); err != nil {
		t.Fatal(err)
	}
	if h.isDone(1) {
		t.Error("still finished after it was unmarked")
	}
	watch(0)
	if err := h.MarkWatched(t.Context(), kindShow, 1, Stretch{Some: []int{22}}, true); err != nil {
		t.Fatal(err)
	}
	check("marked here", false, true)
}
