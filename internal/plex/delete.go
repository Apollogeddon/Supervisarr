package plex

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Copy is one version of a film or episode, which can be in several files.
type Copy struct {
	item, media string
	only        bool // it's the only version
	Files       []string
}

// Copies returns the versions in a library that are made up of nothing but those files.
func (c *Client) Copies(ctx context.Context, l Library, files map[string]bool) ([]Copy, error) {
	kind := "1"
	if l.Type == Show {
		kind = "4" // its episodes
	}
	var page struct {
		MediaContainer struct {
			Metadata []struct {
				Key   string `json:"ratingKey"`
				Media []struct {
					ID   int `json:"id"`
					Part []struct {
						File string `json:"file"`
					} `json:"Part"`
				} `json:"Media"`
			} `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	if err := c.read(ctx, "/library/sections/"+url.PathEscape(l.Key)+"/all", url.Values{"type": {kind}}, &page); err != nil {
		return nil, err
	}
	var out []Copy
	for _, m := range page.MediaContainer.Metadata {
		for _, one := range m.Media {
			v, ours := Copy{item: m.Key, media: strconv.Itoa(one.ID), only: len(m.Media) == 1}, len(one.Part) > 0 && m.Key != "" && one.ID != 0
			for _, p := range one.Part {
				v.Files, ours = append(v.Files, p.File), ours && files[p.File]
			}
			if ours {
				out = append(out, v)
			}
		}
	}
	return out, nil
}

// Delete deletes the files of a version, which the server only does when it's set to allow that.
func (c *Client) Delete(ctx context.Context, v Copy) error {
	path := "/library/metadata/" + url.PathEscape(v.item)
	if !v.only {
		path += "/media/" + url.PathEscape(v.media)
	}
	res, err := c.do(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// Playing reports whether someone is watching what any of those are a version of.
func (c *Client) Playing(ctx context.Context, all []Copy) (bool, error) {
	page, err := c.get(ctx, "/status/sessions", nil)
	if err != nil {
		return false, err
	}
	for _, i := range page.MediaContainer.Metadata {
		for _, v := range all {
			if i.RatingKey == v.item {
				return true, nil
			}
		}
	}
	return false, nil
}
