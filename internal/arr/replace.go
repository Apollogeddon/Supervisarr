package arr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What it takes to put a new copy in the place of another.

// PackFile is a video in a download, and the episodes that Sonarr finds in it.
type PackFile struct {
	Path     string
	Size     int64
	Episodes []int
	Movie    int      // that Radarr finds in it, or 0
	Against  []string // what the app has against importing it, but for what is there already
	found    []struct {
		ID     int `json:"id"`
		Series int `json:"seriesId"`
	}
	details map[string]json.RawMessage
}

// file is what an import needs of it. The hash is as in Parsed.file.
func (f PackFile) file(hash string) map[string]any {
	file := map[string]any{"path": f.Path, "downloadId": strings.ToUpper(hash)}
	for _, k := range []string{"quality", "languages", "releaseGroup", "indexerFlags", "releaseType"} {
		if v, ok := f.details[k]; ok {
			file[k] = v
		}
	}
	return file
}

// filesIn returns the videos in a folder.
func (c *Client) filesIn(ctx context.Context, folder string) ([]PackFile, error) {
	var files []map[string]json.RawMessage
	// Not with the title's ID, or the app looks in its own folder instead. It reads the start of
	// every file, which can take a stream a while.
	err := c.do(ctx, c.SearchTimeout, http.MethodGet, "manualimport",
		url.Values{"folder": {folder}, "filterExistingFiles": {"false"}}, nil, &files)
	var out []PackFile
	for _, f := range files {
		p := PackFile{details: f}
		if json.Unmarshal(f["path"], &p.Path) != nil {
			continue
		}
		_ = json.Unmarshal(f["size"], &p.Size) // only to tell which is the longest
		if e, ok := f["episodes"]; ok && json.Unmarshal(e, &p.found) != nil {
			continue
		}
		var movie struct {
			ID int `json:"id"`
		}
		if m, ok := f["movie"]; ok && json.Unmarshal(m, &movie) == nil {
			p.Movie = movie.ID
		}
		p.Against = against(f["rejections"])
		out = append(out, p)
	}
	return out, err
}

// AllFilesIn returns the videos in a download's folder, with the episodes that Sonarr finds in each of any show.
func (c *Client) AllFilesIn(ctx context.Context, folder string) ([]PackFile, error) {
	files, err := c.filesIn(ctx, folder)
	for i, f := range files {
		for _, e := range f.found {
			files[i].Episodes = append(files[i].Episodes, e.ID)
		}
	}
	return files, err
}

// FilesIn returns the videos in a download's folder.
func (r *Radarr) FilesIn(ctx context.Context, folder string) ([]PackFile, error) {
	return r.filesIn(ctx, folder)
}

// replaces is what an app has against a file only because of the one that is there, or because a
// download is taken for less than all of it.
var replaces = []string{
	"Not an upgrade", "Not a ", "Existing ", "Episode file already imported", "Movie file already imported", "Episode has already been imported",
	"Movie has already been imported", "Episode file on disk contains more episodes", "File is in a season ",
}

// against returns the reasons that hold for a file that is to replace another.
func against(rejections json.RawMessage) []string {
	var all []struct {
		Reason string `json:"reason"`
	}
	if len(rejections) == 0 || json.Unmarshal(rejections, &all) != nil {
		return nil
	}
	var out []string
	for _, r := range all {
		if !slices.ContainsFunc(replaces, func(start string) bool { return strings.HasPrefix(r.Reason, start) }) &&
			!strings.Contains(r.Reason, "the grabbed release") && !strings.Contains(r.Reason, "unexpected considering the") {
			out = append(out, r.Reason)
		}
	}
	return out
}

// check has the app open one file and say what it has against importing it. It fails for one that it
// can't find.
func (c *Client) check(ctx context.Context, file map[string]any) ([]string, error) {
	in := map[string]any{"id": 1}
	for k, v := range file {
		in[k] = v
	}
	var out []struct {
		Rejections json.RawMessage `json:"rejections"`
	}
	if err := c.do(ctx, c.SearchTimeout, http.MethodPost, "manualimport", nil, []any{in}, &out); err != nil {
		return nil, err
	}
	if len(out) != 1 {
		return nil, errors.New("manualimport: no answer about the file")
	}
	return against(out[0].Rejections), nil
}

// Take is one file to import, and what it's for.
type Take struct {
	Movie    int
	Series   int
	Season   int
	Episodes []int
	Path     string
	file     map[string]any
}

// TakeParsed is the file at path, going by its name.
func TakeParsed(path, hash string, p Parsed) Take { return Take{Path: path, file: p.file(path, hash)} }

// TakeFile is a file that the app has looked at.
func TakeFile(f PackFile, hash string) Take { return Take{Path: f.Path, file: f.file(hash)} }

func (t Take) body() map[string]any {
	if t.Movie != 0 {
		t.file["movieId"] = t.Movie
	} else {
		t.file["seriesId"], t.file["seasonNumber"], t.file["episodeIds"] = t.Series, t.Season, t.Episodes
	}
	return t.file
}

// Check returns what the app has against importing a file, but for what it would replace.
func (c *Client) Check(ctx context.Context, t Take) ([]string, error) { return c.check(ctx, t.body()) }

// Replace has the app put a file in the place of what is there, and returns the ID of the command.
func (c *Client) Replace(ctx context.Context, t Take) (int, error) {
	return c.startImport(ctx, t.body())
}

// ImportAll is Replace for the files of one download, which the app then finishes with as a whole.
func (c *Client) ImportAll(ctx context.Context, all []Take) (int, error) {
	var files []map[string]any
	for _, t := range all {
		files = append(files, t.body())
	}
	return c.startImport(ctx, files...)
}

// Busy reports whether a command is still to finish. The app forgets old ones, which have.
func (c *Client) Busy(ctx context.Context, command int) (bool, error) {
	var got struct {
		Status string `json:"status"`
	}
	err := c.get(ctx, "command/"+strconv.Itoa(command), nil, &got)
	var status *StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return false, nil
	}
	return got.Status == "queued" || got.Status == "started", err
}

// Scanning reports whether the app has yet to look, or is looking, for the files of a title on disk. It does for one that
// was just added, and doesn't know of any until then.
func (c *Client) Scanning(ctx context.Context, id int) (bool, error) {
	var all []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		Body   struct {
			Movie  int   `json:"movieId"`
			Movies []int `json:"movieIds"`
			Series int   `json:"seriesId"`
			Shows  []int `json:"seriesIds"`
		} `json:"body"`
	}
	err := c.get(ctx, "command", nil, &all)
	for _, one := range all {
		if one.Status != "queued" && one.Status != "started" || !strings.HasPrefix(one.Name, "Refresh") && !strings.HasPrefix(one.Name, "Rescan") {
			continue
		}
		if b := one.Body; b.Movie == id || b.Series == id || slices.Contains(b.Movies, id) || slices.Contains(b.Shows, id) {
			return true, err
		}
	}
	return false, err
}

// Past is the history of a title.
type Past struct{ records []historyRecord }

// Origin is the download that a file came from. It's empty when the app doesn't know.
type Origin struct {
	Hash string
	Path string // of the file in it
	At   time.Time
}

// Past returns the history of a movie.
func (r *Radarr) Past(ctx context.Context, id int) (Past, error) {
	h, err := r.history(ctx, id)
	return Past{h}, err
}

// Past returns the history of a show.
func (s *Sonarr) Past(ctx context.Context, series int) (Past, error) {
	h, err := s.history(ctx, series)
	return Past{h}, err
}

// Origin returns where the latest file of an episode came from, or that of a movie with 0.
func (p Past) Origin(episode int) Origin {
	var out Origin
	for _, h := range p.records {
		if h.EventType == "downloadFolderImported" && (episode == 0 || h.EpisodeID == episode) && !h.Date.Before(out.At) {
			out = Origin{Hash: h.Hash, Path: h.Data.Dropped, At: h.Date}
		}
	}
	return out
}

// Source is Origin for a file that is there now: it's empty when the latest import was of another.
func (p Past) Source(episode int, f HeldFile) Origin {
	var latest historyRecord
	for _, h := range p.records {
		if h.EventType == "downloadFolderImported" && (episode == 0 || h.EpisodeID == episode) && !h.Date.Before(latest.Date) {
			latest = h
		}
	}
	size, err := strconv.ParseInt(latest.Data.Size, 10, 64)
	if err == nil && size > 0 && size != f.Size || (err != nil || size <= 0) && (f.Path == "" || lastOf(latest.Data.Imported) != lastOf(f.Path)) {
		return Origin{}
	}
	return Origin{Hash: latest.Hash, Path: latest.Data.Dropped, At: latest.Date}
}

// lastOf returns the last part of a path, which may be of Windows.
func lastOf(p string) string { return p[strings.LastIndexAny(p, `/\`)+1:] }

// Took returns when an episode, or the movie with 0, was last imported from a download, or the zero time.
func (p Past) Took(episode int, hash string) time.Time {
	var out time.Time
	for _, h := range p.records {
		if h.EventType == "downloadFolderImported" && (episode == 0 || h.EpisodeID == episode) && strings.EqualFold(h.Hash, hash) && h.Date.After(out) {
			out = h.Date
		}
	}
	return out
}

// Names returns the names of the release that a download is, or that the file came from without a hash.
func (p Past) Names(episode int, hash string) []string { return releaseNames(p.records, episode, hash) }

// GrabbedAs returns the ID of the download that a release was grabbed as since then, or "".
func (p Past) GrabbedAs(release string, since time.Time) string {
	return grabbedAs(slices.DeleteFunc(slices.Clone(p.records), func(h historyRecord) bool { return h.Date.Before(since) }), release)
}

// Downloads returns the downloads that the app grabbed or imported from, with the name of the release.
func (p Past) Downloads() map[string]string {
	out := map[string]string{}
	for _, h := range p.records {
		if hash := strings.ToLower(h.Hash); hash != "" && (h.EventType == "grabbed" || out[hash] == "") {
			out[hash] = h.Source
		}
	}
	return out
}

// InUse returns the downloads that the latest files of a show came from: those of the episodes that has says are
// there, and the last one of all. With each is where its latest file was in it.
func (p Past) InUse(has func(episode int) bool) map[string]string {
	latest, places := map[int]historyRecord{}, map[string]historyRecord{}
	var last historyRecord
	for _, h := range p.records {
		if h.EventType != "downloadFolderImported" {
			continue
		}
		if !h.Date.Before(latest[h.EpisodeID].Date) {
			latest[h.EpisodeID] = h
		}
		if hash := strings.ToLower(h.Hash); !h.Date.Before(places[hash].Date) {
			places[hash] = h
		}
		if !h.Date.Before(last.Date) {
			last = h
		}
	}
	out := map[string]string{}
	for episode, h := range latest {
		if hash := strings.ToLower(h.Hash); hash != "" && (has(episode) || strings.EqualFold(h.Hash, last.Hash)) {
			out[hash] = places[hash].Data.Dropped
		}
	}
	return out
}

// GrabbedAt returns when the app last grabbed a download, or the zero time when it didn't.
func (p Past) GrabbedAt(hash string) time.Time {
	var out time.Time
	for _, h := range p.records {
		if h.EventType == "grabbed" && hash != "" && strings.EqualFold(h.Hash, hash) && h.Date.After(out) {
			out = h.Date
		}
	}
	return out
}

// GrabbedFor reports whether an episode is one that a download was grabbed for. The app lists every one that
// its name claims. It is when nothing is known of the download.
func (p Past) GrabbedFor(episode int, hash string) bool {
	known := false
	for _, h := range p.records {
		if h.EventType == "grabbed" && strings.EqualFold(h.Hash, hash) {
			if known = true; h.EpisodeID == episode {
				return true
			}
		}
	}
	return !known
}

// HeldFile is a file that an app has.
type HeldFile struct {
	ID        int             `json:"id"`
	Size      int64           `json:"size"`
	Added     time.Time       `json:"dateAdded"`
	Score     int             `json:"customFormatScore"`
	Quality   Quality         `json:"quality"`
	Season    int             `json:"seasonNumber"`
	Media     Media           `json:"mediaInfo"`
	Languages json.RawMessage `json:"languages"`
	Formats   []struct {
		ID int `json:"id"`
	} `json:"customFormats"`
	// Name and Group are of the release that it's from, as far as the app knows.
	Name  string `json:"sceneName"`
	Group string `json:"releaseGroup"`
	Path  string `json:"relativePath"` // within the title's folder
	// Edition is of a film, such as Extended.
	Edition string `json:"edition"`
}

var (
	fromTV   = regexp.MustCompile(`(?i)\b[HPS]DTV\b`)
	fromWeb  = regexp.MustCompile(`(?i)\bWEB(?:[-. ]?(Rip)|[-. ]?DL)?\b`)
	fromDisc = regexp.MustCompile(`(?i)\b(Blu-?Ray|BDRip|BRRip)\b`)
)

// Called returns the name of a file's quality, see Called.
func (f HeldFile) Called() string { return Called(f.Quality.Quality.Name, f.Name) }

// Called returns the name of a release's quality, see Called.
func (r Release) Called() string { return Called(r.Quality.Quality.Name, r.Title) }

// Called is the name of a quality by what a release calls itself. An app takes what it can't place for a TV recording,
// even when the name says otherwise. When that has no source, only the resolution is left, as in 1080p.
func Called(quality, release string) string {
	lines, ok := strings.CutPrefix(quality, "HDTV-")
	if !ok || fromTV.MatchString(release) {
		return quality
	}
	if fromDisc.MatchString(release) {
		return "Bluray-" + lines
	}
	switch web := fromWeb.FindStringSubmatch(release); {
	case web == nil:
		return lines
	case web[1] != "":
		return "WEBRip-" + lines
	}
	return "WEBDL-" + lines
}

// Label is what an app knows of the release that a file is from, and can't tell from the file itself.
type Label struct {
	Quality   Quality         `json:"quality"`
	Languages json.RawMessage `json:"languages,omitempty"`
	Name      string          `json:"sceneName,omitempty"`
	Group     string          `json:"releaseGroup,omitempty"`
	Edition   string          `json:"edition,omitempty"`
}

// Label returns that of a file. dropped is where the download had it, or "": the apps go by that name when the
// release had none that they keep.
func (f HeldFile) Label(dropped string) Label {
	l := Label{Quality: f.Quality, Languages: f.Languages, Name: f.Name, Group: f.Group, Edition: f.Edition}
	if l.Name == "" && dropped != "" {
		name := lastOf(dropped)
		l.Name = Dotted(strings.TrimSuffix(name, path.Ext(name)))
	}
	return l
}

// Dotted returns the name of a release as the apps take it for a file: without spaces.
func Dotted(name string) string { return strings.Join(strings.Fields(name), ".") }

// Lost reports whether a file no longer has its label.
func (l Label) Lost(f HeldFile) bool {
	same := func(a, b any) bool {
		one, _ := json.Marshal(a)
		two, _ := json.Marshal(b)
		return string(one) == string(two)
	}
	return l.Quality.Quality.Name != "" && (!same(l.Quality, f.Quality) || !same(l.Languages, f.Languages) || l.Group != f.Group || l.Edition != f.Edition)
}

func (c *Client) relabel(ctx context.Context, kind string, labels map[int]Label) error {
	type one struct {
		ID int `json:"id"`
		Label
	}
	var all []one
	for id, l := range labels {
		all = append(all, one{id, l})
	}
	return c.do(ctx, callTimeout, http.MethodPut, kind+"/bulk", nil, all, nil)
}

// Relabel gives files of movies their labels back, by the ID of each.
func (r *Radarr) Relabel(ctx context.Context, labels map[int]Label) error {
	return r.relabel(ctx, "moviefile", labels)
}

// Relabel gives files of shows their labels back, by the ID of each.
func (s *Sonarr) Relabel(ctx context.Context, labels map[int]Label) error {
	return s.relabel(ctx, "episodefile", labels)
}

// Files returns the files of a movie.
func (r *Radarr) Files(ctx context.Context, movie int) ([]HeldFile, error) {
	var out []HeldFile
	err := r.get(ctx, "moviefile", idQuery("movieId", movie), &out)
	return out, err
}

// Files returns the files of a show.
func (s *Sonarr) Files(ctx context.Context, series int) ([]HeldFile, error) {
	var out []HeldFile
	err := s.get(ctx, "episodefile", idQuery("seriesId", series), &out)
	return out, err
}

// besideASwap starts the reasons against a release that have to do with the copy that is there, or
// with who asks for it, and so don't matter when the user wants another copy.
var besideASwap = append([]string{
	"Existing ", "Release in queue", "Quality for release in queue", "Recent grab event in history", "CDH is disabled", "Has same torrent hash",
	"Has same release name", "Movie is not monitored", "Series is not monitored", "Episode is not monitored", "One or more episodes is not monitored",
	seriesPack, // but not Sonarr 4's "Multi-season releases are not supported", as it would only take one of them
}, besideThePoint...)

// AgainstSwap returns what the app's rules have against a release as such.
func (r Release) AgainstSwap() []string {
	var out []string
	for _, why := range r.Rejections {
		if !slices.ContainsFunc(besideASwap, func(start string) bool { return strings.HasPrefix(why, start) }) && !strings.Contains(why, "grab event in history and Quality Profile") {
			out = append(out, why)
		}
	}
	return out
}
