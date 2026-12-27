package plex

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// AccountURL serves the settings of an account.
const AccountURL = "https://plex.tv"

// The sources of titles outside the server's libraries that an account can turn on or off.
const (
	DiscoverSource = "includeDiscoverSource"   // the Discover page
	SearchSource   = "includeMetadataInSearch" // titles from anywhere in search
	FreeSource     = "tv.plex.provider.vod"    // the films and shows that Plex streams
	LiveSource     = "tv.plex.provider.epg"    // the live channels that Plex streams
	HistorySource  = "scrobbling"              // the watch history, which Plex suggests titles by
)

// What a source can be set to. It can also be off for managed users alone, which leaves it on for the owner.
const (
	SourceOn  = "opt_in"
	SourceOff = "opt_out"
)

// Sources returns what each source is set to, and the account's ID, which SetSource takes.
func (c *Client) Sources(ctx context.Context) (sources map[string]string, account string, err error) {
	var user struct {
		UUID string `json:"uuid"`
	}
	if err := c.read(ctx, "/api/v2/user", nil, &user); err != nil {
		return nil, "", err
	}
	if user.UUID == "" {
		return nil, "", errors.New("plex: the account has no ID")
	}
	err = c.read(ctx, sourcesOf(user.UUID), nil, &sources)
	return sources, user.UUID, err
}

// SetSource turns a source on or off.
func (c *Client) SetSource(ctx context.Context, account, source, to string) error {
	return c.send(ctx, http.MethodPost, sourcesOf(account), url.Values{"key": {source}, "value": {to}})
}

func sourcesOf(account string) string {
	return "/api/v2/user/" + url.PathEscape(account) + "/settings/opt_outs"
}
