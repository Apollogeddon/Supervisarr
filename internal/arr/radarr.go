package arr

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Radarr is a Radarr server.
type Radarr struct{ Client }

// NewRadarr returns a client for the server at base.
func NewRadarr(base, key string) *Radarr { return &Radarr{newClient(base, key)} }

// Movie is a movie in Radarr.
type Movie struct {
	Details
	ID          int       `json:"id"`
	Tags        []int     `json:"tags"`
	Added       time.Time `json:"added"`
	Monitored   bool      `json:"monitored"`
	Path        string    `json:"path"`
	HasFile     bool      `json:"hasFile"`
	IsAvailable bool      `json:"isAvailable"`
	Profile     int       `json:"qualityProfileId"`
	Size        int64     `json:"sizeOnDisk"`
	Collection  struct {
		Title string `json:"title"` // such as Some Collection
	} `json:"collection"`
	File struct {
		ID      int       `json:"id"`
		Added   time.Time `json:"dateAdded"`
		Quality Quality   `json:"quality"`
		Name    string    `json:"sceneName"` // of the release that it's from
	} `json:"movieFile"`
}

// Placement is where and how a title is added.
type Placement struct {
	Profile int
	Root    string
	Tag     int // 0 for none
}

func (p Placement) tags() []int {
	if p.Tag == 0 {
		return []int{}
	}
	return []int{p.Tag}
}

// edit is what either app's editor takes to move a title.
func (p Placement) edit(ids string, id int, files bool) map[string]any {
	out := map[string]any{ids: []int{id}, "rootFolderPath": p.Root, "moveFiles": files, "tags": []int{p.Tag}, "applyTags": "remove"}
	if p.Profile != 0 {
		out["qualityProfileId"] = p.Profile
	}
	return out
}

// Movies returns every movie.
func (r *Radarr) Movies(ctx context.Context) ([]Movie, error) {
	var out []Movie
	err := r.get(ctx, "movie", nil, &out)
	return out, err
}

// Movie returns one movie.
func (r *Radarr) Movie(ctx context.Context, id int) (Movie, error) {
	var out Movie
	err := r.get(ctx, "movie/"+strconv.Itoa(id), nil, &out)
	return out, err
}

// LookUp returns the details of a movie, which Radarr reads online.
func (r *Radarr) LookUp(ctx context.Context, tmdb int) (Details, error) {
	var out Details
	err := r.get(ctx, "movie/lookup/tmdb", idQuery("tmdbId", tmdb), &out)
	return out, err
}

// Find returns the movies that match what someone typed, which Radarr looks for online.
func (r *Radarr) Find(ctx context.Context, term string) ([]Details, error) {
	var out []Details
	err := r.get(ctx, "movie/lookup", url.Values{"term": {term}}, &out)
	return out, err
}

// AddMovie adds a movie without searching for it. It is unmonitored, as Radarr would otherwise
// fetch releases by itself and bring back what the user deleted.
func (r *Radarr) AddMovie(ctx context.Context, tmdb int, title string, year int, p Placement) error {
	return r.do(ctx, callTimeout, http.MethodPost, "movie", nil, map[string]any{
		"tmdbId": tmdb, "title": title, "year": year,
		"qualityProfileId": p.Profile, "rootFolderPath": p.Root, "tags": p.tags(),
		"monitored": false, "addOptions": map[string]any{"searchForMovie": false},
	}, nil)
}

// RemoveMovie removes a movie and keeps its files.
func (r *Radarr) RemoveMovie(ctx context.Context, id int) error {
	return r.do(ctx, callTimeout, http.MethodDelete, "movie/"+strconv.Itoa(id), keepFiles, nil, nil)
}

// DeleteMovie removes a movie along with its folder.
func (r *Radarr) DeleteMovie(ctx context.Context, id int) error {
	return r.do(ctx, callTimeout, http.MethodDelete, "movie/"+strconv.Itoa(id), deleteFiles, nil, nil)
}

// Move changes where a movie goes, without p's tag and with its profile if it has one.
func (r *Radarr) Move(ctx context.Context, id int, p Placement, files bool) error {
	return r.do(ctx, callTimeout, http.MethodPut, "movie/editor", nil, p.edit("movieIds", id, files), nil)
}

// Rescan has Radarr check which files a movie has.
func (r *Radarr) Rescan(ctx context.Context, id int) error {
	return r.command(ctx, "RescanMovie", "movieId", id)
}

// GetBest has Radarr find a movie by itself, and go on looking for better.
func (r *Radarr) GetBest(ctx context.Context, id int) error {
	if err := r.Monitor(ctx, id); err != nil {
		return err
	}
	return r.command(ctx, "MoviesSearch", "movieIds", []int{id})
}

// Monitor has Radarr go on looking for a movie, or for better, without a search now.
func (r *Radarr) Monitor(ctx context.Context, id int) error {
	return r.do(ctx, callTimeout, http.MethodPut, "movie/editor", nil, map[string]any{"movieIds": []int{id}, "monitored": true}, nil)
}

// Unmonitor stops Radarr from fetching movies by itself. It still searches when asked to, and imports.
func (r *Radarr) Unmonitor(ctx context.Context, ids []int) error {
	return r.do(ctx, callTimeout, http.MethodPut, "movie/editor", nil, map[string]any{"movieIds": ids, "monitored": false}, nil)
}

// SearchMovie returns the releases for a movie.
func (r *Radarr) SearchMovie(ctx context.Context, id int) ([]Release, error) {
	return r.search(ctx, idQuery("movieId", id))
}

// GrabFor sends a release to the download client for a movie that Radarr doesn't see in its name.
func (r *Radarr) GrabFor(ctx context.Context, rel Release, movie int) error {
	return r.do(ctx, callTimeout, http.MethodPost, "release", nil, map[string]any{
		"guid": rel.GUID, "indexerId": rel.IndexerID, "shouldOverride": true, "movieId": movie,
		"quality": rel.Quality, "languages": rel.Languages,
	}, nil)
}

// ImportParsed has Radarr import one file of a download as a movie. See Sonarr's.
func (r *Radarr) ImportParsed(ctx context.Context, movie int, hash, path string, p Parsed) error {
	file := p.file(path, hash)
	file["movieId"] = movie
	return r.importFile(ctx, file)
}

// Downloading returns the download with that hash, also when Radarr can't tell which movie it's for.
func (r *Radarr) Downloading(ctx context.Context, hash string) (Download, bool, error) {
	records, err := r.queue(ctx)
	for _, q := range records {
		if strings.EqualFold(q.Hash, hash) {
			return q.Download, true, err
		}
	}
	return Download{}, false, err
}

// QueuedMovies returns the movies that are downloading or waiting to be imported.
func (r *Radarr) QueuedMovies(ctx context.Context) (Queue, error) {
	records, err := r.queue(ctx)
	out := Queue{}
	for _, q := range records {
		if q.MovieID != 0 { // of something Radarr can't tell
			out[q.MovieID] = q.Download
		}
	}
	return out, err
}

func (r *Radarr) history(ctx context.Context, id int) ([]historyRecord, error) {
	var out []historyRecord
	err := r.get(ctx, "history/movie", idQuery("movieId", id), &out)
	return out, err
}

// ReleaseNames returns the names of the release that a download is, or that the movie's file came
// from when hash is empty.
func (r *Radarr) ReleaseNames(ctx context.Context, id int, hash string) ([]string, error) {
	history, err := r.history(ctx, id)
	return releaseNames(history, 0, hash), err
}

// GrabbedAs returns the hash of the torrent that a release was last grabbed as, or "".
func (r *Radarr) GrabbedAs(ctx context.Context, id int, release string) (string, error) {
	history, err := r.history(ctx, id)
	return grabbedAs(history, release), err
}

// Imported reports whether a movie's file came from a download.
func (r *Radarr) Imported(ctx context.Context, id int, hash string) (bool, error) {
	history, err := r.history(ctx, id)
	return imported(history, hash), err
}

// MovieHadFile reports whether a movie has had a file since then.
func (r *Radarr) MovieHadFile(ctx context.Context, id int, since time.Time) (bool, error) {
	history, err := r.history(ctx, id)
	if err != nil {
		return false, err
	}
	for _, h := range history {
		if h.hadFile(since) {
			return true, nil
		}
	}
	return false, nil
}
