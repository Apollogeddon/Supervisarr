package plex

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// ErrNoReply means that Plex accepted a request, and didn't say what came of it.
var ErrNoReply = errors.New("plex: no collection in the reply")

// Collection is a collection in a library, which can be a row on Home.
type Collection struct {
	RatingKey string `json:"ratingKey"`
	Title     string `json:"title"`
}

// Collections returns the collections in a library.
func (c *Client) Collections(ctx context.Context, l Library) ([]Collection, error) {
	var page struct {
		MediaContainer struct {
			Metadata []Collection `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err := c.read(ctx, "/library/sections/"+url.PathEscape(l.Key)+"/collections", nil, &page)
	return page.MediaContainer.Metadata, err
}

// InCollection returns the rating keys of the titles in a collection.
func (c *Client) InCollection(ctx context.Context, collection string) ([]string, error) {
	page, err := c.get(ctx, "/library/collections/"+url.PathEscape(collection)+"/children", nil)
	var out []string
	for _, m := range page.MediaContainer.Metadata {
		out = append(out, m.RatingKey)
	}
	return out, err
}

// items is how a server is told which of its titles are meant.
func (c *Client) items(ctx context.Context, keys []string) (string, error) {
	var page struct {
		MediaContainer struct {
			ID string `json:"machineIdentifier"`
		} `json:"MediaContainer"`
	}
	if err := c.read(ctx, "/identity", nil, &page); err != nil {
		return "", err
	}
	if page.MediaContainer.ID == "" {
		return "", errors.New("plex: the server has no identifier")
	}
	return "server://" + page.MediaContainer.ID + "/com.plexapp.plugins.library/library/metadata/" + strings.Join(keys, ","), nil
}

// CreateCollection makes a collection of titles, and returns its rating key.
func (c *Client) CreateCollection(ctx context.Context, l Library, title string, keys []string) (string, error) {
	uri, err := c.items(ctx, keys)
	if err != nil {
		return "", err
	}
	kind := "1"
	if l.Type == Show {
		kind = "2"
	}
	var page struct {
		MediaContainer struct {
			Metadata []Collection `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err = c.readFrom(ctx, http.MethodPost, "/library/collections",
		url.Values{"type": {kind}, "title": {title}, "smart": {"0"}, "sectionId": {l.Key}, "uri": {uri}}, &page)
	if err != nil {
		return "", err
	}
	if len(page.MediaContainer.Metadata) == 0 || page.MediaContainer.Metadata[0].RatingKey == "" {
		return "", ErrNoReply
	}
	return page.MediaContainer.Metadata[0].RatingKey, nil
}

// AddToCollection adds titles to a collection.
func (c *Client) AddToCollection(ctx context.Context, collection string, keys []string) error {
	uri, err := c.items(ctx, keys)
	if err != nil {
		return err
	}
	return c.put(ctx, "/library/collections/"+url.PathEscape(collection)+"/items", url.Values{"uri": {uri}})
}

// TakeFromCollection takes a title out of a collection. The title stays in the library.
func (c *Client) TakeFromCollection(ctx context.Context, collection, key string) error {
	return c.send(ctx, http.MethodDelete, "/library/collections/"+url.PathEscape(collection)+"/items/"+url.PathEscape(key), nil)
}

// DeleteCollection deletes a collection. Its titles stay in the library.
func (c *Client) DeleteCollection(ctx context.Context, collection string) error {
	return c.send(ctx, http.MethodDelete, "/library/collections/"+url.PathEscape(collection), nil)
}

// Promote shows a collection on the library's Recommended page and on the owner's Home, and not on that of
// anyone the library is shared with.
func (c *Client) Promote(ctx context.Context, l Library, collection string) error {
	return c.send(ctx, http.MethodPost, "/hubs/sections/"+url.PathEscape(l.Key)+"/manage", url.Values{
		"metadataItemId": {collection}, "promotedToRecommended": {"1"}, "promotedToOwnHome": {"1"}, "promotedToSharedHome": {"0"},
	})
}

// PutFirst moves a collection that was promoted before the library's other rows.
func (c *Client) PutFirst(ctx context.Context, l Library, collection string) error {
	return c.put(ctx, row(l, collection, true)+"/move", nil)
}

// PutAfter moves a collection that was promoted to right after another one, or before the library's other
// rows if that isn't among them.
func (c *Client) PutAfter(ctx context.Context, l Library, collection, other string) error {
	err := c.put(ctx, row(l, collection, true)+"/move", url.Values{"after": {row(l, other, false)}})
	var status *StatusError
	if errors.As(err, &status) && status.Code >= 400 && status.Code < 500 {
		return c.PutFirst(ctx, l, collection)
	}
	return err
}

// row is what a collection is called among the rows of a library, or its address there.
func row(l Library, collection string, address bool) string {
	name := "custom.collection." + url.PathEscape(l.Key) + "." + url.PathEscape(collection)
	if !address {
		return name
	}
	return "/hubs/sections/" + url.PathEscape(l.Key) + "/manage/" + name
}

// Started reports whether the owner played any episode of a show, even a part of one.
func (c *Client) Started(ctx context.Context, show string) (bool, error) {
	var page struct {
		MediaContainer struct {
			Metadata []Held `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err := c.read(ctx, "/library/metadata/"+url.PathEscape(show)+"/allLeaves", nil, &page)
	return slices.ContainsFunc(page.MediaContainer.Metadata, Held.Played), err
}

// Played reports whether the owner played any of a title. Plex only says so of whole episodes for a show.
func (h Held) Played() bool { return h.Views > 0 || h.Viewed > 0 || h.Offset > 0 || h.LastViewed > 0 }

// Gone reports whether the server no longer has a title.
func (c *Client) Gone(ctx context.Context, key string) (bool, error) {
	_, err := c.get(ctx, "/library/metadata/"+url.PathEscape(key), nil)
	var status *StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return true, nil
	}
	return false, err
}

// Playing returns the rating keys of the films and shows that anyone is watching right now.
func (c *Client) Playing(ctx context.Context) ([]string, error) {
	var page struct {
		MediaContainer struct {
			Metadata []struct {
				RatingKey string `json:"ratingKey"`
				Show      string `json:"grandparentRatingKey"`
			} `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err := c.read(ctx, "/status/sessions", nil, &page)
	var out []string
	for _, m := range page.MediaContainer.Metadata {
		out = append(out, m.RatingKey, m.Show)
	}
	return out, err
}
