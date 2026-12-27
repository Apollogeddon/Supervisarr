package plex

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func answer(t *testing.T, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(srv.Close)
	return New(srv.URL, "secret")
}

// The shape is what plex.tv sends.
func TestAbout(t *testing.T) {
	c := answer(t, `{"MediaContainer": {"Metadata": [{"guid": "plex://movie/5d7768244de0ee001fcc7fed", "rating": 9.3, "imdbRatingCount": 1400000, "Collection": [{"guid": "plex://collection/1", "tag": "Back to the Future Collection"}], "type": "movie", "title": "Back to the Future", "year": 1985, "originallyAvailableAt": "1985-07-03",
		"thumb": "https://image.tmdb.org/t/p/original/a.jpg", "Genre": [{"tag": "Comedy"}], "Role": [{"tag": "Michael J. Fox", "order": 1}], "Director": [{"tag": "Robert Zemeckis"}],
		"Guid": [{"id": "imdb://tt0088763"}, {"id": "tmdb://105"}, {"id": "tvdb://299"}], "Rating": [{"image": "themoviedb://image.rating", "type": "audience", "value": 8.3}],
		"Similar": [{"guid": "plex://movie/5d776d1023d5a3001f52001d", "tag": "Back to the Future Part II"}]}]}}`)
	a, err := c.About(t.Context(), "x")
	if err != nil {
		t.Fatal(err)
	}
	tmdb, tvdb := a.IDs()
	kind, id := SplitGUID(a.Similar[0].GUID)
	if a.Title != "Back to the Future" || a.TMDBScore() != 8.3 || a.Votes != 1400000 || a.Collections[0].GUID != "plex://collection/1" || tmdb != 105 || tvdb != 299 || kind != Movie || id != "5d776d1023d5a3001f52001d" ||
		a.Makers[0].Name != "Robert Zemeckis" || a.Cast[0].Name != "Michael J. Fox" || a.Date().Format(time.DateOnly) != "1985-07-03" {
		t.Errorf("got %+v", a)
	}
	if _, err := answer(t, `{"MediaContainer": {}}`).About(t.Context(), "x"); !errors.Is(err, ErrUnknown) {
		t.Errorf("got %v for a title Plex doesn't have", err)
	}
	if got := (About{Year: 1999}).Date().Year(); got != 1999 {
		t.Errorf("out in %d", got)
	}
}

func TestOldGUIDsHaveNoID(t *testing.T) {
	for _, guid := range []string{"", "com.plexapp.agents.imdb://tt1", "local://5", "plex://episode/abc", "plex://movie/../secret"} {
		if _, id := SplitGUID(guid); id != "" {
			t.Errorf("%s: got %q", guid, id)
		}
	}
}

func TestShelvesStayOnPlex(t *testing.T) {
	c := answer(t, `{"MediaContainer": {"Hub": [{"key": "/a", "title": "A", "Metadata": [{"ratingKey": "1"}, {"ratingKey": "2"}]}, {"key": "/b", "type": "clip"}]}}`)
	shelves, err := c.Shelves(t.Context())
	if err != nil || len(shelves) != 1 {
		t.Fatalf("got %v and %v", shelves, err)
	}
	if items, err := c.OnShelf(t.Context(), shelves[0], 1); err != nil || len(items) != 1 || items[0].RatingKey != "1" {
		t.Errorf("got %v and %v", items, err)
	}
	for _, key := range []string{"https://elsewhere.example/a", "//elsewhere.example/a", "@elsewhere.example", ""} {
		if _, err := c.OnShelf(t.Context(), Shelf{Key: key}, 1); err == nil {
			t.Errorf("%q would take the token elsewhere", key)
		}
	}
}

// Without a start plex.tv answers for some of them with a redirect, which isn't followed.
func TestAsksForAsManyAsItNeeds(t *testing.T) {
	c := New("http://unused", "secret")
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if q := r.URL.Query(); q.Get("X-Plex-Container-Start") != "0" || q.Get("X-Plex-Container-Size") != "5" || q.Get("a") != "b" {
			t.Errorf("asked for %s", r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"MediaContainer": {"Metadata": [{"ratingKey": "1", "originallyAvailableAt": "2026-05-04"}, {"ratingKey": "2"}]}}`))}, nil
	})
	items, err := c.OnShelf(t.Context(), Shelf{Key: "/hubs/x?a=b"}, 5)
	if err != nil || len(items) != 2 || items[0].Date().Format(time.DateOnly) != "2026-05-04" || !items[1].Date().IsZero() {
		t.Errorf("got %v and %v", items, err)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPosters(t *testing.T) {
	c := New("http://unused", "secret")
	var asked []string
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.String())
		if len(r.Header) != 0 || strings.Contains(r.URL.String(), "secret") {
			t.Errorf("sent %v to %s", r.Header, r.URL)
		}
		res := httptest.NewRecorder()
		_, _ = res.WriteString("image")
		return res.Result(), nil
	})
	const poster = "https://image.tmdb.org/t/p/w342/a.jpg"
	if b, err := c.Poster(t.Context(), poster); string(b) != "image" || err != nil {
		t.Errorf("got %q and %v", b, err)
	}
	for _, address := range []string{"", "http://image.tmdb.org/a.jpg", "https://127.0.0.1/a.jpg", "https://image.tmdb.org.example/a.jpg"} {
		if _, err := c.Poster(t.Context(), address); err == nil {
			t.Errorf("fetched %q", address)
		}
	}
	if !slices.Equal(asked, []string{poster}) {
		t.Errorf("asked for %v", asked)
	}
}

func TestHistoryIsTheOwners(t *testing.T) {
	c := answer(t, `{"MediaContainer": {"totalSize": 4, "Metadata": [
		{"accountID": 1, "type": "episode", "grandparentKey": "/library/metadata/77", "grandparentTitle": "Dark", "parentIndex": 1, "index": 2, "viewedAt": 1800000000},
		{"accountID": 1, "type": "movie", "ratingKey": "5", "title": "Heat", "originallyAvailableAt": "1995-12-15", "viewedAt": 1800000000},
		{"accountID": 2, "type": "movie", "title": "Theirs", "viewedAt": 1800000000}, {"accountID": 1, "type": "track", "title": "Song"}]}}`)
	got, err := c.History(t.Context(), time.Time{})
	at := time.Unix(1800000000, 0)
	want := []Watched{{Type: "episode", RatingKey: "77", Title: "Dark", Season: 1, Number: 2, At: at}, {Type: Movie, RatingKey: "5", Title: "Heat", Year: 1995, At: at}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %+v and %v", got, err)
	}
}
