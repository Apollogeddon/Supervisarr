package plex

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// owner is the account ID that a server gives the person it belongs to.
const owner = 1

const (
	historyPage = 500
	// maxHistory is years of watching for most people.
	maxHistory = 20000
)

// Watched is a film or episode that was watched to the end.
type Watched struct {
	Type      string // movie or episode
	RatingKey string // of the film or show, which is gone once the file is deleted
	Title     string // of the film or show
	Year      int    // of the film, or 0
	Season    int    // of an episode
	Number    int
	At        time.Time
}

// History returns what the server's owner watched since then, newest first.
func (c *Client) History(ctx context.Context, since time.Time) ([]Watched, error) {
	var out []Watched
	for start := 0; start < maxHistory; {
		var page struct {
			MediaContainer struct {
				TotalSize int `json:"totalSize"`
				Metadata  []struct {
					AccountID        int    `json:"accountID"`
					Type             string `json:"type"`
					Title            string `json:"title"`
					RatingKey        string `json:"ratingKey"`
					GrandparentKey   string `json:"grandparentKey"`
					GrandparentTitle string `json:"grandparentTitle"`
					Season           int    `json:"parentIndex"`
					Number           int    `json:"index"`
					Released         string `json:"originallyAvailableAt"`
					ViewedAt         int64  `json:"viewedAt"`
				} `json:"Metadata"`
			} `json:"MediaContainer"`
		}
		err := c.read(ctx, "/status/sessions/history/all", url.Values{
			"accountID": {strconv.Itoa(owner)}, "sort": {"viewedAt:desc"}, "viewedAt>": {strconv.FormatInt(max(since.Unix(), 0), 10)},
			"X-Plex-Container-Start": {strconv.Itoa(start)}, "X-Plex-Container-Size": {strconv.Itoa(historyPage)},
		}, &page)
		if err != nil {
			return nil, err
		}
		got := page.MediaContainer.Metadata
		for _, m := range got {
			// Checked again, as one person's feed must not learn from another's viewing.
			if m.AccountID != owner {
				continue
			}
			w := Watched{Type: m.Type, At: time.Unix(m.ViewedAt, 0)}
			switch m.Type {
			case Movie:
				w.Title, w.RatingKey = m.Title, m.RatingKey
				if len(m.Released) >= 4 {
					w.Year, _ = strconv.Atoi(m.Released[:4])
				}
			case "episode":
				w.Title = m.GrandparentTitle
				w.RatingKey = m.GrandparentKey[strings.LastIndex(m.GrandparentKey, "/")+1:]
				w.Season, w.Number = m.Season, m.Number
			default:
				continue
			}
			out = append(out, w)
		}
		start += len(got)
		if len(got) == 0 || start >= page.MediaContainer.TotalSize {
			break
		}
	}
	return out, nil
}

// Held is a film or show in a library.
type Held struct {
	RatingKey string  `json:"ratingKey"`
	GUID      string  `json:"guid"`
	Title     string  `json:"title"`
	Year      int     `json:"year"`
	Rating    float64 `json:"userRating"` // the owner's, out of 10, or 0
	// What the library shows for critics and for viewers, each with whose it is.
	Critics       float64 `json:"rating"`
	CriticsImage  string  `json:"ratingImage"`
	Audience      float64 `json:"audienceRating"`
	AudienceImage string  `json:"audienceRatingImage"`
	Ratings       Ratings `json:"Rating"`
	Certification string  `json:"contentRating"` // such as M, or au/M with a country
	Genres        []Tag   `json:"Genre"`
	Thumb         string  `json:"thumb"`
	Views         int     `json:"viewCount"` // of a film
	Episodes      int     `json:"leafCount"`
	Viewed        int     `json:"viewedLeafCount"` // episodes
	LastViewed    int64   `json:"lastViewedAt"`
	LastRated     int64   `json:"lastRatedAt"`
	Stopped       int64   `json:"viewOffset"` // where a film was left, in milliseconds
	Length        int64   `json:"duration"`   // in milliseconds
	Media         []struct {
		ID int `json:"id"`
	} `json:"Media"` // the files of a film
	Deleted int64 `json:"deletedAt"` // when the server last failed to find its files, or 0
	GUIDs   []struct {
		ID string `json:"id"`
	} `json:"Guid"`
}

// Part is how far into a film the user stopped, up to 1, or 0 when it's finished or wasn't started.
func (h Held) Part() float64 {
	if h.Views > 0 || h.Stopped <= 0 || h.Length <= 0 {
		return 0
	}
	return min(float64(h.Stopped)/float64(h.Length), 1)
}

// Playable reports whether there is a file to play. A server can list a title that has none.
func (h Held) Playable() bool { return h.Deleted == 0 && (len(h.Media) > 0 || h.Episodes > 0) }

// AnyScore returns TMDB's rating, or else IMDb's, or 0 when the library shows neither.
func (h Held) AnyScore() float64 {
	return append(slices.Clone(h.Ratings), Ratings{{h.AudienceImage, h.Audience}, {h.CriticsImage, h.Critics}}...).any()
}

// Suits returns who the title is suitable for.
func (h Held) Suits() string { return suits(h.Certification) }

var (
	ratingCountry = regexp.MustCompile(`^[a-z]{2}/`)
	ratingAge     = regexp.MustCompile(`^([A-Z]+)(\d+\+)$`)
)

// suits leaves out the country whose rating it is, and writes it one way, as Plex has both MA15+ and MA 15+.
func suits(certification string) string {
	return ratingAge.ReplaceAllString(ratingCountry.ReplaceAllString(certification, ""), "$1 $2")
}

// IDs returns the title's TMDB and TVDB IDs, each 0 when Plex has none.
func (h Held) IDs() (tmdb, tvdb int) {
	for _, g := range h.GUIDs {
		scheme, id, _ := strings.Cut(g.ID, "://")
		n, err := strconv.Atoi(id)
		if err != nil {
			continue
		}
		switch scheme {
		case "tmdb":
			tmdb = n
		case "tvdb":
			tvdb = n
		}
	}
	return tmdb, tvdb
}

// PlexID returns the ID that plex.tv has the title by, or "" for one that was matched by an old agent.
func (h Held) PlexID() string {
	_, id := SplitGUID(h.GUID)
	return id
}

// Contents returns the films or shows in a library.
func (c *Client) Contents(ctx context.Context, l Library) ([]Held, error) {
	kind := "1"
	if l.Type == Show {
		kind = "2"
	}
	var page struct {
		MediaContainer struct {
			Metadata []Held `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err := c.read(ctx, "/library/sections/"+url.PathEscape(l.Key)+"/all", url.Values{"type": {kind}, "includeGuids": {"1"}}, &page)
	return page.MediaContainer.Metadata, err
}
