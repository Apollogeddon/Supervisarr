// Package plex reads and adds to the watchlist of a Plex account.
package plex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DiscoverURL serves Plex's watchlists.
const DiscoverURL = "https://discover.provider.plex.tv"

const pageSize = 50

// Item types.
const (
	Movie = "movie"
	Show  = "show"
)

// Client talks to Plex: to plex.tv for the watchlist, or to a server for its libraries.
type Client struct {
	base  string
	token string
	http  *http.Client
	// Country is whose ratings of who a title suits plex.tv gives, such as AU, or "" for the American ones.
	Country string
}

// StatusError is a reply that says a request failed.
type StatusError struct {
	Method, Path string
	Code         int
	Status       string
}

func (e *StatusError) Error() string { return "plex: " + e.Method + " " + e.Path + ": " + e.Status }

// Item is a title on the watchlist.
type Item struct {
	RatingKey string `json:"ratingKey"`
	// GUID has to be here: without it, Go reads Plex's guid into Guid, which is a list, and fails.
	GUID  string `json:"guid"`
	Title string `json:"title"`
	Type  string `json:"type"`
	Year  int    `json:"year"`
	// Released is a date, or "". The watchlist has none.
	Released string `json:"originallyAvailableAt"`
}

// Date returns when the title came out or will, or the zero time.
func (i Item) Date() time.Time {
	at, _ := time.Parse(time.DateOnly, i.Released)
	return at
}

// New returns a client for the account that owns token.
func New(base, token string) *Client {
	return &Client{base: base, token: token, http: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: sameServer,
	}}
}

// sameServer follows a redirect for something that is only read, and only to the server that gave it, as it
// takes the token along. plex.tv has them for lists that go by the user's streaming services.
func sameServer(to *http.Request, via []*http.Request) error {
	from := via[0]
	if from.Method != http.MethodGet || to.URL.Scheme != from.URL.Scheme || to.URL.Host != from.URL.Host || len(via) > 2 {
		return http.ErrUseLastResponse
	}
	return nil
}

type container struct {
	MediaContainer struct {
		Size      *int      `json:"size"`
		TotalSize *int      `json:"totalSize"`
		Directory []Library `json:"Directory"`
		Setting   []Setting `json:"Setting"`
		Metadata  []struct {
			Item
			GUIDs []struct {
				ID string `json:"id"`
			} `json:"Guid"`
		} `json:"Metadata"`
		SearchResults []struct {
			ID     string `json:"id"`
			Result []struct {
				Metadata Item `json:"Metadata"`
			} `json:"SearchResult"`
		} `json:"SearchResults"`
	} `json:"MediaContainer"`
}

func (c *Client) get(ctx context.Context, path string, query url.Values) (container, error) {
	var out container
	err := c.read(ctx, path, query, &out)
	return out, err
}

func (c *Client) read(ctx context.Context, path string, query url.Values, out any) error {
	res, err := c.do(ctx, http.MethodGet, path, query)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		return fmt.Errorf("plex: GET %s: %w", path, err)
	}
	return nil
}

// do sends a request, and returns a successful reply for the caller to close.
func (c *Client) do(ctx context.Context, method, path string, query url.Values) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	// In a header, as an error quotes the URL.
	req.Header.Set("X-Plex-Token", c.token)
	if c.Country != "" {
		req.Header.Set("X-Plex-Country", c.Country)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusNoContent {
		_ = res.Body.Close()
		return nil, &StatusError{Method: method, Path: path, Code: res.StatusCode, Status: res.Status}
	}
	return res, nil
}

// Watchlist returns every title on the watchlist, or an error if it can't be sure it has them all:
// a title that is missing here is taken as removed.
func (c *Client) Watchlist(ctx context.Context) ([]Item, error) {
	var items []Item
	for {
		page, err := c.get(ctx, "/library/sections/watchlist/all", url.Values{
			"X-Plex-Container-Start": {strconv.Itoa(len(items))},
			"X-Plex-Container-Size":  {strconv.Itoa(pageSize)},
		})
		if err != nil {
			return nil, err
		}
		got := page.MediaContainer.Metadata
		for _, m := range got {
			items = append(items, m.Item)
		}
		total := page.MediaContainer.TotalSize
		switch {
		case total == nil && page.MediaContainer.Size == nil && len(items) == 0:
			return nil, errors.New("plex: the answer has no watchlist in it") // rather than an empty one
		case total != nil && len(items) >= *total:
			return items, nil
		case total != nil && len(got) == 0:
			return nil, fmt.Errorf("plex: the watchlist stopped at %d of %d titles", len(items), *total)
		// Without a total only a short page marks the end.
		case total == nil && len(got) < pageSize:
			return items, nil
		}
	}
}

// maxFound is how many titles a search returns. The one that's meant is nearly always the first.
const maxFound = 10

// Find returns the titles of a type, Movie or Show, that match a name.
func (c *Client) Find(ctx context.Context, kind, name string) ([]Item, error) {
	types := "movies"
	if kind == Show {
		types = "tv"
	}
	page, err := c.get(ctx, "/library/search", url.Values{
		"query": {name}, "limit": {strconv.Itoa(maxFound)}, "searchTypes": {types}, "searchProviders": {"discover"}, "includeMetadata": {"1"},
	})
	var out []Item
	for _, group := range page.MediaContainer.SearchResults {
		if group.ID != "external" { // the others are what Plex itself streams
			continue
		}
		for _, r := range group.Result {
			if r.Metadata.Type == kind {
				out = append(out, r.Metadata)
			}
		}
	}
	return out, err
}

// AddToWatchlist puts a title on the watchlist.
func (c *Client) AddToWatchlist(ctx context.Context, ratingKey string) error {
	res, err := c.do(ctx, http.MethodPut, "/actions/addToWatchlist", url.Values{"ratingKey": {ratingKey}})
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// RemoveFromWatchlist takes a title off the watchlist.
func (c *Client) RemoveFromWatchlist(ctx context.Context, ratingKey string) error {
	res, err := c.do(ctx, http.MethodPut, "/actions/removeFromWatchlist", url.Values{"ratingKey": {ratingKey}})
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// Library is a library on a Plex server.
type Library struct {
	Key      string     `json:"key"`
	Agent    string     `json:"agent"`
	Title    string     `json:"title"`
	Type     string     `json:"type"` // Movie or Show, among others
	Language string     `json:"language"`
	Location []Location `json:"Location"`
}

// Location is a folder of a library.
type Location struct {
	Path string `json:"path"`
}

// Shows reports whether the library shows folder.
func (l Library) Shows(folder string) bool {
	for _, at := range l.Location {
		if strings.TrimRight(at.Path, "/") == strings.TrimRight(folder, "/") {
			return true
		}
	}
	return false
}

// Libraries returns the libraries on a server.
func (c *Client) Libraries(ctx context.Context) ([]Library, error) {
	page, err := c.get(ctx, "/library/sections", nil)
	return page.MediaContainer.Directory, err
}

// CreateLibrary adds a library of Movie or Show titles that shows folder. It uses Plex's own
// agents, as Plex does by default.
func (c *Client) CreateLibrary(ctx context.Context, name, kind, folder, language string) error {
	agent, scanner := "tv.plex.agents.movie", "Plex Movie"
	if kind == Show {
		agent, scanner = "tv.plex.agents.series", "Plex TV Series"
	}
	res, err := c.do(ctx, http.MethodPost, "/library/sections", url.Values{
		"name": {name}, "type": {kind}, "agent": {agent}, "scanner": {scanner}, "language": {language}, "location": {folder},
	})
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// IDs returns a title's TMDB and TVDB IDs, each 0 when Plex has none.
func (c *Client) IDs(ctx context.Context, ratingKey string) (tmdb, tvdb int, err error) {
	page, err := c.get(ctx, "/library/metadata/"+url.PathEscape(ratingKey), nil)
	if err != nil {
		return 0, 0, err
	}
	for _, m := range page.MediaContainer.Metadata {
		for _, g := range m.GUIDs {
			scheme, id, _ := strings.Cut(g.ID, "://")
			n, err := strconv.Atoi(id)
			if err != nil {
				continue // an IMDb ID, which neither app needs
			}
			switch scheme {
			case "tmdb":
				tmdb = n
			case "tvdb":
				tvdb = n
			}
		}
	}
	return tmdb, tvdb, nil
}
