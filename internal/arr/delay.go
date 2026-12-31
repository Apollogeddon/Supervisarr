package arr

import (
	"context"
	"slices"
)

// Delay is how long an app waits before it takes a new release, so that better ones can turn up.
type Delay struct {
	minutes float64
	skips   bool // whether a release with this score or more doesn't wait
	score   int
}

// Holds reports whether the release is still too new. It doesn't know which quality is the highest,
// so one that could skip the wait for that is held as well.
func (d Delay) Holds(r Release) bool {
	return r.Minutes < d.minutes && (!d.skips || r.Score < d.score)
}

// Delay returns the delay for torrents of titles with the tag.
func (c *Client) Delay(ctx context.Context, tag int) (Delay, error) {
	return c.DelayFor(ctx, []int{tag})
}

// DelayFor is Delay for a title with several tags, or none.
func (c *Client) DelayFor(ctx context.Context, tags []int) (Delay, error) {
	var profiles []struct {
		Minutes float64 `json:"torrentDelay"`
		Skips   bool    `json:"bypassIfAboveCustomFormatScore"`
		Score   int     `json:"minimumCustomFormatScore"`
		Order   int     `json:"order"`
		Tags    []int   `json:"tags"`
	}
	if err := c.get(ctx, "delayprofile", nil, &profiles); err != nil {
		return Delay{}, err
	}
	var out Delay
	first := -1
	for i, p := range profiles {
		if (len(p.Tags) == 0 || slices.ContainsFunc(p.Tags, func(t int) bool { return slices.Contains(tags, t) })) && (first < 0 || p.Order < profiles[first].Order) {
			first, out = i, Delay{p.Minutes, p.Skips, p.Score}
		}
	}
	return out, nil
}
