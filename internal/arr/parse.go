package arr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// Parsed is what an app makes of the name of a file. It doesn't open the file for that.
type Parsed struct {
	Movie    int   // its ID, or 0
	Series   int   // its ID, or 0
	Episodes []int // their IDs
	Quality  Quality
	Group    string
	// Languages are as the app wants them back.
	Languages json.RawMessage
	// Titles and Year are what the name says of a film, whether the app has that film or not.
	Titles []string
	Year   int
}

type parsedInfo struct {
	Titles  []string `json:"movieTitles"`
	Year    int      `json:"year"`
	Quality Quality  `json:"quality"`
	Group   string   `json:"releaseGroup"`
}

// Parse reads the name of a release or file, without its extension, which would pass for a quality.
func (c *Client) Parse(ctx context.Context, name string) (Parsed, error) {
	type title struct {
		ID int `json:"id"`
	}
	var got struct {
		Movie     *title          `json:"movie"`
		Series    *title          `json:"series"`
		Episodes  []title         `json:"episodes"`
		Languages json.RawMessage `json:"languages"`
		ForMovie  *parsedInfo     `json:"parsedMovieInfo"`
		ForShow   *parsedInfo     `json:"parsedEpisodeInfo"`
	}
	if err := c.get(ctx, "parse", url.Values{"title": {name}}, &got); err != nil {
		return Parsed{}, err
	}
	p := Parsed{Languages: got.Languages}
	if got.Movie != nil {
		p.Movie = got.Movie.ID
	}
	if got.Series != nil {
		p.Series = got.Series.ID
	}
	for _, e := range got.Episodes {
		p.Episodes = append(p.Episodes, e.ID)
	}
	for _, info := range []*parsedInfo{got.ForMovie, got.ForShow} {
		if info != nil {
			p.Quality, p.Group, p.Titles, p.Year = info.Quality, info.Group, info.Titles, info.Year
		}
	}
	return p, nil
}

// file is what a manual import needs to know about a file, the way the app has it. It keeps the hash as it's
// given, and only knows the release by the one it wrote itself, which is in capitals.
func (p Parsed) file(path, hash string) map[string]any {
	f := map[string]any{"path": path, "downloadId": strings.ToUpper(hash), "quality": p.Quality}
	if len(p.Languages) > 0 {
		f["languages"] = p.Languages
	}
	if p.Group != "" {
		f["releaseGroup"] = p.Group
	}
	return f
}

// importFile has the app import one file of a download, and leave the download as it is. Copy is a
// hard link when those are on. The app may log an error after the import when it doesn't track the
// download any more; the ID is still worth sending, as it says which release the file is from.
func (c *Client) importFile(ctx context.Context, file map[string]any) error {
	_, err := c.startImport(ctx, file)
	return err
}

// startImport is importFile, and returns the ID of the command that does it. The app replaces the file
// that is there, whatever it thinks of either, once it has opened the new one.
func (c *Client) startImport(ctx context.Context, files ...map[string]any) (int, error) {
	var started struct {
		ID int `json:"id"`
	}
	err := c.do(ctx, callTimeout, http.MethodPost, "command", nil, map[string]any{"name": "ManualImport", "importMode": "copy", "files": files}, &started)
	return started.ID, err
}

// Allowed returns the IDs of the qualities that a profile takes.
func (c *Client) Allowed(ctx context.Context, profile int) (map[int]bool, error) {
	type item struct {
		Allowed bool `json:"allowed"`
		Quality *struct {
			ID int `json:"id"`
		} `json:"quality"`
	}
	var profiles []struct {
		ID    int `json:"id"`
		Items []struct {
			item
			Items []item `json:"items"` // of a group, which is allowed as one
		} `json:"items"`
	}
	if err := c.get(ctx, "qualityprofile", nil, &profiles); err != nil {
		return nil, err
	}
	out := map[int]bool{}
	for _, p := range profiles {
		if p.ID != profile {
			continue
		}
		for _, i := range p.Items {
			for _, q := range append(i.Items, i.item) {
				if i.Allowed && q.Quality != nil {
					out[q.Quality.ID] = true
				}
			}
		}
	}
	return out, nil
}
