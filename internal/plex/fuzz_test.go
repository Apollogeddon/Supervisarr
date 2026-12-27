package plex

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// once answers the first request with a body and every other with nothing in it.
type once struct {
	body string
	done bool
}

func (o *once) RoundTrip(r *http.Request) (*http.Response, error) {
	body := o.body
	if o.done {
		body = `{"MediaContainer": {}}`
	}
	o.done = true
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func plexSays(body string) *Client {
	c := New("http://plex", "token")
	c.http = &http.Client{Transport: &once{body: body}}
	return c
}

func FuzzWatchlist(f *testing.F) {
	for _, seed := range []string{
		``, `{}`, `[]`, `null`, `{"MediaContainer": null}`, `{"MediaContainer": {"totalSize": 0}}`, `{"MediaContainer": {"size": 0}}`, `{"MediaContainer": {"totalSize": -1}}`,
		`{"MediaContainer": {"totalSize": 2, "Metadata": [{"ratingKey": "a", "guid": "plex://movie/a", "title": "A", "type": "movie", "year": 2001}]}}`,
		`{"MediaContainer": {"totalSize": 1, "Metadata": [{"ratingKey": "a", "guid": "plex://show/a", "Guid": [{"id": "tvdb://5"}], "type": "show"}]}}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		items, err := plexSays(body).Watchlist(t.Context())
		if err != nil && len(items) > 0 {
			t.Errorf("%d titles along with %v", len(items), err)
		}
		// Every title that is missing gets removed.
		if err == nil && len(items) == 0 && !strings.Contains(strings.ToLower(body), "size") && !strings.Contains(body, `\u`) {
			t.Errorf("%s passes for an empty watchlist", body)
		}
	})
}

func FuzzAnswers(f *testing.F) {
	for _, seed := range []string{
		`{}`, `[]`, `{"MediaContainer": {"totalSize": 1, "Metadata": [{"guid": "plex://movie/abc", "ratingKey": "5", "title": "A", "type": "movie", "year": 2001, "originallyAvailableAt": "2001-02-03", "Guid": [{"id": "tmdb://1"}, {"id": "tvdb://x"}, {"id": "://"}], "Rating": [{"image": "themoviedb://image.rating", "value": 7.5}], "rating": 8}]}}`,
		`{"MediaContainer": {"totalSize": 1, "Metadata": [{"ratingKey": "5", "viewedAt": 1700000000, "accountID": 1, "Media": [{}], "leafCount": 3}]}}`,
		`{"MediaContainer": {"SearchResults": [{"id": "external", "SearchResult": [{"Metadata": {"type": "movie"}}, {}]}]}}`,
		`{"MediaContainer": {"Directory": [{"key": "1", "type": "movie", "Location": [{"path": "/films"}]}], "Setting": [{"id": "x", "value": true}]}}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		ctx := t.Context()
		held, _ := plexSays(body).Contents(ctx, Library{Key: "1", Type: Movie})
		for _, h := range held {
			_, _ = h.IDs()
			if h.Playable() && h.Deleted != 0 {
				t.Errorf("a file that is gone can be played: %+v", h)
			}
		}
		if about, err := plexSays(body).About(ctx, "abc"); err == nil {
			_, _, _ = about.Date(), about.TMDBScore(), about.GUID
		}
		found, err := plexSays(body).Find(ctx, Movie, "x")
		for _, i := range found {
			if i.Type != Movie || err != nil {
				t.Errorf("found %+v, %v", i, err)
			}
		}
		_, _ = plexSays(body).AnyonesHistory(ctx, time.Time{})
		_, _ = plexSays(body).Libraries(ctx)
		_, _ = plexSays(body).Playing(ctx)
		_, _, _ = plexSays(body).IDs(ctx, "x")
	})
}

func FuzzSplitGUID(f *testing.F) {
	for _, seed := range []string{"plex://movie/5d776825880197001ec90142", "plex://show/a", "plex://episode/a", "imdb://tt1", "plex://movie/", "plex://movie/a/../b", "plex://movie/a\n"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, guid string) {
		if kind, id := SplitGUID(guid); id != "" && "plex://"+kind+"/"+id != guid || strings.ContainsAny(id, "/?#.%\n") {
			t.Errorf("%q is %q, %q", guid, kind, id) // it goes into an address
		}
	})
}
