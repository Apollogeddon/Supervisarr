package arr

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Message is something that an app says is wrong with it.
type Message struct {
	Source string `json:"source"` // the check that it's from, such as IndexerStatusCheck
	Type   string `json:"type"`   // notice, warning or error
	Text   string `json:"message"`
}

// Messages returns what the app found wrong when it last checked itself.
func (c *Client) Messages(ctx context.Context) ([]Message, error) {
	var out []Message
	err := c.get(ctx, "health", nil, &out)
	return out, err
}

// Indexer is an indexer as an app has it set up.
type Indexer struct {
	Name        string `json:"name"`
	RSS         bool   `json:"enableRss"`
	Automatic   bool   `json:"enableAutomaticSearch"`
	Interactive bool   `json:"enableInteractiveSearch"` // which is how supervisarr searches
	Searches    bool   `json:"supportsSearch"`
	// Address is where it is, to tell whether two apps mean the same one. It can have a key in it.
	Address string `json:"-"`
}

// UnmarshalJSON finds the address among the settings, which differ by kind of indexer.
func (i *Indexer) UnmarshalJSON(b []byte) error {
	type plain Indexer
	var in struct {
		plain
		Fields []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	*i = Indexer(in.plain)
	for _, name := range []string{"baseUrl", "apiPath"} {
		for _, f := range in.Fields {
			if value, ok := f.Value.(string); ok && f.Name == name {
				i.Address += strings.TrimRight(value, "/")
			}
		}
	}
	return nil
}

// InUse reports whether the app uses the indexer for anything.
func (i Indexer) InUse() bool { return i.RSS || i.Automatic || i.Interactive }

// CanSearch reports whether supervisarr can search it through the app.
func (i Indexer) CanSearch() bool { return i.Interactive && i.Searches }

// Indexers returns every indexer. It doesn't have the app contact any.
func (c *Client) Indexers(ctx context.Context) ([]Indexer, error) {
	var out []Indexer
	err := c.get(ctx, "indexer", nil, &out)
	return out, err
}

// indexerChecks are the checks that a switched off indexer sets off.
var indexerChecks = []string{"IndexerStatusCheck", "IndexerLongTermStatusCheck"}

// SwitchedOff returns the names of the indexers that the app has switched off after failures. This is
// the only place where it says so. ok is false when the message can't be read.
func (m Message) SwitchedOff(indexers []Indexer) (names []string, ok bool) {
	if !slices.Contains(indexerChecks, m.Source) {
		return nil, false
	}
	var inUse []string
	for _, i := range indexers {
		if i.InUse() {
			inUse = append(inUse, i.Name)
		}
	}
	// The text is in the app's own language, so only the names at its end are known.
	for at := range m.Text {
		if names := split(m.Text[at:], inUse); names != nil {
			return names, true
		}
	}
	// It's an error, and without names, when it's about all of them.
	return inUse, m.Type == "error" && len(inUse) > 0
}

// split takes a list apart into the names it's made of, which can have commas of their own.
func split(text string, names []string) []string {
	for _, name := range names {
		rest, ok := strings.CutPrefix(text, name)
		if !ok || name == "" {
			continue
		}
		if rest == "" {
			return []string{name}
		}
		if rest, ok = strings.CutPrefix(rest, ", "); !ok {
			continue
		}
		if more := split(rest, names); more != nil {
			return append([]string{name}, more...)
		}
	}
	return nil
}

// Folder is a root folder with what the app can tell about it.
type Folder struct {
	RootFolder
	Accessible bool   `json:"accessible"`
	Total      *int64 `json:"totalSpace"` // only Sonarr says
}

// Folders returns every root folder.
func (c *Client) Folders(ctx context.Context) ([]Folder, error) {
	var out []Folder
	err := c.get(ctx, "rootfolder", nil, &out)
	return out, err
}

// Disk is something mounted where the app runs.
type Disk struct {
	Path  string `json:"path"`
	Free  int64  `json:"freeSpace"`
	Total int64  `json:"totalSpace"`
}

// Disks returns the disks that the app can see.
func (c *Client) Disks(ctx context.Context) ([]Disk, error) {
	var out []Disk
	err := c.get(ctx, "diskspace", nil, &out)
	return out, err
}

// IsEmpty reports whether a folder has no folders in it. One that can't be read looks the same.
func (c *Client) IsEmpty(ctx context.Context, path string) (bool, error) {
	var in struct {
		Folders []struct{} `json:"directories"`
	}
	err := c.get(ctx, "filesystem", url.Values{"path": {path}, "allowFoldersWithoutTrailingSlashes": {"true"}}, &in)
	return len(in.Folders) == 0, err
}

// InUse reports whether there is anything in a folder of a root folder.
func (c *Client) InUse(ctx context.Context, root, path string) (bool, error) {
	type entry struct {
		Path string `json:"path"`
	}
	look := func(at string) (folders, files []entry, err error) {
		var in struct {
			Folders []entry `json:"directories"`
			Files   []entry `json:"files"`
		}
		err = c.get(ctx, "filesystem", url.Values{"path": {at}, "allowFoldersWithoutTrailingSlashes": {"true"}, "includeFiles": {"true"}}, &in)
		return in.Folders, in.Files, err
	}
	// It answers with what is in the folder above for one that isn't there.
	folders, _, err := look(root)
	if err != nil || !slices.ContainsFunc(folders, func(f entry) bool { return strings.TrimRight(f.Path, "/") == strings.TrimRight(path, "/") }) {
		return false, err
	}
	folders, files, err := look(path)
	return len(folders)+len(files) > 0, err
}

// Shelved is a title with where the app keeps it.
type Shelved struct {
	Details
	ID         int    `json:"id"`
	Tags       []int  `json:"tags"`
	Path       string `json:"path"`
	Monitored  bool   `json:"monitored"`
	HasFile    bool   `json:"hasFile"` // of a movie
	Statistics struct {
		Files int `json:"episodeFileCount"`
	} `json:"statistics"` // of a show
}

// HasFiles reports whether there should be anything in the title's folder.
func (t Shelved) HasFiles() bool { return t.HasFile || t.Statistics.Files > 0 }

// In reports whether the title is kept in a root folder.
func (t Shelved) In(root string) bool {
	return strings.HasPrefix(t.Path, strings.TrimRight(root, "/")+"/")
}

// Shelved returns every movie.
func (r *Radarr) Shelved(ctx context.Context) ([]Shelved, error) {
	var out []Shelved
	err := r.get(ctx, "movie", nil, &out)
	return out, err
}

// Shelved returns every show.
func (s *Sonarr) Shelved(ctx context.Context) ([]Shelved, error) {
	var out []Shelved
	err := s.get(ctx, "series", nil, &out)
	return out, err
}

// Refusal is a finished download that the app can't import. Movie and Series are 0 when it can't
// tell what the download is of.
type Refusal struct {
	Movie int `json:"movieId"`
	Download
	Said []struct {
		About   string   `json:"title"` // the release or a file
		Reasons []string `json:"messages"`
	} `json:"statusMessages"`
}

// Reasons is why, without saying anything twice.
func (r Refusal) Reasons() []string {
	var out []string
	for _, s := range r.Said {
		for _, why := range s.Reasons {
			if !slices.Contains(out, why) {
				out = append(out, why)
			}
		}
	}
	return out
}

// Refusals returns the downloads that can't be imported, once each.
func (c *Client) Refusals(ctx context.Context) ([]Refusal, error) {
	var out []Refusal
	seen := map[string]bool{}
	for n, got := 1, 0; ; n++ {
		var page struct {
			Total   int       `json:"totalRecords"`
			Records []Refusal `json:"records"`
		}
		query := url.Values{"page": {strconv.Itoa(n)}, "pageSize": {"1000"}, "includeUnknownMovieItems": {"true"}, "includeUnknownSeriesItems": {"true"}}
		if err := c.get(ctx, "queue", query, &page); err != nil {
			return nil, err
		}
		for _, r := range page.Records {
			if r.Hash == "" {
				r.Hash = strconv.Itoa(r.QueueID)
			}
			if r.Refused() && !seen[r.Hash] {
				seen[r.Hash] = true
				out = append(out, r)
			}
		}
		if got += len(page.Records); len(page.Records) == 0 || got >= page.Total {
			return out, nil
		}
	}
}
