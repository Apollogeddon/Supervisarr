package arr

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// listingFor is how long the list of every title stands in for a new one, for whoever asks with Recent.
const listingFor = 5 * time.Minute

// listing is the latest list of every title that an app returned, as it can be megabytes. It's kept as it came, so that
// whoever reads it may change what they get.
type listing struct {
	mu      sync.Mutex
	at      time.Time
	body    []byte
	changes int // how many times it was forgotten
}

// forget drops the list, as something changes in the app.
func (l *listing) forget() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.body = nil
	l.changes++
}

type recent struct{}

// Recent returns a context in which the list of every title may be one that was read a few minutes ago, unless
// something was changed since. Files that the app imported meanwhile are missing from it.
func Recent(ctx context.Context) context.Context { return context.WithValue(ctx, recent{}, true) }

// every reads the list of every title into out.
func (c *Client) every(ctx context.Context, path string, out any) error {
	c.all.mu.Lock()
	body, at, changes := c.all.body, c.all.at, c.all.changes
	c.all.mu.Unlock()
	if ctx.Value(recent{}) != nil && body != nil && time.Since(at) < listingFor {
		return json.Unmarshal(body, out)
	}
	var got json.RawMessage
	if err := c.do(ctx, callTimeout, http.MethodGet, path, nil, nil, &got); err != nil {
		return err
	}
	if err := json.Unmarshal(got, out); err != nil {
		return err
	}
	c.all.mu.Lock()
	defer c.all.mu.Unlock()
	if c.all.changes == changes {
		c.all.body, c.all.at = got, time.Now()
	}
	return nil
}
