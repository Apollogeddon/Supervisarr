package plex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrUnknown means that plex.tv has no such title.
var ErrUnknown = errors.New("plex has no such title")

var plexGUID = regexp.MustCompile(`^plex://(movie|show)/([0-9a-z]+)$`)

// SplitGUID returns the type and ID in a GUID such as plex://movie/5d776..., or "" for any other.
func SplitGUID(guid string) (kind, id string) {
	if m := plexGUID.FindStringSubmatch(guid); m != nil {
		return m[1], m[2]
	}
	return "", ""
}

// Tag is a genre or person.
type Tag struct {
	Name string `json:"tag"`
}

// About is what plex.tv knows about a title.
type About struct {
	// These two keep Go from reading them into Guid and Rating, which are lists.
	GUID   string  `json:"guid"`
	Rating float64 `json:"rating"`

	Title    string `json:"title"`
	Type     string `json:"type"` // Movie or Show
	Year     int    `json:"year"`
	Released string `json:"originallyAvailableAt"`
	Thumb    string `json:"thumb"`
	Summary  string `json:"summary"`
	// Many titles have a list by nearly the same name, which Go would read into the one above.
	Summaries unread `json:"Summary"`

	Duration int64 `json:"duration"` // in milliseconds, of an episode for a show
	// Certification is who it's suitable for, such as M or TV-14.
	Certification string `json:"contentRating"`

	Genres      []Tag   `json:"Genre"`
	Makers      []Tag   `json:"Director"`
	Cast        []Tag   `json:"Role"`
	Ratings     Ratings `json:"Rating"`
	Votes       int     `json:"imdbRatingCount"`
	Collections []struct {
		GUID string `json:"guid"`
	} `json:"Collection"`
	Similar []struct {
		GUID string `json:"guid"`
	} `json:"Similar"`
	GUIDs []struct {
		ID string `json:"id"`
	} `json:"Guid"`
}

// unread is something that Plex sends and nothing here needs, whatever its shape.
type unread struct{}

// UnmarshalJSON leaves it.
func (*unread) UnmarshalJSON([]byte) error { return nil }

// Suits returns who the title is suitable for.
func (a About) Suits() string { return suits(a.Certification) }

// Age returns the youngest that the title is for, 1 for everybody, or 0 when it isn't rated.
func (a About) Age() int { return age(a.Suits()) }

var (
	ageNumber = regexp.MustCompile(`\d+`)
	// Countries name these by letters alone. Those that one uses for another age than the next are left out.
	agesByName = map[string]int{
		"G": 1, "U": 1, "TV-G": 1, "TV-Y": 1, "AL": 1, "TP": 1, "ATP": 1,
		"PG": 8, "TV-PG": 8, "M": 15, "R": 17, "TV-MA": 17, "X": 18,
	}
)

func age(suits string) int {
	if n, err := strconv.Atoi(ageNumber.FindString(suits)); err == nil {
		return max(n, 1)
	}
	return agesByName[strings.ToUpper(strings.TrimSpace(suits))]
}

// Date returns when the title came out, or the zero time.
func (a About) Date() time.Time {
	at, err := time.Parse(time.DateOnly, a.Released)
	if err != nil && a.Year > 0 {
		return time.Date(a.Year, time.December, 31, 0, 0, 0, 0, time.UTC) // it was out by then
	}
	return at
}

// GenreNames returns the names of the title's genres.
func (a About) GenreNames() []string {
	var out []string
	for _, g := range a.Genres {
		out = append(out, g.Name)
	}
	return out
}

// Ratings are what each site gives a title or an episode.
type Ratings []struct {
	Image string  `json:"image"` // names whose it is
	Value float64 `json:"value"`
}

// TMDBScore returns TMDB's rating out of 10, or 0.
func (a About) TMDBScore() float64 { return a.Ratings.tmdb() }

// AnyScore returns TMDB's rating, or else IMDb's.
func (a About) AnyScore() float64 { return a.Ratings.any() }

func (all Ratings) tmdb() float64 {
	for _, r := range all {
		if strings.HasPrefix(r.Image, "themoviedb://") {
			return r.Value
		}
	}
	return 0
}

func (all Ratings) any() float64 {
	score := all.tmdb()
	for _, r := range all {
		if score == 0 && strings.HasPrefix(r.Image, "imdb://") {
			score = r.Value
		}
	}
	return score
}

// IDs returns the title's TMDB and TVDB IDs, each 0 when Plex has none.
func (a About) IDs() (tmdb, tvdb int) { return Held{GUIDs: a.GUIDs}.IDs() }

// MetadataURL serves what Plex knows about titles. Unlike DiscoverURL it lists similar ones.
const MetadataURL = "https://metadata.provider.plex.tv"

// About returns a title by the ID that plex.tv has it by.
func (c *Client) About(ctx context.Context, id string) (About, error) {
	var page struct {
		MediaContainer struct {
			Metadata []About `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err := c.read(ctx, "/library/metadata/"+url.PathEscape(id), url.Values{"includeGuids": {"1"}}, &page)
	var status *StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound || err == nil && len(page.MediaContainer.Metadata) == 0 {
		return About{}, ErrUnknown
	}
	if err != nil {
		return About{}, err
	}
	return page.MediaContainer.Metadata[0], nil
}

// Episode is an episode of a show, as plex.tv lists it.
type Episode struct {
	RatingKey string `json:"ratingKey"`
	// These two are only there in a list that is asked for what the account has watched.
	Views      int   `json:"viewCount"`
	LastViewed int64 `json:"lastViewedAt"`

	Season   int    `json:"parentIndex"` // 0 for a special
	Number   int    `json:"index"`
	Title    string `json:"title"`
	Released string `json:"originallyAvailableAt"`
	Summary  string `json:"summary"`
	// As with a title, there are lists by nearly the same names.
	Summaries unread  `json:"Summary"`
	Rating    float64 `json:"rating"`
	Image     string  `json:"ratingImage"` // names whose Rating is
	Ratings   Ratings `json:"Rating"`
}

// AnyScore returns TMDB's rating, or else IMDb's, or 0.
func (e Episode) AnyScore() float64 {
	return append(e.Ratings, Ratings{{e.Image, e.Rating}}...).any()
}

// Date returns when the episode aired or will, or the zero time when that isn't known.
func (e Episode) Date() time.Time {
	at, _ := time.Parse(time.DateOnly, e.Released)
	return at
}

// episodePage is how many episodes are asked for at a time, as Plex refuses 200, and maxEpisodes how
// many are read of a show.
const (
	episodePage = 100
	maxEpisodes = 3000
)

// Episodes returns the episodes of a show, by the ID that plex.tv has it by.
func (c *Client) Episodes(ctx context.Context, id string) ([]Episode, error) {
	var out []Episode
	for len(out) < maxEpisodes {
		var page struct {
			MediaContainer struct {
				Total    int       `json:"totalSize"`
				Metadata []Episode `json:"Metadata"`
			} `json:"MediaContainer"`
		}
		query := url.Values{"X-Plex-Container-Start": {strconv.Itoa(len(out))}, "X-Plex-Container-Size": {strconv.Itoa(episodePage)}}
		if err := c.read(ctx, "/library/metadata/"+url.PathEscape(id)+"/grandchildren", query, &page); err != nil {
			return nil, err
		}
		got := page.MediaContainer.Metadata
		if out = append(out, got...); len(got) == 0 || len(out) >= page.MediaContainer.Total {
			break
		}
	}
	return out, nil
}

// Shelf is a row of titles that Plex shows on its Discover page.
type Shelf struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// Shelves returns the rows of films and shows on Plex's Discover page, in its order.
func (c *Client) Shelves(ctx context.Context) ([]Shelf, error) {
	return c.shelves(ctx, "/hubs/sections/home")
}

// GenreShelves returns the rows of films and shows on Plex's page of a genre, in its order.
func (c *Client) GenreShelves(ctx context.Context, genre string) ([]Shelf, error) {
	return c.shelves(ctx, "/library/categories/"+url.PathEscape(strings.ReplaceAll(strings.ToLower(genre), " ", "-")))
}

func (c *Client) shelves(ctx context.Context, path string) ([]Shelf, error) {
	var page struct {
		MediaContainer struct {
			Hub []Shelf `json:"Hub"`
		} `json:"MediaContainer"`
	}
	if err := c.read(ctx, path, nil, &page); err != nil {
		return nil, err
	}
	var out []Shelf
	for _, s := range page.MediaContainer.Hub {
		// The others are links to genres and the like, and trailers.
		if s.Type != "directory" && s.Type != "clip" {
			out = append(out, s)
		}
	}
	return out, nil
}

// OnShelf returns the first titles on a shelf.
func (c *Client) OnShelf(ctx context.Context, s Shelf, most int) ([]Item, error) {
	at, err := url.Parse(s.Key)
	// The token must only go to Plex.
	if err != nil || at.Host != "" || at.Scheme != "" || !strings.HasPrefix(at.Path, "/") {
		return nil, fmt.Errorf("plex: the shelf %q has no usable address", s.Title)
	}
	query := at.Query()
	// Plex redirects a request for some of them that has no start.
	query.Set("X-Plex-Container-Start", "0")
	query.Set("X-Plex-Container-Size", strconv.Itoa(most))
	var page struct {
		MediaContainer struct {
			Metadata []Item `json:"Metadata"`
			Hub      []struct {
				Metadata []Item `json:"Metadata"`
			} `json:"Hub"`
		} `json:"MediaContainer"`
	}
	if err := c.read(ctx, at.Path, query, &page); err != nil {
		return nil, err
	}
	items := page.MediaContainer.Metadata
	for _, h := range page.MediaContainer.Hub {
		items = append(items, h.Metadata...)
	}
	return items[:min(len(items), most)], nil
}

// maxCredits is how many titles Plex gives for the people of another.
const maxCredits = 30

// FromCredits returns titles by the people who made or were in another, those by the best known
// first. There are none for many titles.
func (c *Client) FromCredits(ctx context.Context, id string) ([]Item, error) {
	var page struct {
		MediaContainer struct {
			Hub []struct {
				Shelf
				ID string `json:"hubIdentifier"`
			} `json:"Hub"`
		} `json:"MediaContainer"`
	}
	err := c.read(ctx, "/library/metadata/"+url.PathEscape(id)+"/related", nil, &page)
	var status *StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The others are of the same studio, or alike in a way that is the same for most titles.
	for _, h := range page.MediaContainer.Hub {
		if h.ID == "more-from-credits" {
			return c.OnShelf(ctx, h.Shelf, maxCredits)
		}
	}
	return nil, nil
}

// maxPoster is more than any poster needs.
const maxPoster = 10 << 20

// posterHosts serve the posters that Plex, Radarr and Sonarr name.
var posterHosts = map[string]bool{"image.tmdb.org": true, "metadata-static.plex.tv": true, "artworks.thetvdb.com": true}

// OwnPoster returns the poster of a title in a library of the server, in a size for a page.
func (c *Client) OwnPoster(ctx context.Context, thumb string) ([]byte, error) {
	if !strings.HasPrefix(thumb, "/library/") {
		return nil, errors.New("plex: the title has no poster of its own")
	}
	res, err := c.do(ctx, http.MethodGet, "/photo/:/transcode", url.Values{"width": {"342"}, "height": {"513"}, "minSize": {"1"}, "url": {thumb}})
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	return io.ReadAll(io.LimitReader(res.Body, maxPoster))
}

// Poster returns the image at an address that one of them gave. It sends no token.
func (c *Client) Poster(ctx context.Context, address string) ([]byte, error) {
	at, err := url.Parse(address)
	if err != nil || at.Scheme != "https" || !posterHosts[at.Host] {
		return nil, errors.New("plex: the poster isn't where posters are kept")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at.String(), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("plex: poster: %s", res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, maxPoster))
}
