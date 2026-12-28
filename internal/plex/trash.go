package plex

import (
	"context"
	"net/http"
	"net/url"
)

// Scan has a server look for changes in one folder of a library.
func (c *Client) Scan(ctx context.Context, l Library, folder string) error {
	res, err := c.do(ctx, http.MethodGet, "/library/sections/"+url.PathEscape(l.Key)+"/refresh", url.Values{"path": {folder}})
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// Files returns the files that a library lists, and those of them that it couldn't find. Emptying its trash forgets
// all of the latter.
func (c *Client) Files(ctx context.Context, l Library) (there, gone []string, err error) {
	kind := "1"
	if l.Type == Show {
		kind = "4" // its episodes, as a show can lack just some
	}
	var page struct {
		MediaContainer struct {
			Metadata []struct {
				Deleted int64 `json:"deletedAt"`
				Media   []struct {
					Deleted int64 `json:"deletedAt"`
					Part    []struct {
						File string `json:"file"`
					} `json:"Part"`
				} `json:"Media"`
			} `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	if err := c.read(ctx, "/library/sections/"+url.PathEscape(l.Key)+"/all", url.Values{"type": {kind}}, &page); err != nil {
		return nil, nil, err
	}
	for _, m := range page.MediaContainer.Metadata {
		for _, one := range m.Media {
			to := &gone
			if m.Deleted == 0 && one.Deleted == 0 {
				to = &there
			}
			for _, p := range one.Part {
				*to = append(*to, p.File)
			}
		}
		if m.Deleted != 0 && len(m.Media) == 0 {
			gone = append(gone, "") // it can't be told what that was
		}
	}
	return there, gone, nil
}

// EmptyTrash has a library forget the files that it couldn't find.
func (c *Client) EmptyTrash(ctx context.Context, l Library) error {
	res, err := c.do(ctx, http.MethodPut, "/library/sections/"+url.PathEscape(l.Key)+"/emptyTrash", nil)
	if err != nil {
		return err
	}
	return res.Body.Close()
}
