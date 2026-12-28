package arr

import (
	"context"
	"net/http"
	"strconv"
)

// What it takes to point a title at another folder and back. The app only changes what it has on record: no file
// is moved, and one that is left behind is there again once its folder is the title's.

// MoveIn points a title at a folder, with p's tag and profile. Its files stay where they are.
func (r *Radarr) MoveIn(ctx context.Context, id int, p Placement) error {
	return r.do(ctx, callTimeout, http.MethodPut, "movie/editor", nil, p.editIn("movieIds", id), nil)
}

// MoveIn points a show at a folder, as Radarr's does for a movie.
func (s *Sonarr) MoveIn(ctx context.Context, id int, p Placement) error {
	return s.do(ctx, callTimeout, http.MethodPut, "series/editor", nil, p.editIn("seriesIds", id), nil)
}

func (p Placement) editIn(ids string, id int) map[string]any {
	out := p.edit(ids, id, false)
	out["applyTags"] = "add"
	return out
}

// RescanNow is Rescan, and returns the ID of the command that does it.
func (r *Radarr) RescanNow(ctx context.Context, id int) (int, error) {
	return r.start(ctx, map[string]any{"name": "RescanMovie", "movieId": id})
}

// RescanNow is Rescan, and returns the ID of the command that does it.
func (s *Sonarr) RescanNow(ctx context.Context, id int) (int, error) {
	return s.start(ctx, map[string]any{"name": "RescanSeries", "seriesId": id})
}

func (c *Client) start(ctx context.Context, command map[string]any) (int, error) {
	var started struct {
		ID int `json:"id"`
	}
	err := c.do(ctx, callTimeout, http.MethodPost, "command", nil, command, &started)
	return started.ID, err
}

// DeleteFile deletes a file of a movie from the disk.
func (r *Radarr) DeleteFile(ctx context.Context, file int) error {
	return r.do(ctx, callTimeout, http.MethodDelete, "moviefile/"+strconv.Itoa(file), nil, nil, nil)
}

// DeleteFile deletes a file of a show from the disk.
func (s *Sonarr) DeleteFile(ctx context.Context, file int) error {
	return s.do(ctx, callTimeout, http.MethodDelete, "episodefile/"+strconv.Itoa(file), nil, nil, nil)
}

// GoOn has Radarr fetch a movie by itself again, as before Unmonitor.
func (r *Radarr) GoOn(ctx context.Context, id int) error { return r.Monitor(ctx, id) }

// GoOn has Sonarr fetch a show by itself again, as before Unmonitor: its episodes still say which.
func (s *Sonarr) GoOn(ctx context.Context, id int) error {
	return s.do(ctx, callTimeout, http.MethodPut, "series/editor", nil, map[string]any{"seriesIds": []int{id}, "monitored": true}, nil)
}
