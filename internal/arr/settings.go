package arr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

const (
	mediaManagement = "config/mediamanagement"
	hardLinks       = "copyUsingHardlinks"
	sweepsFolders   = "deleteEmptyFolders"
	readsVideos     = "enableMediaInfo"
)

var errNoHardLinks = errors.New("the app accepted hard links but didn't turn them on")

// HardLinks reports whether the app links what it imports, where it can, rather than copying it.
func (c *Client) HardLinks(ctx context.Context) (bool, error) {
	_, on, err := c.handling(ctx, hardLinks)
	return on, err
}

// UseHardLinks has the app link what it imports.
func (c *Client) UseHardLinks(ctx context.Context) error {
	if err := c.handle(ctx, hardLinks, true); err != nil {
		return err
	}
	if on, err := c.HardLinks(ctx); err != nil || !on {
		return errors.Join(err, errNoHardLinks)
	}
	return nil
}

// ReadsVideos reports whether the app reads what is in each video.
func (c *Client) ReadsVideos(ctx context.Context) (bool, error) {
	_, on, err := c.handling(ctx, readsVideos)
	return on, err
}

// SweepsFolders reports whether the app deletes a folder along with the last file in it.
func (c *Client) SweepsFolders(ctx context.Context) (bool, error) {
	_, on, err := c.handling(ctx, sweepsFolders)
	return on, err
}

// SweepFolders sets whether it does.
func (c *Client) SweepFolders(ctx context.Context, on bool) error {
	return c.handle(ctx, sweepsFolders, on)
}

// handling reads how the app handles files, and whether one of those settings is on.
func (c *Client) handling(ctx context.Context, name string) (settings map[string]any, on bool, err error) {
	if err := c.get(ctx, mediaManagement, nil, &settings); err != nil {
		return nil, false, err
	}
	on, ok := settings[name].(bool)
	if !ok {
		return nil, false, fmt.Errorf("%s has no %s", mediaManagement, name)
	}
	return settings, on, nil
}

func (c *Client) handle(ctx context.Context, name string, on bool) error {
	// All of them go back, as the app takes one that is missing as turned off.
	settings, _, err := c.handling(ctx, name)
	if err != nil {
		return err
	}
	settings[name] = on
	return c.do(ctx, callTimeout, http.MethodPut, fmt.Sprintf("%s/%v", mediaManagement, settings["id"]), nil, settings, nil)
}
