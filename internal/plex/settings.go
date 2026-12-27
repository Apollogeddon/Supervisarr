package plex

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Setting is one of a server's or library's settings.
type Setting struct {
	ID    string `json:"id"`
	Value any    `json:"value"`
}

// On reports whether the setting has Plex do anything, now or on a schedule.
func (s Setting) On() bool {
	switch strings.ToLower(fmt.Sprint(s.Value)) {
	case "", "0", "false", "never", "<nil>":
		return false
	}
	return true
}

// Settings returns a library's settings.
func (c *Client) Settings(ctx context.Context, l Library) ([]Setting, error) {
	page, err := c.get(ctx, "/library/sections/"+url.PathEscape(l.Key)+"/prefs", nil)
	return page.MediaContainer.Setting, err
}

// TurnOff turns off settings of a library, by ID.
func (c *Client) TurnOff(ctx context.Context, l Library, ids ...string) error {
	query := url.Values{"agent": {l.Agent}} // Plex wants it along with any change
	for _, id := range ids {
		query.Set("prefs["+id+"]", "0")
	}
	return c.put(ctx, "/library/sections/"+url.PathEscape(l.Key), query)
}

// Change changes one setting of a library, by ID.
func (c *Client) Change(ctx context.Context, l Library, id, value string) error {
	return c.put(ctx, "/library/sections/"+url.PathEscape(l.Key), url.Values{"agent": {l.Agent}, "prefs[" + id + "]": {value}})
}

// SetLanguage changes the language of a library's details.
func (c *Client) SetLanguage(ctx context.Context, l Library, language string) error {
	return c.put(ctx, "/library/sections/"+url.PathEscape(l.Key), url.Values{"agent": {l.Agent}, "language": {language}})
}

// ServerSettings returns the settings of the whole server.
func (c *Client) ServerSettings(ctx context.Context) ([]Setting, error) {
	page, err := c.get(ctx, "/:/prefs", nil)
	return page.MediaContainer.Setting, err
}

// ChangeServer changes settings of the whole server, by ID.
func (c *Client) ChangeServer(ctx context.Context, values map[string]string) error {
	query := url.Values{}
	for id, v := range values {
		query.Set(id, v)
	}
	return c.put(ctx, "/:/prefs", query)
}

func (c *Client) put(ctx context.Context, path string, query url.Values) error {
	return c.send(ctx, http.MethodPut, path, query)
}

// send makes a request whose reply says nothing more than that it worked.
func (c *Client) send(ctx context.Context, method, path string, query url.Values) error {
	res, err := c.do(ctx, method, path, query)
	if err != nil {
		return err
	}
	return res.Body.Close()
}
