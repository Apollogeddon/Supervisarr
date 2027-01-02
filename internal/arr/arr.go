// Package arr talks to Radarr and Sonarr, whose APIs share most of their shape.
package arr

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	callTimeout = 60 * time.Second
	maxPoster   = 10 << 20
)

// Client is what Radarr and Sonarr have in common.
type Client struct {
	base string
	key  string
	http *http.Client
	// SearchTimeout is how long a search may take, as it waits on every indexer, for every name that a title has.
	SearchTimeout time.Duration
	// Allow is asked before anything is changed, if set.
	Allow func(context.Context) error

	all     *listing
	version string // of the API
}

func newClient(base, key string) Client {
	return Client{base: strings.TrimRight(base, "/"), key: key, SearchTimeout: 5 * time.Minute, all: &listing{}, version: "v3", http: &http.Client{
		// A redirect would carry the key to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// ErrTooSlow means that a search took longer than SearchTimeout. The next one most likely does too, and asks every
// indexer all over again.
var ErrTooSlow = errors.New("the search took too long")

// StatusError is a reply other than success.
type StatusError struct {
	Method, Path string
	Code         int
	Body         string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: status %d: %.300s", e.Method, e.Path, e.Code, e.Body)
}

// send makes a request, and returns a successful reply for the caller to close.
func (c *Client) send(ctx context.Context, method, path string, query url.Values, in any) (*http.Response, error) {
	// Trying something out changes nothing.
	if method != http.MethodGet && !strings.HasSuffix(path, "/test") && c.Allow != nil {
		if err := c.Allow(ctx); err != nil {
			return nil, fmt.Errorf("%s %s: %w", method, path, err)
		}
	}
	if method != http.MethodGet {
		c.all.forget()
		defer c.all.forget() // what was read while this went on too
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	u := c.base + "/api/" + c.version + "/" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Api-Key", c.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		return nil, &StatusError{Method: method, Path: path, Code: res.StatusCode, Body: string(b)}
	}
	return res, nil
}

func (c *Client) do(ctx context.Context, timeout time.Duration, method, path string, query url.Values, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := c.send(ctx, method, path, query, in)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	return nil
}

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	return c.do(ctx, callTimeout, http.MethodGet, path, query, nil, out)
}

// command has the app do something in its own time.
func (c *Client) command(ctx context.Context, name, key string, value any) error {
	return c.do(ctx, callTimeout, http.MethodPost, "command", nil, map[string]any{"name": name, key: value}, nil)
}

// Poster returns the poster of a title, 250 pixels wide if the app has that size.
func (c *Client) Poster(ctx context.Context, id int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := c.send(ctx, http.MethodGet, "mediacover/"+strconv.Itoa(id)+"/poster-250.jpg", nil, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	return io.ReadAll(io.LimitReader(res.Body, maxPoster))
}

// Version returns the app's version.
func (c *Client) Version(ctx context.Context) (string, error) {
	var status struct {
		Version string `json:"version"`
	}
	err := c.get(ctx, "system/status", nil, &status)
	return status.Version, err
}

// Tag returns the ID of the tag called label, or 0 when there is none.
func (c *Client) Tag(ctx context.Context, label string) (int, error) {
	var tags []struct {
		ID    int    `json:"id"`
		Label string `json:"label"`
	}
	if err := c.get(ctx, "tag", nil, &tags); err != nil {
		return 0, err
	}
	for _, t := range tags {
		if strings.EqualFold(t.Label, label) {
			return t.ID, nil
		}
	}
	return 0, nil
}

// CreateTag creates a tag and returns its ID.
func (c *Client) CreateTag(ctx context.Context, label string) (int, error) {
	var tag struct {
		ID int `json:"id"`
	}
	err := c.do(ctx, callTimeout, http.MethodPost, "tag", nil, map[string]string{"label": label}, &tag)
	return tag.ID, err
}

// RootFolder is where an app keeps its titles.
type RootFolder struct {
	Path      string `json:"path"`
	FreeSpace *int64 `json:"freeSpace"`
}

// At reports whether the folder is the one at path.
func (f RootFolder) At(path string) bool {
	return strings.TrimRight(f.Path, "/") == strings.TrimRight(path, "/")
}

// RootFolders returns every root folder.
func (c *Client) RootFolders(ctx context.Context) ([]RootFolder, error) {
	var folders []RootFolder
	err := c.get(ctx, "rootfolder", nil, &folders)
	return folders, err
}

// RootFolder returns the folder at path, or the first when path is empty.
func (c *Client) RootFolder(ctx context.Context, path string) (RootFolder, error) {
	folders, err := c.RootFolders(ctx)
	if err != nil {
		return RootFolder{}, err
	}
	for _, f := range folders {
		if path == "" || f.At(path) {
			return f, nil
		}
	}
	return RootFolder{}, fmt.Errorf("no root folder at %q", path)
}

// Details is what an app knows about a title, which it may not have yet.
type Details struct {
	Title         string   `json:"title"`
	TMDB          int      `json:"tmdbId"` // 0 for a show that Sonarr has none for
	TVDB          int      `json:"tvdbId"` // of a show
	IMDB          string   `json:"imdbId"`
	Year          int      `json:"year"`
	Overview      string   `json:"overview"`
	Runtime       int      `json:"runtime"` // in minutes
	Genres        []string `json:"genres"`
	Certification string   `json:"certification"`
	Score         Score    `json:"ratings"`
	Language      struct {
		Name string `json:"name"`
	} `json:"originalLanguage"`
	Images []struct {
		Kind string `json:"coverType"`
		URL  string `json:"remoteUrl"`
	} `json:"images"`
	// The dates are nil until they are known. A show has the last two.
	Cinemas    *time.Time   `json:"inCinemas"`
	Digital    *time.Time   `json:"digitalRelease"`
	Physical   *time.Time   `json:"physicalRelease"`
	FirstAired *time.Time   `json:"firstAired"`
	LastAired  *time.Time   `json:"lastAired"`
	Seasons    []SeasonInfo `json:"seasons"`
}

// SeasonInfo is a season of a show, and what there is of it.
type SeasonInfo struct {
	Number     int `json:"seasonNumber"`
	Statistics struct {
		Episodes int   `json:"totalEpisodeCount"`
		Files    int   `json:"episodeFileCount"`
		Size     int64 `json:"sizeOnDisk"`
	} `json:"statistics"`
}

// Score is how a title is rated, out of 10, or 0 when it isn't.
type Score float64

// UnmarshalJSON reads the one rating that Sonarr has, or TMDB's or else IMDb's of those that Radarr has.
func (s *Score) UnmarshalJSON(b []byte) error {
	type rating struct {
		Value float64 `json:"value"`
	}
	var from struct {
		rating
		TMDB rating `json:"tmdb"`
		IMDB rating `json:"imdb"`
	}
	err := json.Unmarshal(b, &from)
	*s = Score(cmp.Or(from.Value, from.TMDB.Value, from.IMDB.Value))
	return err
}

// tmdbImages is where TMDB serves its images, each by a path of one part.
const tmdbImages = "https://image.tmdb.org/"

// TMDBImage returns the path of the title's poster or fanart on TMDB, such as /abc.jpg, or "" when
// it has none there. Those of shows come from TVDB.
func (d Details) TMDBImage(kind string) string {
	for _, i := range d.Images {
		if i.Kind == kind && strings.HasPrefix(i.URL, tmdbImages) {
			return i.URL[strings.LastIndex(i.URL, "/"):]
		}
	}
	return ""
}

// Poster returns the address of the title's poster online, in a size for a page when there is one.
func (d Details) Poster() string {
	if path := d.TMDBImage("poster"); path != "" {
		return tmdbImages + "t/p/w342" + path
	}
	for _, i := range d.Images {
		if i.Kind == "poster" {
			return i.URL
		}
	}
	return ""
}

// Quality is the quality of a release or file.
type Quality struct {
	Quality struct {
		ID         int    `json:"id"`
		Name       string `json:"name"` // such as Bluray-1080p
		Source     string `json:"source,omitempty"`
		Resolution int    `json:"resolution,omitempty"`
	} `json:"quality"`
	Revision json.RawMessage `json:"revision,omitempty"`
}

// Match is a custom format that something matches.
type Match struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Release is a search result.
type Release struct {
	GUID       string  `json:"guid"`
	IndexerID  int     `json:"indexerId"`
	Title      string  `json:"title"`
	Formats    []Match `json:"customFormats"`
	Seeders    int     `json:"seeders"`
	Approved   bool    `json:"approved"`
	FullSeason bool    `json:"fullSeason"`
	Indexer    string  `json:"indexer"`
	Hash       string  `json:"infoHash"` // of its torrent, if the indexer says
	Protocol   string  `json:"protocol"` // torrent or usenet
	Quality    Quality `json:"quality"`
	Size       int64   `json:"size"`
	Group      string  `json:"releaseGroup"`
	Movie      int     `json:"mappedMovieId"`  // which it's of, or 0
	Series     int     `json:"mappedSeriesId"` // likewise
	// Show and Season are what its name says it's of. Season is 0 when it says none.
	Show   string `json:"seriesTitle"`
	Season int    `json:"seasonNumber"`
	// Rejections is why the app didn't approve the release.
	Rejections []string `json:"rejections"`
	Minutes    float64  `json:"ageMinutes"` // since it was posted
	Score      int      `json:"customFormatScore"`
	Weight     int      `json:"qualityWeight"` // how good its quality is, higher for better: see Weigh and Rank
	Episodes   []struct {
		ID int `json:"id"`
	} `json:"mappedEpisodeInfo"`
	Languages json.RawMessage `json:"languages"`

	// Reread is set when Sonarr only knew what this is from a part of its name, and so has to be told again to grab it.
	Reread bool `json:"supervisarrReread,omitempty"`
	// Wanted is set on a pack that is only taken for some episodes: their IDs.
	Wanted []int `json:"-"`
	// Films is set on a collection of films that is taken for one of them.
	Films bool `json:"-"`
}

// Rank compares two releases by quality, then score, and is above 0 when a is the better one. The
// weight's last two digits are the revision: a repack isn't a better quality, however bad its score.
func Rank(a, b Release) int {
	return cmp.Or(cmp.Compare(a.Weight/100, b.Weight/100), cmp.Compare(a.Score, b.Score))
}

// seriesPack is how Sonarr turns down every release with more than one season. It leaves them for
// the user to grab by hand, and imports them all the same.
const seriesPack = "Multi-season release, not grabbed automatically"

// besideThePoint starts the reasons that Sonarr has against a series pack because of the episodes
// that it isn't needed for: those that are there already, or on their way, or of another season.
var besideThePoint = []string{
	seriesPack, "Existing file ", "Episode file on disk contains more episodes", "Season pack does not meet the upgrade criteria",
	"Release in queue ", "Full season pack", "Episode wasn't requested", "Wrong season",
}

// SeriesPack reports whether the release has more than one season, and nothing else is wrong with
// it: its quality, size and seeders are what the app accepts.
func (r Release) SeriesPack() bool {
	return r.Pack() && slices.ContainsFunc(r.Rejections, func(why string) bool { return strings.HasPrefix(why, seriesPack) })
}

// Pack reports whether the release has whole seasons, and nothing is wrong with it but that some of
// its episodes aren't needed.
func (r Release) Pack() bool {
	return r.FullSeason && !slices.ContainsFunc(r.Rejections, func(why string) bool {
		return !slices.ContainsFunc(besideThePoint, func(start string) bool { return strings.HasPrefix(why, start) })
	})
}

// UnknownMovie reports whether all that Radarr has against the release is that it can't tell which
// movie it is, as with a collection. It hasn't looked at the quality then.
func (r Release) UnknownMovie() bool {
	return len(r.Rejections) == 1 && (strings.HasPrefix(r.Rejections[0], "Unknown Movie") || strings.HasPrefix(r.Rejections[0], "Unable to parse release"))
}

// UnknownTitle reports whether the app can't tell what the release is of. One whose quality isn't known has a reason
// that starts alike.
func (r Release) UnknownTitle() bool {
	return len(r.Rejections) > 0 && strings.HasPrefix(r.Rejections[0], "Unknown ") && !strings.Contains(r.Rejections[0], "not wanted")
}

// Unidentified reports whether all that Sonarr has against the release is that it can't tell which show or
// episodes it has. It hasn't looked at anything else then.
func (r Release) Unidentified() bool {
	return len(r.Rejections) == 1 && (strings.HasPrefix(r.Rejections[0], "Unable to identify correct episode") || strings.HasPrefix(r.Rejections[0], "Unknown Series"))
}

// search returns the releases for a title in the app's own order, best quality and score first.
func (c *Client) search(ctx context.Context, query url.Values) ([]Release, error) {
	var out []Release
	err := c.do(ctx, c.SearchTimeout, http.MethodGet, "release", query, nil, &out)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return nil, fmt.Errorf("%w: %w", ErrTooSlow, err)
	}
	return out, err
}

// Grab sends a release from an earlier search to the download client.
func (c *Client) Grab(ctx context.Context, r Release) error {
	body := map[string]any{"guid": r.GUID, "indexerId": r.IndexerID}
	if r.Reread {
		var episodes []int
		for _, e := range r.Episodes {
			episodes = append(episodes, e.ID)
		}
		body["shouldOverride"], body["seriesId"], body["episodeIds"], body["quality"], body["languages"] = true, r.Series, episodes, r.Quality, r.Languages
	}
	return c.do(ctx, callTimeout, http.MethodPost, "release", nil, body, nil)
}

type queueRecord struct {
	MovieID   int `json:"movieId"`
	EpisodeID int `json:"episodeId"`
	Download
}

// Download is how far a download is, in bytes. Size is 0 until it's known.
type Download struct {
	Size float64 `json:"size"`
	Left float64 `json:"sizeleft"`
	// TimeLeft is the download client's own estimate, or 0 without one.
	TimeLeft Span `json:"timeleft"`
	// QueueID is the app's ID for it. The episodes of a season pack each have their own.
	QueueID  int    `json:"id"`
	Hash     string `json:"downloadId"`
	Name     string `json:"title"`
	Path     string `json:"outputPath"` // where its files are, once it has them
	Status   string `json:"status"`
	State    string `json:"trackedDownloadState"`
	Health   string `json:"trackedDownloadStatus"`
	Protocol string `json:"protocol"`     // usenet or torrent
	Series   int    `json:"seriesId"`     // of an episode
	Season   int    `json:"seasonNumber"` // of an episode
}

// Span is a length of time, which the apps write as 1.02:03:04 with the days first.
type Span time.Duration

// spans reads a Span; what is after the seconds is part of one.
var spans = regexp.MustCompile(`^"(?:(\d{1,4})\.)?(\d{1,2}):(\d{1,2}):(\d{1,2})(?:\.\d+)?"$`)

// UnmarshalJSON leaves what it can't read at 0, as an estimate is only nice to have.
func (s *Span) UnmarshalJSON(b []byte) error {
	*s = 0
	if m := spans.FindSubmatch(b); m != nil {
		for i, unit := range []time.Duration{24 * time.Hour, time.Hour, time.Minute, time.Second} {
			n, _ := strconv.Atoi(string(m[i+1])) // no days is 0 of them
			*s += Span(time.Duration(n) * unit)
		}
	}
	return nil
}

// Finished reports whether the download is done and it's the app's turn, or the app gave up on it.
// Sonarr goes back and forth between the two while it can't import everything.
func (d Download) Finished() bool { return d.State == "importPending" || d.State == "importBlocked" }

// Refused reports whether the app has the whole download but can't import it, rather than not having
// got to it yet.
func (d Download) Refused() bool {
	return d.Finished() && (d.Health == "warning" || d.Health == "error")
}

// Trying reports whether the download client is meant to be downloading it right now, rather than
// having it paused, waiting for its turn or finished.
func (d Download) Trying() bool {
	switch d.Status {
	case "downloading", "warning":
		return d.Size == 0 || d.Left > 0
	case "queued": // which is also how the apps show a torrent that never got its metadata
		return d.Size == 0
	}
	return false
}

// Queued reports whether the download client has it wait, for its turn or for something that comes first.
func (d Download) Queued() bool { return d.Status == "queued" && d.Size > 0 }

// Queue holds what is downloading or waiting to be imported, by movie or episode ID.
type Queue map[int]Download

// Has reports whether an ID is in the queue.
func (q Queue) Has(id int) bool {
	_, ok := q[id]
	return ok
}

// queue returns every record, a page at a time, as whole shows can make for thousands.
func (c *Client) queue(ctx context.Context) ([]queueRecord, error) {
	var out []queueRecord
	for n := 1; ; n++ {
		var page struct {
			Total   int           `json:"totalRecords"`
			Records []queueRecord `json:"records"`
		}
		query := url.Values{"page": {strconv.Itoa(n)}, "pageSize": {"1000"}, "includeUnknownMovieItems": {"true"}}
		if err := c.get(ctx, "queue", query, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Records...)
		if len(page.Records) == 0 || len(out) >= page.Total {
			return out, nil
		}
	}
}

// DropDownload removes a download from the app and its download client, with what it downloaded.
// The app neither blocklists it nor looks for another.
func (c *Client) DropDownload(ctx context.Context, queueID int) error {
	return c.do(ctx, callTimeout, http.MethodDelete, "queue/"+strconv.Itoa(queueID),
		url.Values{"removeFromClient": {"true"}, "blocklist": {"false"}, "skipRedownload": {"true"}}, nil, nil)
}

// RemoveDownload is DropDownload for a title that the app looks after, which picks its releases itself: with
// never it leaves this one alone from now on.
func (c *Client) RemoveDownload(ctx context.Context, queueID int, never bool) error {
	return c.do(ctx, callTimeout, http.MethodDelete, "queue/"+strconv.Itoa(queueID),
		url.Values{"removeFromClient": {"true"}, "blocklist": {strconv.FormatBool(never)}, "skipRedownload": {"true"}}, nil, nil)
}

// ClearDownload has the app stop watching a finished download, which stays in the download client.
func (c *Client) ClearDownload(ctx context.Context, queueID int) error {
	return c.do(ctx, callTimeout, http.MethodDelete, "queue/"+strconv.Itoa(queueID),
		url.Values{"removeFromClient": {"false"}, "blocklist": {"false"}, "skipRedownload": {"true"}}, nil, nil)
}

type historyRecord struct {
	Source    string    `json:"sourceTitle"`
	Hash      string    `json:"downloadId"`
	MovieID   int       `json:"movieId"`
	SeriesID  int       `json:"seriesId"`
	EpisodeID int       `json:"episodeId"`
	EventType string    `json:"eventType"`
	Date      time.Time `json:"date"`
	Data      struct {
		Dropped  string `json:"droppedPath"`  // where the file of an import was in its download
		Imported string `json:"importedPath"` // where it went
		Size     string `json:"size"`
	} `json:"data"`
}

// hadFile reports whether an event since then means that there was a file.
func (h historyRecord) hadFile(since time.Time) bool {
	if h.Date.Before(since) {
		return false
	}
	switch h.EventType {
	case "downloadFolderImported", "seriesFolderImported", "episodeFileDeleted", "movieFileDeleted":
		return true
	}
	return false
}

// releaseNames returns the names that a download was grabbed under. Without a hash, it's the
// download that the latest file came from, of one episode if that isn't 0.
func releaseNames(history []historyRecord, episode int, hash string) []string {
	var names []string
	if hash == "" {
		var latest historyRecord
		for _, h := range history {
			if h.EventType == "downloadFolderImported" && (episode == 0 || h.EpisodeID == episode) && h.Date.After(latest.Date) {
				latest = h
			}
		}
		if latest.Source != "" {
			names = append(names, latest.Source)
		}
		hash = latest.Hash
	}
	for _, h := range history {
		if h.EventType == "grabbed" && hash != "" && strings.EqualFold(h.Hash, hash) && !slices.Contains(names, h.Source) {
			names = append(names, h.Source)
		}
	}
	return names
}

// grabbedAs returns the ID of the download that a release was last grabbed as.
func grabbedAs(history []historyRecord, release string) string {
	var latest historyRecord
	for _, h := range history {
		if h.EventType == "grabbed" && h.Source == release && !h.Date.Before(latest.Date) {
			latest = h
		}
	}
	return latest.Hash
}

// imported reports whether a file came from a download.
func imported(history []historyRecord, hash string) bool {
	return slices.ContainsFunc(history, func(h historyRecord) bool {
		return h.EventType == "downloadFolderImported" && strings.EqualFold(h.Hash, hash)
	})
}

// Import is a file that an app took from a download, for a movie or an episode.
type Import struct {
	Movie, Series, Episode int
	At                     time.Time
}

// ImportsFrom returns what the app took from a download, for any title.
func (c *Client) ImportsFrom(ctx context.Context, hash string) ([]Import, error) {
	var out []Import
	// It minds the case, which is as it was sent with an import by hand and in capitals otherwise.
	for _, id := range []string{strings.ToUpper(hash), strings.ToLower(hash)} {
		var page struct {
			Records []historyRecord `json:"records"`
		}
		if err := c.get(ctx, "history", url.Values{"downloadId": {id}, "page": {"1"}, "pageSize": {"1000"}}, &page); err != nil {
			return nil, err
		}
		for _, h := range page.Records {
			// Not every version has that filter.
			if h.EventType == "downloadFolderImported" && strings.EqualFold(h.Hash, hash) {
				out = append(out, Import{h.MovieID, h.SeriesID, h.EpisodeID, h.Date})
			}
		}
	}
	return out, nil
}

func idQuery(name string, id int) url.Values { return url.Values{name: {strconv.Itoa(id)}} }

// keepFiles is how a title is removed: its files are the user's to delete. deleteFiles is for when the user
// does just that. Neither keeps the title from being added again.
var (
	keepFiles   = url.Values{"deleteFiles": {"false"}, "addImportListExclusion": {"false"}}
	deleteFiles = url.Values{"deleteFiles": {"true"}, "addImportListExclusion": {"false"}}
)
