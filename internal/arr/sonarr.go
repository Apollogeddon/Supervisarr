package arr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ErrNotFound means that Sonarr doesn't know a show.
var ErrNotFound = errors.New("not found")

// Sonarr is a Sonarr server.
type Sonarr struct{ Client }

// NewSonarr returns a client for the server at base.
func NewSonarr(base, key string) *Sonarr { return &Sonarr{newClient(base, key)} }

// Series is a show in Sonarr.
type Series struct {
	Details
	ID         int       `json:"id"`
	Tags       []int     `json:"tags"`
	Added      time.Time `json:"added"`
	Monitored  bool      `json:"monitored"`
	Statistics struct {
		Files int `json:"episodeFileCount"`
	} `json:"statistics"`
}

// Episode is an episode of a show. Season 0 holds its specials.
type Episode struct {
	ID      int        `json:"id"`
	Season  int        `json:"seasonNumber"`
	Number  int        `json:"episodeNumber"`
	Title   string     `json:"title"`
	HasFile bool       `json:"hasFile"`
	FileID  int        `json:"episodeFileId"`
	Aired   *time.Time `json:"airDateUtc"`
}

// Series returns every show.
func (s *Sonarr) Series(ctx context.Context) ([]Series, error) {
	var out []Series
	err := s.get(ctx, "series", nil, &out)
	return out, err
}

// LookUp returns the details of a show, which Sonarr reads online.
func (s *Sonarr) LookUp(ctx context.Context, tvdb int) (Details, error) {
	var found []Details
	if err := s.get(ctx, "series/lookup", url.Values{"term": {"tvdb:" + strconv.Itoa(tvdb)}}, &found); err != nil {
		return Details{}, err
	}
	if len(found) == 0 {
		return Details{}, fmt.Errorf("tvdb %d: %w", tvdb, ErrNotFound)
	}
	return found[0], nil
}

// Find returns the shows that match what someone typed, which Sonarr looks for online.
func (s *Sonarr) Find(ctx context.Context, term string) ([]Details, error) {
	var out []Details
	err := s.get(ctx, "series/lookup", url.Values{"term": {term}}, &out)
	return out, err
}

// AddSeries adds a show without searching for it, unmonitored for the reason AddMovie gives.
func (s *Sonarr) AddSeries(ctx context.Context, tvdb int, p Placement) error {
	// Sonarr wants its own lookup result back, with fields that aren't modelled here.
	var found []map[string]json.RawMessage
	if err := s.get(ctx, "series/lookup", url.Values{"term": {"tvdb:" + strconv.Itoa(tvdb)}}, &found); err != nil {
		return err
	}
	if len(found) == 0 {
		return fmt.Errorf("tvdb %d: %w", tvdb, ErrNotFound)
	}
	series := map[string]any{}
	for k, v := range found[0] {
		series[k] = v
	}
	for k, v := range map[string]any{
		"qualityProfileId": p.Profile, "rootFolderPath": p.Root, "tags": p.tags(),
		"monitored": false, "seasonFolder": true,
		"addOptions": map[string]any{"searchForMissingEpisodes": false, "monitor": "all"},
	} {
		series[k] = v
	}
	return s.do(ctx, callTimeout, http.MethodPost, "series", nil, series, nil)
}

// RemoveSeries removes a show and keeps its files.
func (s *Sonarr) RemoveSeries(ctx context.Context, id int) error {
	return s.do(ctx, callTimeout, http.MethodDelete, "series/"+strconv.Itoa(id), keepFiles, nil, nil)
}

// Move changes where a show goes, as Radarr's does for a movie.
func (s *Sonarr) Move(ctx context.Context, id int, p Placement, files bool) error {
	return s.do(ctx, callTimeout, http.MethodPut, "series/editor", nil, p.edit("seriesIds", id, files), nil)
}

// Rescan has Sonarr check which files a show has.
func (s *Sonarr) Rescan(ctx context.Context, id int) error {
	return s.command(ctx, "RescanSeries", "seriesId", id)
}

// GetBest has Sonarr find every episode of a show by itself, the ones to come too, and go on looking
// for better. Specials are left out.
func (s *Sonarr) GetBest(ctx context.Context, id int) error {
	err := s.do(ctx, callTimeout, http.MethodPost, "seasonpass", nil, map[string]any{
		"series": []any{map[string]any{"id": id, "monitored": true}}, "monitoringOptions": map[string]any{"monitor": "all"},
	}, nil)
	if err != nil {
		return err
	}
	return s.command(ctx, "SeriesSearch", "seriesId", id)
}

// Unmonitor stops Sonarr from fetching shows by itself, whatever their episodes say. It still searches
// when asked to, and imports.
func (s *Sonarr) Unmonitor(ctx context.Context, ids []int) error {
	return s.do(ctx, callTimeout, http.MethodPut, "series/editor", nil, map[string]any{"seriesIds": ids, "monitored": false}, nil)
}

// Episodes returns every episode of a show.
func (s *Sonarr) Episodes(ctx context.Context, series int) ([]Episode, error) {
	var out []Episode
	err := s.get(ctx, "episode", idQuery("seriesId", series), &out)
	return out, err
}

// FirstFile returns when the oldest file of a show was added, or the zero time without files.
func (s *Sonarr) FirstFile(ctx context.Context, series int) (time.Time, error) {
	var files []struct {
		Added time.Time `json:"dateAdded"`
	}
	err := s.get(ctx, "episodefile", idQuery("seriesId", series), &files)
	var first time.Time
	for _, f := range files {
		if first.IsZero() || f.Added.Before(first) {
			first = f.Added
		}
	}
	return first, err
}

// SearchSeason returns the releases for a season: packs and single episodes.
func (s *Sonarr) SearchSeason(ctx context.Context, series, season int) ([]Release, error) {
	q := idQuery("seriesId", series)
	q.Set("seasonNumber", strconv.Itoa(season))
	return s.search(ctx, q)
}

// SearchEpisode returns the releases for an episode.
func (s *Sonarr) SearchEpisode(ctx context.Context, episode int) ([]Release, error) {
	return s.search(ctx, idQuery("episodeId", episode))
}

// GrabWanted sends a pack to the download client for its wanted episodes alone. Sonarr then
// leaves out the others when it imports it.
func (s *Sonarr) GrabWanted(ctx context.Context, r Release, series int) error {
	return s.do(ctx, callTimeout, http.MethodPost, "release", nil, map[string]any{
		"guid": r.GUID, "indexerId": r.IndexerID, "shouldOverride": true, "seriesId": series, "episodeIds": r.Wanted,
		"quality": r.Quality, "languages": r.Languages,
	}, nil)
}

// PackFile is a video in a download, and the episodes that Sonarr finds in it.
type PackFile struct {
	Path     string
	Episodes []int
	details  map[string]json.RawMessage
}

// FilesIn returns the videos of a show in a download's folder.
func (s *Sonarr) FilesIn(ctx context.Context, series int, folder string) ([]PackFile, error) {
	var files []map[string]json.RawMessage
	// Not with the show's ID, or Sonarr looks in the show's own folder instead. It reads the start of
	// every file, which can take a stream a while.
	err := s.do(ctx, s.SearchTimeout, http.MethodGet, "manualimport",
		url.Values{"folder": {folder}, "filterExistingFiles": {"false"}}, nil, &files)
	var out []PackFile
	for _, f := range files {
		var episodes []struct {
			ID     int `json:"id"`
			Series int `json:"seriesId"`
		}
		p := PackFile{details: f}
		if json.Unmarshal(f["path"], &p.Path) != nil || json.Unmarshal(f["episodes"], &episodes) != nil {
			continue
		}
		for _, e := range episodes {
			if e.Series == series {
				p.Episodes = append(p.Episodes, e.ID)
			}
		}
		out = append(out, p)
	}
	return out, err
}

// ImportFile has Sonarr import one file of a download, and leave the download as it is.
func (s *Sonarr) ImportFile(ctx context.Context, series int, hash string, f PackFile) error {
	file := map[string]any{"path": f.Path, "seriesId": series, "episodeIds": f.Episodes, "downloadId": hash}
	for _, k := range []string{"quality", "languages", "releaseGroup", "indexerFlags", "releaseType"} {
		if v, ok := f.details[k]; ok {
			file[k] = v
		}
	}
	return s.importFile(ctx, file)
}

// ImportParsed is ImportFile for a file that Sonarr hasn't looked at, only at its name. It then
// doesn't read the others in the folder.
func (s *Sonarr) ImportParsed(ctx context.Context, series int, hash, path string, p Parsed) error {
	file := p.file(path, hash)
	file["seriesId"], file["episodeIds"] = series, p.Episodes
	return s.importFile(ctx, file)
}

// Grab is one episode's share of a release that was grabbed.
type Grab struct {
	Episode int
	Release string
	Hash    string // of its torrent
	At      time.Time
}

// Grabs returns what was grabbed for a show since then.
func (s *Sonarr) Grabs(ctx context.Context, series int, since time.Time) ([]Grab, error) {
	history, err := s.history(ctx, series)
	var out []Grab
	for _, h := range history {
		if h.EventType == "grabbed" && !h.Date.Before(since) {
			out = append(out, Grab{h.EpisodeID, h.Source, h.Hash, h.Date})
		}
	}
	return out, err
}

// Imported reports whether any episode of a show came from a download.
func (s *Sonarr) Imported(ctx context.Context, series int, hash string) (bool, error) {
	history, err := s.history(ctx, series)
	return imported(history, hash), err
}

// GrabbedAs returns the hash of the torrent that a release was last grabbed as, or "".
func (s *Sonarr) GrabbedAs(ctx context.Context, series int, release string) (string, error) {
	history, err := s.history(ctx, series)
	return grabbedAs(history, release), err
}

// QueuedEpisodes returns the episodes that are downloading or waiting to be imported.
func (s *Sonarr) QueuedEpisodes(ctx context.Context) (Queue, error) {
	records, err := s.queue(ctx)
	out := Queue{}
	for _, q := range records {
		out[q.EpisodeID] = q.Download
	}
	return out, err
}

// DeleteEpisodeFile deletes a file, which can hold more than one episode.
func (s *Sonarr) DeleteEpisodeFile(ctx context.Context, file int) error {
	return s.do(ctx, callTimeout, http.MethodDelete, "episodefile/"+strconv.Itoa(file), nil, nil, nil)
}

func (s *Sonarr) history(ctx context.Context, series int) ([]historyRecord, error) {
	var out []historyRecord
	err := s.get(ctx, "history/series", idQuery("seriesId", series), &out)
	return out, err
}

// ReleaseNames returns the names of the release that a download is, or that the episode's file came
// from when hash is empty.
func (s *Sonarr) ReleaseNames(ctx context.Context, series, episode int, hash string) ([]string, error) {
	history, err := s.history(ctx, series)
	return releaseNames(history, episode, hash), err
}

// EpisodesThatHadFiles returns the episodes of a show that have had a file since then, and when
// each last did.
func (s *Sonarr) EpisodesThatHadFiles(ctx context.Context, series int, since time.Time) (map[int]time.Time, error) {
	history, err := s.history(ctx, series)
	out := map[int]time.Time{}
	for _, h := range history {
		if h.hadFile(since) && !h.Date.Before(out[h.EpisodeID]) {
			out[h.EpisodeID] = h.Date
		}
	}
	return out, err
}
