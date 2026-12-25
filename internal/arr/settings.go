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
)

var errNoHardLinks = errors.New("the app accepted hard links but didn't turn them on")

// HardLinks reports whether the app links what it imports, where it can, rather than copying it.
func (c *Client) HardLinks(ctx context.Context) (bool, error) {
	var settings map[string]any
	if err := c.get(ctx, mediaManagement, nil, &settings); err != nil {
		return false, err
	}
	on, ok := settings[hardLinks].(bool)
	if !ok {
		return false, fmt.Errorf("%s has no %s", mediaManagement, hardLinks)
	}
	return on, nil
}

// UseHardLinks has the app link what it imports.
func (c *Client) UseHardLinks(ctx context.Context) error {
	// All of them go back, as the app takes one that is missing as turned off.
	var settings map[string]any
	if err := c.get(ctx, mediaManagement, nil, &settings); err != nil {
		return err
	}
	settings[hardLinks] = true
	if err := c.do(ctx, callTimeout, http.MethodPut, fmt.Sprintf("%s/%v", mediaManagement, settings["id"]), nil, settings, nil); err != nil {
		return err
	}
	if on, err := c.HardLinks(ctx); err != nil || !on {
		return errors.Join(err, errNoHardLinks)
	}
	return nil
}
