package supervisor

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func TestKeptTitles(t *testing.T) {
	t.Parallel()
	mine := func(id int, more obj) obj {
		out := movie(id, with(obj{"tags": []int{}, "monitored": true}, more))
		out["title"], out["added"] = "Title "+strconv.Itoa(id), testNow.Add(-time.Duration(id)*time.Hour)
		return out
	}
	shows := func(id int, more obj) obj {
		out := series(id, with(obj{"tags": []int{}, "monitored": true}, more))
		out["title"], out["added"] = "Title "+strconv.Itoa(id), testNow.Add(-time.Duration(id)*time.Hour)
		return out
	}
	friday := testNow.AddDate(0, 0, 4)
	r := &fakeArr{titles: []obj{
		movie(1, nil), // supervisarr's
		mine(2, obj{"hasFile": true}),
		mine(3, nil),
		mine(4, obj{"isAvailable": false, "digitalRelease": friday}),
		mine(5, obj{"hasFile": true, "sizeOnDisk": 5e9}), // not on the watchlist
		mine(6, obj{"hasFile": true}),                    // nor is this, but the user asked to keep it
		mine(7, nil),
	}, queue: []obj{{"id": 5, "movieId": 7, "downloadId": "A"}}}
	s := &fakeArr{titles: []obj{
		shows(12, obj{"statistics": obj{"episodeFileCount": 8, "episodeCount": 8}, "nextAiring": friday}),
		shows(13, obj{"statistics": obj{"episodeFileCount": 2, "episodeCount": 5}, "nextAiring": testNow.Add(-time.Hour)}),
		shows(14, obj{"statistics": obj{"episodeCount": 5}, "monitored": false}),
	}}
	h := newHarness(t, r, s, []string{"m1", "m2", "m3", "m4", "m7", "s12", "s13", "s14"}, nil)
	h.pass(t)
	if err := h.store.Record(t.Context(), store.Decision{At: testNow, Action: "keep", Kind: "movie", Title: "Title 6"}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.AddKeep(t.Context(), h.key(t.Context(), "movie", 6), store.Keep{Kind: "movie", ID: 6, At: testNow}); err != nil {
		t.Fatal(err)
	}
	got, err := h.KeptTitles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i := range got {
		got[i].Added = time.Time{}
		if got[i].Next != nil && got[i].Next.Equal(friday) {
			got[i].Next = &friday
		}
	}
	want := []KeptTitle{
		{Kind: "movie", ID: 2, Title: "Title 2", State: Ready, Listing: OnList},
		{Kind: "movie", ID: 3, Title: "Title 3", State: Looking, Listing: OnList},
		{Kind: "movie", ID: 4, Title: "Title 4", State: Unaired, Next: &friday, Listing: OnList},
		{Kind: "movie", ID: 5, Title: "Title 5", State: Ready, Size: 5e9, Listing: OffList},
		{Kind: "movie", ID: 6, Title: "Title 6", State: Ready, Keeping: true, Listing: OffList},
		{Kind: "movie", ID: 7, Title: "Title 7", State: Coming, Listing: OnList},
		{Kind: "series", ID: 12, Title: "Title 12", State: Ready, Next: &friday, Files: 8, Listing: OnList},
		{Kind: "series", ID: 13, Title: "Title 13", State: Ready, Missing: 3, Files: 2, Listing: OnList},
		{Kind: "series", ID: 14, Title: "Title 14", State: Looking, Missing: 5, Idle: true, Listing: OnList},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("kept %+v", got)
	}
	// They are never counted with supervisarr's own.
	st, err := h.Status(t.Context())
	if err != nil || slices.ContainsFunc(st.Titles, func(x TitleStatus) bool { return x.ID != 1 }) {
		t.Errorf("status has %+v, error %v", st.Titles, err)
	}
	r.broken = map[string]bool{"GET movie": true}
	if got, err := h.KeptTitles(t.Context()); err == nil || len(got) != 3 {
		t.Errorf("with Radarr down: %d titles, error %v", len(got), err)
	}
}

func TestLibraryOfATitle(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakeArr{}, &fakeArr{}, nil, func(c *config.Config) {
		c.Libraries = config.Libraries{
			Temporary: []config.Library{{Name: "Streamed", Type: config.Movies}},
			Permanent: []config.Library{{Name: "Anime", Type: config.Movies, Match: config.Match{Genre: []string{"Anime"}}}, {Name: "Films", Type: config.Movies}},
		}
	})
	if got := h.libraryNames(); !slices.Equal(got, []string{"Streamed", "Anime", "Films"}) {
		t.Errorf("libraries %q", got)
	}
	among := h.cfg.Libraries.Permanent
	// The folders aren't known yet.
	for genre, want := range map[string]string{"Anime": "Anime", "Drama": "Films"} {
		if got := h.libraryOf(kindFilm, arr.Details{Genres: []string{genre}}, "/x/One", among); got != want {
			t.Errorf("%s would be in %q", genre, got)
		}
	}
	h.rooted = []shelf{{Library: among[1], root: "/media/films/"}, {Library: among[0], root: "/media/films/anime"}}
	for path, want := range map[string]string{"/media/films/One": "Films", "/media/films/anime/One": "Anime", "/media/films2/One": "", "": ""} {
		if got := h.libraryOf(kindFilm, arr.Details{}, path, among); got != want {
			t.Errorf("%s is in %q, want %q", path, got, want)
		}
	}
}

func TestWhatPlexSaysOfKeptTitles(t *testing.T) {
	t.Parallel()
	seen := testNow.Add(-time.Hour)
	guid := func(id string) []struct {
		ID string `json:"id"`
	} {
		return []struct {
			ID string `json:"id"`
		}{{id}}
	}
	show := func(id int) obj {
		return series(id, obj{"tags": []int{}, "monitored": true, "tvdbId": id, "genres": []string{"Drama"}, "ratings": obj{"value": 7.5}, "statistics": obj{"episodeFileCount": 8, "episodeCount": 8}})
	}
	h := newHarness(t, &fakeArr{}, &fakeArr{titles: []obj{show(1), show(2)}}, nil, func(c *config.Config) {
		c.Libraries.Permanent = []config.Library{{Name: "Films", Type: config.Movies}}
	})
	h.onServer = inPlex{at: testNow, in: map[string]string{"5": "films", "6": "Other"}, has: map[string][]plex.Held{
		kindFilm: {{RatingKey: "5", Title: "Home Film", Episodes: 1, GUIDs: guid("tmdb://7"), Views: 1, LastViewed: seen.Unix()}, {RatingKey: "6", Title: "Zed", Episodes: 1, GUIDs: guid("tmdb://8")}},
		kindShow: {{GUIDs: guid("tvdb://1"), Episodes: 8, Viewed: 3, LastViewed: seen.Unix()}, {GUIDs: guid("tvdb://2"), Episodes: 8, Viewed: 8, LastViewed: seen.Unix()}},
	}}
	titles, err := h.KeptTitles(t.Context())
	if err != nil || len(titles) != 4 {
		t.Fatalf("%+v, %v", titles, err)
	}
	if a, b := titles[0], titles[1]; !a.Watching.Equal(seen) || !b.Watching.IsZero() || a.Score != 7.5 || !slices.Equal(a.Genres, []string{"Drama"}) {
		t.Errorf("shows %+v and %+v", a, b)
	}
	if titles[2].Library != "Films" || titles[3].Library != "" {
		t.Errorf("only in Plex: %+v", titles[2:])
	}
	if got := h.SeenFilms(t.Context()); len(got) != 1 || !got[7].Equal(seen) {
		t.Errorf("seen %v", got)
	}
}

// The user's own server isn't where the watchlist comes from, and says more about a title than Sonarr.
func TestReadsWhatTheServerHas(t *testing.T) {
	t.Parallel()
	guid := func(id string) []obj { return []obj{{"id": id}} }
	image := []byte("a picture")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/photo/:/transcode" && r.URL.Query().Get("url") == "/library/metadata/5/thumb/1" {
			_, _ = w.Write(image)
			return
		}
		_ = json.NewEncoder(w).Encode(obj{"MediaContainer": map[string]obj{
			"/library/sections": {"Directory": []obj{{"key": "1", "type": "movie", "title": "Films"}, {"key": "2", "type": "show", "title": "Shows"}}},
			"/library/sections/1/all": {"Metadata": []obj{
				{"ratingKey": "5", "title": "Home Film", "Media": []obj{{"id": 1}}, "Guid": guid("tmdb://7"), "thumb": "/library/metadata/5/thumb/1", "rating": 9.1, "ratingImage": "rottentomatoes://image.rating.ripe", "audienceRating": 6.5, "audienceRatingImage": "themoviedb://image.rating", "Genre": []obj{{"tag": "Drama"}}},
				{"ratingKey": "6", "title": "Ours", "Media": []obj{{"id": 2}}, "Guid": guid("tmdb://1"), "contentRating": "au/M", "audienceRating": 5, "audienceRatingImage": "themoviedb://image.rating"},
			}},
			"/library/sections/2/all": {"Metadata": []obj{
				{"ratingKey": "8", "title": "Kept", "leafCount": 8, "Guid": guid("tvdb://1"), "contentRating": "au/MA 15+", "audienceRating": 8.3, "audienceRatingImage": "themoviedb://image.rating"},
				{"ratingKey": "9", "title": "Streamed", "leafCount": 8, "Guid": guid("tvdb://2"), "contentRating": "PG", "Rating": []obj{{"image": "imdb://image.rating", "value": 7.1}}},
			}},
		}[r.URL.Path]})
	}))
	defer server.Close()
	show := func(id int, more obj) obj {
		return series(id, with(obj{"tvdbId": id, "certification": "TV-14", "ratings": obj{"value": 9.9}, "statistics": obj{"episodeFileCount": 8, "episodeCount": 8}}, more))
	}
	mine := obj{"tags": []int{}, "monitored": true}
	h := newHarness(t, &fakeArr{titles: []obj{movie(1, obj{"tmdbId": 1, "certification": "PG-13", "ratings": obj{"tmdb": obj{"value": 5.5}}})}},
		&fakeArr{titles: []obj{show(1, mine), show(2, nil), show(3, nil)}}, nil, func(c *config.Config) { c.Plex.URL = server.URL })
	kept, err := h.KeptTitles(t.Context())
	if err != nil || len(kept) != 2 || kept[0].Score != 8.3 {
		t.Fatalf("%+v, %v", kept, err)
	}
	if only := kept[1]; !only.OnlyPlex || only.Title != "Home Film" || only.Score != 6.5 || only.Key != "5" || !slices.Equal(only.Genres, []string{"Drama"}) {
		t.Errorf("only in Plex: %+v", only)
	}
	if got, err := h.PlexPoster(t.Context(), "5"); err != nil || !slices.Equal(got, image) {
		t.Errorf("poster %q, %v", got, err)
	}
	for _, key := range []string{"6", "77"} {
		if got, err := h.PlexPoster(t.Context(), key); err == nil {
			t.Errorf("poster of %s: %q", key, got)
		}
	}
	st, err := h.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	type said struct {
		suits string
		score arr.Score
	}
	got := map[string]said{}
	for _, title := range st.Titles {
		got[fmt.Sprint(title.Kind, title.ID)] = said{title.About.Certification, title.About.Score}
	}
	if d, err := h.Kept(t.Context(), kindShow, 1); err != nil {
		t.Error(err)
	} else {
		got["kept"] = said{d.About.Certification, d.About.Score}
	}
	if d, err := h.Details(t.Context(), kindShow, 2); err != nil {
		t.Error(err)
	} else {
		got["details"] = said{d.About.Certification, d.About.Score}
	}
	want := map[string]said{"movie1": {"M", 5.5}, "series2": {"PG", 7.1}, "details": {"PG", 7.1}, "series3": {"TV-14", 9.9}, "kept": {"MA 15+", 8.3}}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
