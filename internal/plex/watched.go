package plex

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

// HeldEpisodes returns the episodes that a server has of a show, by its key there, with which of them were watched.
func (c *Client) HeldEpisodes(ctx context.Context, key string) ([]Episode, error) {
	return c.listed(ctx, "/library/metadata/"+url.PathEscape(key)+"/allLeaves", nil)
}

func (c *Client) listed(ctx context.Context, path string, query url.Values) ([]Episode, error) {
	var page struct {
		MediaContainer struct {
			Metadata []Episode `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err := c.read(ctx, path, query, &page)
	return page.MediaContainer.Metadata, err
}

// Viewed is what plex.tv knows an account has watched, whether a server has it or not.
type Viewed struct {
	Views      int   `json:"viewCount"` // of a film
	LastViewed int64 `json:"lastViewedAt"`
	Episodes   int   `json:"viewedLeafCount"` // how many of a show
}

// UnmarshalJSON takes the list of one that plex.tv may send as well.
func (v *Viewed) UnmarshalJSON(data []byte) error {
	type plain Viewed
	var list []plain
	if json.Unmarshal(data, &list) == nil {
		if len(list) > 0 {
			*v = Viewed(list[0])
		}
		return nil
	}
	return json.Unmarshal(data, (*plain)(v))
}

// Viewed returns what the account has watched of a title, by the ID that plex.tv has it by.
func (c *Client) Viewed(ctx context.Context, id string) (Viewed, error) {
	var page struct {
		MediaContainer struct {
			UserState Viewed `json:"UserState"`
		} `json:"MediaContainer"`
	}
	err := c.read(ctx, "/library/metadata/"+url.PathEscape(id)+"/userState", nil, &page)
	var status *StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return Viewed{}, nil
	}
	return page.MediaContainer.UserState, err
}

// ViewedEpisodes returns the episodes of a show that plex.tv lists, with which of them the account has watched. It
// only says so in the list of a season.
func (c *Client) ViewedEpisodes(ctx context.Context, id string) ([]Episode, error) {
	seasons, err := c.listed(ctx, "/library/metadata/"+url.PathEscape(id)+"/children", nil)
	var out []Episode
	for _, season := range seasons {
		// The number of a season is where an episode has its own.
		if err != nil || season.Number == 0 || season.RatingKey == "" {
			continue
		}
		for start := 0; start < maxEpisodes; start += episodePage {
			var got []Episode
			got, err = c.listed(ctx, "/library/metadata/"+url.PathEscape(season.RatingKey)+"/children", url.Values{
				"includeUserState": {"1"}, "X-Plex-Container-Start": {strconv.Itoa(start)}, "X-Plex-Container-Size": {strconv.Itoa(episodePage)},
			})
			for _, e := range got {
				e.Season = season.Number
				out = append(out, e)
			}
			if err != nil || len(got) < episodePage {
				break
			}
		}
	}
	return out, err
}

// MarkHeld marks a film or episode that a server has as watched, or as unwatched.
func (c *Client) MarkHeld(ctx context.Context, key string, watched bool) error {
	return c.mark(ctx, "/:/", key, watched)
}

// MarkViewed is MarkHeld for what plex.tv knows, by the ID that it has it by.
func (c *Client) MarkViewed(ctx context.Context, id string, watched bool) error {
	return c.mark(ctx, "/actions/", id, watched)
}

func (c *Client) mark(ctx context.Context, in, key string, watched bool) error {
	do := "scrobble"
	if !watched {
		do = "unscrobble"
	}
	res, err := c.do(ctx, http.MethodGet, in+do, url.Values{"key": {key}, "identifier": {"com.plexapp.plugins.library"}})
	if err != nil {
		return err
	}
	return res.Body.Close()
}
