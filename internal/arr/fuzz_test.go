package arr

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// once answers the first request with a body and every other with nothing in it.
type once struct {
	body string
	done bool
}

func (o *once) RoundTrip(r *http.Request) (*http.Response, error) {
	body := o.body
	if o.done {
		body = "{}"
	}
	o.done = true
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func radarrSays(body string) *Radarr {
	r := NewRadarr("http://radarr", "key")
	r.http = &http.Client{Transport: &once{body: body}}
	return r
}

func sonarrSays(body string) *Sonarr {
	s := NewSonarr("http://sonarr", "key")
	s.http = &http.Client{Transport: &once{body: body}}
	return s
}

func FuzzHistory(f *testing.F) {
	for _, seed := range []string{
		`[]`, `null`, `{}`, `[{}]`, `[null]`, `"x"`, `[{"date": "yesterday"}]`, `[{"downloadId": 5}]`, `[`,
		`[{"eventType": "downloadFolderImported", "downloadId": "ABC", "episodeId": 4, "sourceTitle": "A.Film.2001.1080p-GRP", "date": "2026-01-01T00:00:00Z", "data": {"droppedPath": "/dl/a.mkv"}}]`,
		`[{"eventType": "grabbed", "downloadId": "abc", "sourceTitle": "A", "date": "2026-01-01T00:00:00Z"}, {"eventType": "movieFileDeleted", "date": "2026-01-02T00:00:00Z"}]`,
	} {
		f.Add(seed, "abc", 4)
	}
	f.Fuzz(func(t *testing.T, body, hash string, episode int) {
		past, err := radarrSays(body).Past(t.Context(), 1)
		if err != nil {
			return
		}
		// A file from a download is what keeps that from being deleted, so these must agree.
		origin := past.Origin(episode)
		if at := past.Took(episode, origin.Hash); !origin.At.IsZero() && at.Before(origin.At) {
			t.Errorf("came from %q at %v, which was last taken at %v", origin.Hash, origin.At, at)
		}
		if !past.Took(episode, hash).IsZero() && !imported(past.records, hash) {
			t.Errorf("took %q without importing it", hash)
		}
		for _, name := range past.Names(episode, "") {
			if as := past.GrabbedAs(name, time.Time{}); as != "" && !past.GrabbedFor(episode, "no such download") {
				t.Error("something is known of a download that isn't there")
			}
		}
	})
}

func FuzzImportsFrom(f *testing.F) {
	for _, seed := range []string{
		`{}`, `{"records": null}`, `{"records": [{}]}`, `[]`,
		`{"records": [{"eventType": "downloadFolderImported", "downloadId": "ABC", "movieId": 3, "date": "2026-01-01T00:00:00Z"}, {"eventType": "downloadFolderImported", "downloadId": "DEF"}]}`,
	} {
		f.Add(seed, "abc")
	}
	f.Fuzz(func(t *testing.T, body, hash string) {
		got, err := radarrSays(body).ImportsFrom(t.Context(), hash)
		if err != nil && len(got) > 0 {
			t.Errorf("%v along with %v", got, err)
		}
		if strings.Count(strings.ToLower(body), "downloadfolderimported") < len(got) && !strings.Contains(body, `\u`) {
			t.Errorf("%d imports in %s", len(got), body)
		}
	})
}

func FuzzQueue(f *testing.F) {
	for _, seed := range []string{
		`{}`, `[]`, `{"totalRecords": 9, "records": []}`, `{"totalRecords": -1, "records": [{}]}`,
		`{"totalRecords": 2, "records": [{"id": 1, "movieId": 3, "downloadId": "A", "size": 1e3, "sizeleft": 0.5, "timeleft": "1.02:03:04", "status": "downloading"}]}`,
		`{"totalRecords": 1, "records": [{"id": 1, "episodeId": 3, "seriesId": 4, "trackedDownloadState": "importPending", "trackedDownloadStatus": "warning", "timeleft": 5}]}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		check := func(q Queue, err error) {
			if err != nil && len(q) > 0 {
				t.Errorf("%v along with %v", q, err)
			}
			for id, d := range q {
				if !q.Has(id) || d.Refused() && !d.Finished() {
					t.Errorf("%d: %+v", id, d)
				}
			}
		}
		check(radarrSays(body).QueuedMovies(t.Context()))
		check(sonarrSays(body).QueuedEpisodes(t.Context()))
	})
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		`{}`, `[]`, `{"movie": null, "series": {"id": 3}, "episodes": [{"id": 1}, {"id": 2}]}`,
		`{"title": "x", "parsedMovieInfo": {"movieTitles": ["A Film", ""], "year": 2001, "releaseGroup": "GRP", "quality": {"quality": {"id": 7, "name": "Bluray-1080p"}, "revision": {"version": 2}}}}`,
		`{"parsedEpisodeInfo": {"quality": null}, "languages": [{"id": 1}]}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		p, err := radarrSays(body).Parse(t.Context(), "x")
		if err != nil {
			return
		}
		// What was read goes back to the app when it's told to import the file.
		b, err := json.Marshal(TakeParsed("/dl/x.mkv", "abc", p).body())
		if err != nil || !json.Valid(b) {
			t.Errorf("%+v can't be sent back: %v", p, err)
		}
	})
}

func FuzzReleases(f *testing.F) {
	for _, seed := range []string{
		`[]`, `{}`, `[{}]`, `[{"guid": "x", "indexerId": 1, "title": "A.Film.2001.1080p.WEB-DL-GRP", "seeders": 5, "approved": true}]`,
		`[{"title": "A.Show.S01-S03.1080p", "approved": false, "rejections": ["Multi-season release, not grabbed automatically"], "mappedEpisodeInfo": [{"id": 1}]}, {"seeders": null}]`,
		`[{"title": "x", "rejections": ["Unknown Movie. Unable to match"], "quality": {"revision": {"version": -1}}, "size": 1e18}]`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		releases, err := radarrSays(body).SearchMovie(t.Context(), 1)
		if err != nil {
			return
		}
		for _, a := range releases {
			if Rank(a, a) != 0 {
				t.Errorf("%+v isn't as good as itself", a)
			}
			for _, b := range releases {
				if Rank(a, b)*Rank(b, a) > 0 {
					t.Errorf("each is better than the other: %+v, %+v", a, b)
				}
			}
			_, _, _ = a.SeriesPack(), a.Pack(), a.AgainstSwap()
		}
	})
}

func FuzzFilesIn(f *testing.F) {
	for _, seed := range []string{
		`[]`, `{}`, `[{}]`, `[{"path": 5}]`, `[{"path": "/dl/a.mkv", "size": 5, "movie": {"id": 1}, "rejections": [{"reason": "Not an upgrade for existing file"}, {"reason": "Sample"}]}]`,
		`[{"path": "/dl/a.mkv", "episodes": [{"id": 4, "seriesId": 1}, {"id": 5, "seriesId": 2}]}, {"path": "/dl/b.mkv", "episodes": "x"}]`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		files, _ := sonarrSays(body).FilesIn(t.Context(), 1, "/dl")
		for _, file := range files {
			for _, why := range file.Against {
				if strings.HasPrefix(why, "Not an upgrade") {
					t.Errorf("held against it: %s", why)
				}
			}
			if _, err := json.Marshal(TakeFile(file, "abc").body()); err != nil {
				t.Errorf("can't be sent back: %v", err)
			}
		}
	})
}

func FuzzSpan(f *testing.F) {
	for _, seed := range []string{`"1.02:03:04"`, `"00:00:05.5"`, `"99:99:99"`, `""`, `5`, `null`, `"9999.99:99:99"`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		var s Span
		if err := s.UnmarshalJSON([]byte(text)); err != nil || s < 0 {
			t.Errorf("%s is %v, %v", text, time.Duration(s), err)
		}
	})
}

func FuzzSwitchedOff(f *testing.F) {
	f.Add("Indexers unavailable due to failures: One, Two", "One", "Two")
	f.Add("Indexers unavailable: A, B, A", "A, B", "A")
	f.Add("ünavailable: ", "", "ü")
	f.Fuzz(func(t *testing.T, text, one, two string) {
		m := Message{Source: indexerChecks[0], Text: text}
		names, ok := m.SwitchedOff([]Indexer{{Name: one, RSS: true}, {Name: two, RSS: true}})
		if ok && !strings.HasSuffix(text, strings.Join(names, ", ")) {
			t.Errorf("%q says that %q are off", text, names)
		}
	})
}
