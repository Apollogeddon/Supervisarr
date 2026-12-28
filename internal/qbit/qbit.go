// Package qbit chooses the files of a torrent through qBittorrent's API, which other clients have too.
package qbit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

const timeout = 30 * time.Second

var (
	// ErrNotFound means that the client doesn't have the torrent, or not any more.
	ErrNotFound = errors.New("the torrent client doesn't have it")
	// ErrLogin means that the client turned the username or password down.
	ErrLogin = errors.New("the torrent client turned the login down")
	// ErrFolder means that the client can't save to a folder, or not at all.
	ErrFolder = errors.New("the torrent client can't save there")
)

// Client is a torrent client.
type Client struct {
	base, username, password string
	http                     *http.Client
	// Allow is asked before anything is changed, if set.
	Allow func(context.Context) error
}

// New returns a client for the server at base. Without a username it doesn't log in.
func New(base, username, password string) *Client {
	jar, _ := cookiejar.New(nil) // never fails without options
	return &Client{base: strings.TrimRight(base, "/"), username: username, password: password, http: &http.Client{
		Jar: jar, Timeout: timeout,
		// A redirect would carry the password to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// File is a file in a torrent. Priority 0 is one that isn't wanted.
type File struct {
	Index    int     `json:"index"`
	Name     string  `json:"name"` // with its folders, the torrent's own first
	Size     int64   `json:"size"`
	Progress float64 `json:"progress"`
	Priority int     `json:"priority"`
}

// Done reports whether the whole file is there.
func (f File) Done() bool { return f.Progress >= 1 }

// Files returns the files of a torrent, or none while the client doesn't know them yet.
func (c *Client) Files(ctx context.Context, hash string) ([]File, error) {
	b, err := c.call(ctx, http.MethodGet, "torrents/files?"+url.Values{"hash": {strings.ToLower(hash)}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var out []File
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("torrents/files: %w", err)
	}
	return out, nil
}

// Hashes returns the hashes of the torrents that the client has.
func (c *Client) Hashes(ctx context.Context) ([]string, error) {
	b, err := c.call(ctx, http.MethodGet, "torrents/info", nil)
	if err != nil {
		return nil, err
	}
	var all []struct {
		Hash string `json:"hash"`
		V1   string `json:"infohash_v1"` // which the apps go by, when it has both
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, fmt.Errorf("torrents/info: %w", err)
	}
	var out []string
	for _, t := range all {
		out = append(out, t.Hash)
		if t.V1 != "" && t.V1 != t.Hash {
			out = append(out, t.V1)
		}
	}
	return out, nil
}

// Info is how a torrent is doing.
type Info struct {
	Hash     string  `json:"hash"`
	V1       string  `json:"infohash_v1"`
	State    string  `json:"state"`
	SavePath string  `json:"save_path"`
	Content  string  `json:"content_path"` // its folder, or its only file
	Size     int64   `json:"size"`         // of the files that are wanted
	Progress float64 `json:"progress"`
}

// Failed reports whether the client gave up on it.
func (i Info) Failed() bool { return i.State == "error" || i.State == "missingFiles" }

// Busy reports whether the client is moving or checking its files, so that where they are may change.
func (i Info) Busy() bool {
	return i.State == "moving" || i.State == "allocating" || strings.HasPrefix(i.State, "checking")
}

// In reports whether the torrent's files are in a folder, and stay there. Those that aren't complete yet are too.
func (i Info) In(folder string) bool {
	return !i.Busy() && !i.Failed() && path.Clean(i.SavePath) == path.Clean(folder)
}

// Infos is how all of the torrents are doing.
type Infos []Info

// Of returns one by either of its hashes.
func (all Infos) Of(hash string) (Info, bool) {
	i := slices.IndexFunc(all, func(t Info) bool {
		return hash != "" && (strings.EqualFold(t.Hash, hash) || strings.EqualFold(t.V1, hash))
	})
	if i < 0 {
		return Info{}, false
	}
	return all[i], true
}

// All returns how all of the torrents are doing.
func (c *Client) All(ctx context.Context) (Infos, error) {
	b, err := c.call(ctx, http.MethodGet, "torrents/info", nil)
	if err != nil {
		return nil, err
	}
	var all Infos
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, fmt.Errorf("torrents/info: %w", err)
	}
	return all, nil
}

// SetLocation has the client save a torrent to a folder. It answers before that is done.
func (c *Client) SetLocation(ctx context.Context, hash, folder string) error {
	if c.Allow != nil {
		if err := c.Allow(ctx); err != nil {
			return fmt.Errorf("torrents/setLocation: %w", err)
		}
	}
	_, err := c.call(ctx, http.MethodPost, "torrents/setLocation", url.Values{"hashes": {strings.ToLower(hash)}, "location": {folder}})
	var status *statusError
	switch {
	case errors.Is(err, ErrLogin):
		// The same answer is for a folder that it can't write to.
		if _, again := c.Version(ctx); again == nil {
			return fmt.Errorf("%w: it isn't allowed to", ErrFolder)
		}
	case errors.Is(err, ErrNotFound):
		return fmt.Errorf("%w: it doesn't know how", ErrFolder)
	case errors.As(err, &status) && status.code < http.StatusInternalServerError:
		return fmt.Errorf("%w: %w", ErrFolder, err)
	}
	return err
}

// Want has the client fetch the files with those indexes, or leave them out.
func (c *Client) Want(ctx context.Context, hash string, indexes []int, want bool) error {
	if len(indexes) == 0 {
		return nil
	}
	if c.Allow != nil {
		if err := c.Allow(ctx); err != nil {
			return fmt.Errorf("torrents/filePrio: %w", err)
		}
	}
	ids := make([]string, len(indexes))
	for i, n := range indexes {
		ids[i] = strconv.Itoa(n)
	}
	priority := "0"
	if want {
		priority = "1"
	}
	_, err := c.call(ctx, http.MethodPost, "torrents/filePrio", url.Values{"hash": {strings.ToLower(hash)}, "id": {strings.Join(ids, "|")}, "priority": {priority}})
	return err
}

// Delete removes a torrent and what it downloaded.
func (c *Client) Delete(ctx context.Context, hash string) error {
	if c.Allow != nil {
		if err := c.Allow(ctx); err != nil {
			return fmt.Errorf("torrents/delete: %w", err)
		}
	}
	_, err := c.call(ctx, http.MethodPost, "torrents/delete", url.Values{"hashes": {strings.ToLower(hash)}, "deleteFiles": {"true"}})
	return err
}

// Version returns the client's version.
func (c *Client) Version(ctx context.Context) (string, error) {
	b, err := c.call(ctx, http.MethodGet, "app/version", nil)
	return strings.TrimPrefix(string(b), "v"), err
}

type statusError struct {
	what string
	code int
	body string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s: status %d: %.200s", e.what, e.code, e.body)
}

// call makes a request, and logs in first if the client asks for that.
func (c *Client) call(ctx context.Context, method, at string, form url.Values) ([]byte, error) {
	b, code, err := c.send(ctx, method, at, form)
	if err != nil {
		return nil, err
	}
	if (code == http.StatusForbidden || code == http.StatusUnauthorized) && c.username != "" {
		answer, status, err := c.send(ctx, http.MethodPost, "auth/login", url.Values{"username": {c.username}, "password": {c.password}})
		if err != nil {
			return nil, err
		}
		// A wrong password is a 200 in all but the latest versions.
		if status > 299 || strings.HasPrefix(string(answer), "Fails") {
			return nil, ErrLogin
		}
		if b, code, err = c.send(ctx, method, at, form); err != nil {
			return nil, err
		}
	}
	what, _, _ := strings.Cut(at, "?")
	switch {
	case code == http.StatusForbidden || code == http.StatusUnauthorized:
		return nil, ErrLogin
	case code == http.StatusNotFound:
		return nil, fmt.Errorf("%s: %w", what, ErrNotFound)
	case code > 299:
		return nil, &statusError{what, code, string(b)}
	}
	return b, nil
}

func (c *Client) send(ctx context.Context, method, at string, form url.Values) ([]byte, int, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/api/v2/"+at, body)
	if err != nil {
		return nil, 0, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	return b, res.StatusCode, err
}
