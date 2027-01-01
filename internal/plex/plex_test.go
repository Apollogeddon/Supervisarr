package plex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// serve pages out total titles, at most limit at a time, and stops after broken of them.
func serve(t *testing.T, total, limit, broken int, withTotal bool) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != "secret" || strings.Contains(r.URL.RawQuery, "secret") {
			t.Error("the token must be in a header, not the URL")
		}
		start, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Start"))
		items := []Item{}
		for i := start; i < min(start+limit, total, broken); i++ {
			items = append(items, Item{RatingKey: strconv.Itoa(i)})
		}
		c := map[string]any{"Metadata": items}
		if withTotal {
			c["totalSize"] = total
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"MediaContainer": c})
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "secret")
}

func TestWatchlistReadsEveryPage(t *testing.T) {
	for name, c := range map[string]*Client{
		"pages shorter than asked for": serve(t, 120, 20, 120, true),
		"no total":                     serve(t, 120, 50, 120, false),
	} {
		t.Run(name, func(t *testing.T) {
			items, err := c.Watchlist(context.Background())
			if err != nil || len(items) != 120 {
				t.Errorf("got %d titles and error %v, want 120", len(items), err)
			}
		})
	}
}

func TestWatchlistCutShortIsAnError(t *testing.T) {
	if _, err := serve(t, 120, 50, 60, true).Watchlist(context.Background()); err == nil {
		t.Error("no error, so the other 60 titles would look removed")
	}
}

func TestErrorReplyIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, err := New(srv.URL, "secret").Watchlist(context.Background()); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("got error %v, want one without the token", err)
	}
}

func TestFindAndAdd(t *testing.T) {
	var added string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.Method + " " + r.URL.Path {
		case "GET /library/search":
			if q.Get("query") != "A & B" || q.Get("searchTypes") != "tv" {
				t.Errorf("asked for %v", q)
			}
			_, _ = w.Write([]byte(`{"MediaContainer": {"SearchResults": [
				{"id": "plex", "SearchResult": [{"Metadata": {"ratingKey": "stream", "type": "show"}}]},
				{"id": "external", "SearchResult": [{"Metadata": {"ratingKey": "film", "type": "movie"}}, {"Metadata": {"ratingKey": "it", "type": "show"}}]}
			]}}`))
		case "PUT /actions/addToWatchlist":
			added = q.Get("ratingKey")
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "secret")
	found, err := c.Find(t.Context(), Show, "A & B")
	if err != nil || len(found) != 1 || found[0].RatingKey != "it" {
		t.Fatalf("found %v, error %v", found, err)
	}
	if err := c.AddToWatchlist(t.Context(), "it"); err != nil || added != "it" {
		t.Errorf("added %q, error %v", added, err)
	}
}

// Plex sends both guid and Guid, which Go would read into one field.
func TestReadsBothKindsOfGUID(t *testing.T) {
	c := answer(t, `{"MediaContainer": {"totalSize": 1, "Metadata": [{"guid": "plex://movie/abc", "ratingKey": "abc", "title": "Haze", "type": "movie", "rating": 7.1,
		"Guid": [{"id": "imdb://tt1"}, {"id": "tmdb://949"}], "Rating": [{"image": "themoviedb://image.rating", "value": 7.9}]}]}}`)
	if items, err := c.Watchlist(t.Context()); err != nil || len(items) != 1 || items[0].Title != "Haze" {
		t.Errorf("watchlist: got %v and %v", items, err)
	}
	if tmdb, _, err := c.IDs(t.Context(), "abc"); err != nil || tmdb != 949 {
		t.Errorf("IDs: got %d and %v", tmdb, err)
	}
	if held, err := c.Contents(t.Context(), Library{Key: "1"}); err != nil || held[0].PlexID() != "abc" {
		t.Errorf("contents: got %v and %v", held, err)
	}
}

func TestFromCredits(t *testing.T) {
	const hubs = `{"MediaContainer": {"Hub": [{"hubIdentifier": "similarTitles", "key": "/similar"}, {"hubIdentifier": "more-from-credits", "key": %q, "size": 0}]}}`
	for name, tc := range map[string]struct {
		id, key string
		want    int
		fails   bool
	}{
		"titles":          {"abc", "/hubs/credits?x=1", 1, false},
		"unknown title":   {"gone", "", 0, false},
		"no such header":  {"none", "", 0, false},
		"another host":    {"abc", "https://elsewhere.example/hubs/credits", 0, true},
		"a hidden host":   {"abc", "//elsewhere.example/hubs/credits", 0, true},
		"not a path":      {"abc", "@elsewhere.example/hubs", 0, true},
		"a failing shelf": {"abc", "/broken", 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/library/metadata/abc/related":
					_, _ = fmt.Fprintf(w, hubs, tc.key)
				case "/library/metadata/none/related":
					_, _ = fmt.Fprint(w, `{"MediaContainer": {"size": 0}}`)
				case "/library/metadata/gone/related":
					http.NotFound(w, r)
				case "/hubs/credits":
					if r.URL.Query().Get("x") != "1" {
						t.Error("loses what is in the address")
					}
					_, _ = fmt.Fprint(w, `{"MediaContainer": {"Metadata": [{"ratingKey": "def", "type": "movie"}]}}`)
				default:
					w.WriteHeader(http.StatusBadGateway)
				}
			}))
			defer srv.Close()
			got, err := New(srv.URL, "token").FromCredits(t.Context(), tc.id)
			if len(got) != tc.want || (err != nil) != tc.fails {
				t.Errorf("got %v, error %v", got, err)
			}
		})
	}
}

func TestSaysWhoATitleSuits(t *testing.T) {
	for from, want := range map[string]string{"au/M": "M", "au/MA15+": "MA 15+", "au/MA 15+": "MA 15+", "TV-14": "TV-14", "gb/12A": "12A", "PG-13": "PG-13", "": ""} {
		if got := (Held{Certification: from}).Suits(); got != want {
			t.Errorf("%q is %q, want %q", from, got, want)
		}
	}
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.Header.Get("X-Plex-Country")
		_, _ = w.Write([]byte(`{"MediaContainer": {"Metadata": [{"title": "One", "contentRating": "au/R18+"}]}}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "secret")
	c.Country = "AU"
	if a, err := c.About(t.Context(), "x"); err != nil || a.Suits() != "R 18+" || asked != "AU" {
		t.Errorf("got %q for %q, %v", a.Suits(), asked, err)
	}
}

func TestPartOfAFilm(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		held Held
		want float64
	}{
		"not started":         {Held{Length: 100}, 0},
		"half":                {Held{Length: 100, Stopped: 50}, 0.5},
		"again after the end": {Held{Length: 100, Stopped: 50, Views: 1}, 0},
		"no length":           {Held{Stopped: 50}, 0},
		"past the end":        {Held{Length: 100, Stopped: 120}, 1},
	} {
		if got := tc.held.Part(); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
