package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// about decodes what Radarr or Sonarr would say about a title.
func about(t *testing.T, body string) arr.Details {
	t.Helper()
	var d arr.Details
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

type seerr struct {
	*fakeSource
	http.Handler
	woken int
}

var seerrNow = time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)

func newSeerr(t *testing.T) *seerr {
	t.Helper()
	at := func(days int) time.Time { return seerrNow.AddDate(0, 0, days) }
	aired, next := at(-3), at(4)
	film := about(t, `{"title":"Film","tmdbId":10,"imdbId":"tt1","year":2020,"runtime":95,"genres":["Drama"],"inCinemas":"2020-05-04T00:00:00Z",
		"images":[{"coverType":"poster","remoteUrl":"https://image.tmdb.org/t/p/original/abc.jpg"},{"coverType":"fanart","remoteUrl":"https://elsewhere/x.jpg"}]}`)
	show := about(t, `{"title":"Show","tmdbId":20,"tvdbId":200,"year":2021,"seasons":[{"seasonNumber":0,"statistics":{"totalEpisodeCount":9}},{"seasonNumber":1,"statistics":{"totalEpisodeCount":4}}]}`)
	s := &seerr{fakeSource: &fakeSource{status: supervisor.Status{
		Last:        supervisor.LastPass{At: at(0)},
		Connections: []supervisor.Connection{{Name: "Plex", At: at(0)}, {Name: "Torrent", Version: "5.3"}, {Name: "Radarr", Version: "7"}, {Name: "Sonarr", Err: errors.New("private")}, {Name: "Home Assistant"}},
		Titles: []supervisor.TitleStatus{
			{
				Kind: "series", ID: 1, Title: "Show", State: supervisor.Coming, About: show, Added: at(-1), Download: arr.Download{Size: 100, Left: 40},
				Seasons: []supervisor.Season{{Number: 1, Episodes: []supervisor.Episode{
					{ID: 1, Number: 1, Title: "Pilot", State: supervisor.Ready, Aired: &aired},
					{ID: 2, Number: 2, State: supervisor.Coming, Aired: &aired},
					{ID: 3, Number: 3, State: supervisor.Unaired, Aired: &next},
					{ID: 4, Number: 4, State: supervisor.Unaired},
				}}},
			},
			{Kind: "movie", ID: 1, Title: "Film", State: supervisor.Ready, About: film, Added: at(-5), Grab: &store.Grab{At: at(0)}},
			{Kind: "movie", ID: 2, Title: "Lost", State: supervisor.Looking, About: about(t, `{"tmdbId":11,"year":2022}`), Added: at(-6), Since: at(-6), Reason: "nothing usable"},
			{Kind: "movie", ID: 3, Title: "Soon", State: supervisor.Unaired, About: about(t, `{"tmdbId":12,"year":2022}`), Added: at(-7)},
			{Kind: "movie", ID: 4, Title: "Gone", State: supervisor.Deleted, About: about(t, `{"tmdbId":13,"year":2022}`), Added: at(-8)},
		},
	}}}
	s.found = []supervisor.Found{
		{Kind: "movie", Details: film},
		{Kind: "series", Details: show},
		{Kind: "movie", Details: about(t, `{"title":"New","tmdbId":30,"year":2024}`)},
		{Kind: "movie", Details: about(t, `{"title":"Kept","tmdbId":31}`), Have: true},
		{Kind: "series", Details: about(t, `{"title":"New show","tmdbId":40,"tvdbId":400,"seasons":[{"seasonNumber":0},{"seasonNumber":1}]}`)},
	}
	s.Handler = newAPI(&api{source: s.fakeSource, version: "1.2.3", log: slog.New(slog.DiscardHandler), wake: func() { s.woken++ }, now: func() time.Time { return seerrNow }}, "k")
	return s
}

// ask returns the reply as something to pick from by path, such as results.0.id.
func (s *seerr) ask(t *testing.T, method, path, body string) (int, func(string) string) {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	r.Header.Set("X-Api-Key", "k")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "private") {
		t.Errorf("%s %s says too much: %s", method, path, w.Body)
	}
	var reply any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return w.Code, func(at string) string {
		v := reply
		for _, part := range strings.Split(at, ".") {
			switch in := v.(type) {
			case map[string]any:
				value, ok := in[part]
				if !ok {
					return "missing"
				}
				v = value
			case []any:
				if part == "len" {
					return fmt.Sprint(len(in))
				}
				var i int
				if _, err := fmt.Sscan(part, &i); err != nil || i >= len(in) {
					return "missing"
				}
				v = in[i]
			default:
				return "missing"
			}
		}
		return fmt.Sprint(v)
	}
}

func TestSeerrReads(t *testing.T) {
	s := newSeerr(t)
	for path, want := range map[string]map[string]string{
		"/status": {
			"version": "1.2.3", "updateAvailable": "false", "restartRequired": "false", "dryRun": "false", "lastCheck.ok": "true", "lastCheck.at": "2026-06-10T12:00:00.000Z",
			"connections.plex": "ok", "connections.radarr": "ok", "connections.sonarr": "down", "connections.torrentClient": "ok", "connections.": "missing", "connections.homeAssistant": "unused",
		},
		"/auth/me": {"id": "1", "requestCount": "5", "email": "<nil>"},
		"/user/1":  {"id": "1"},
		"/user":    {"results.0.id": "1", "pageInfo.results": "1"},
		"/request": {
			"pageInfo.results": "5", "results.0.id": "401", "results.0.type": "tv", "results.0.status": "2", "results.0.media.status": "4", "results.0.seasons.0.seasonNumber": "1",
			"results.0.media.tmdbId": "20", "results.0.media.tvdbId": "200", "results.0.media.downloadStatus.0.sizeLeft": "40",
			"results.1.id": "20", "results.1.status": "5", "results.1.media.status": "5", "results.1.media.tvdbId": "<nil>", "results.1.updatedAt": "2026-06-10T12:00:00.000Z",
			"results.2.status": "1", "results.2.media.status": "2", "results.3.status": "2", "results.3.media.status": "3", "results.4.media.status": "7",
		},
		"/request?take=2&skip=2":                    {"results.len": "2", "results.0.id": "22", "pageInfo.page": "2", "pageInfo.pages": "3"},
		"/request?skip=99&take=x":                   {"results.len": "0", "pageInfo.pageSize": "10"},
		"/request?sort=modified":                    {"results.0.id": "20"},
		"/request?sortDirection=asc":                {"results.0.id": "26"},
		"/request?mediaType=tv":                     {"results.len": "1"},
		"/request?requestedBy=2":                    {"results.len": "0"},
		"/request?filter=pending":                   {"results.len": "1", "results.0.id": "22"},
		"/request?filter=approved":                  {"results.len": "2"},
		"/request?filter=processing":                {"results.len": "1"},
		"/request?filter=available":                 {"results.len": "1"},
		"/request?filter=unavailable&mediaType=all": {"results.len": "3"},
		"/request?filter=deleted":                   {"results.len": "1"},
		"/request?filter=failed":                    {"results.len": "0"},
		"/request/401":                              {"media.mediaType": "tv"},
		"/issue":                                    {"results.len": "1", "results.0.id": "22", "results.0.issueType": "4", "results.0.comments.0.message": "Lost can't be found. Last search: nothing usable."},
		"/issue?filter=resolved":                    {"results.len": "0"},
		"/issue/22":                                 {"status": "1", "createdAt": "2026-06-06T12:00:00.000Z"},
		"/discover/watchlist":                       {"totalResults": "5", "results.0.tmdbId": "20"},
		"/movie/10": {
			"title": "Film", "releaseDate": "2020-05-04", "posterPath": "/abc.jpg", "backdropPath": "<nil>", "runtime": "95", "genres.0.name": "Drama",
			"mediaInfo.status": "5", "mediaInfo.requests.0.id": "20",
		},
		"/movie/30": {"title": "New", "releaseDate": "2024-01-01", "mediaInfo": "missing"},
		"/movie/31": {"mediaInfo.status": "5", "mediaInfo.requests.len": "0", "releaseDate": ""},
		"/tv/20": {
			"name": "Show", "numberOfSeasons": "1", "numberOfEpisodes": "4", "seasons.len": "1", "lastEpisodeToAir.episodeNumber": "2", "lastEpisodeToAir.name": "TBA",
			"nextEpisodeToAir.airDate": "2026-06-14", "externalIds.tvdbId": "200", "firstAirDate": "2021-01-01",
		},
		"/tv/40":                    {"nextEpisodeToAir": "<nil>", "mediaInfo": "missing"},
		"/search?query=a%2520b":     {"totalResults": "5", "results.0.mediaType": "movie", "results.1.name": "Show", "results.1.mediaInfo.status": "4", "results.2.mediaInfo": "missing"},
		"/search?query=100%25+Wolf": {"totalResults": "5"},
		"/search?query=a&page=2":    {"totalResults": "0"},
	} {
		code, at := s.ask(t, http.MethodGet, path, "")
		if code != http.StatusOK {
			t.Errorf("%s: status %d", path, code)
		}
		for field, value := range want {
			if got := at(field); got != value {
				t.Errorf("%s: %s is %s, not %s", path, field, got, value)
			}
		}
	}
	for _, term := range []string{"find a b", "find 100% Wolf"} {
		if !strings.Contains(strings.Join(s.calls, "\n"), term) {
			t.Errorf("no %q in %q", term, s.calls)
		}
	}
	for path, want := range map[string]int{"/user/2": 404, "/request/1": 404, "/request/x": 404, "/issue/20": 404, "/movie/99": 404, "/movie/x": 404, "/tv/99": 404, "/search": 400} {
		if code, at := s.ask(t, http.MethodGet, path, ""); code != want || at("message") == "missing" {
			t.Errorf("%s: status %d", path, code)
		}
	}
}

// Everything that lists titles would look emptier than it is, but the status is there to say why.
func TestSeerrWithAnAppDown(t *testing.T) {
	s := newSeerr(t)
	s.status.Problems = []error{errors.New("private")}
	for path, want := range map[string]int{"/request": 502, "/request/401": 502, "/issue": 502, "/issue/22": 502, "/discover/watchlist": 502, "/movie/10": 502, "/search?query=a": 502, "/status": 200, "/auth/me": 200} {
		if code, _ := s.ask(t, http.MethodGet, path, ""); code != want {
			t.Errorf("%s: status %d, not %d", path, code, want)
		}
	}
	s.err = errors.New("private")
	for _, path := range []string{"/status", "/auth/me", "/user"} {
		if code, _ := s.ask(t, http.MethodGet, path, ""); code != http.StatusBadGateway {
			t.Errorf("%s without the database: status %d", path, code)
		}
	}
}

func TestSeerrRequests(t *testing.T) {
	s := newSeerr(t)
	code, at := s.ask(t, http.MethodPost, "/request", `{"mediaType":"tv","mediaId":40,"seasons":"all"}`)
	if code != http.StatusCreated || at("id") != "801" || at("media.tmdbId") != "40" || at("seasons.len") != "1" || at("status") != "2" || s.woken != 1 {
		t.Errorf("a show: status %d, ID %s, woken %d", code, at("id"), s.woken)
	}
	if code, _ := s.ask(t, http.MethodPost, "/request/22/retry", ""); code != http.StatusOK || s.woken != 2 {
		t.Errorf("a retry: status %d, woken %d", code, s.woken)
	}
	if want := []string{"request series 40", "search movie 2"}; strings.Join(s.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls %q", s.calls)
	}
	for _, body := range []string{"", "{}", `{"mediaType":"person","mediaId":1}`, `{"mediaType":"tv","mediaId":0}`, `{"x":"` + strings.Repeat("x", maxBody) + `"}`} {
		if code, _ := s.ask(t, http.MethodPost, "/request", body); code != http.StatusBadRequest {
			t.Errorf("%.40q: status %d", body, code)
		}
	}
	for _, tt := range []struct {
		err  error
		kind string
		want int
	}{
		{supervisor.ErrHaveIt, "movie", 409},
		{supervisor.ErrHaveIt, "tv", 202},
		{supervisor.ErrDryRun, "movie", 409},
		{supervisor.ErrNotLive, "movie", 409},
		{supervisor.ErrNotOnPlex, "movie", 404},
		{supervisor.ErrUnknownTitle, "tv", 404},
		{errors.New("private"), "movie", 502},
	} {
		s.refuse = tt.err
		if code, at := s.ask(t, http.MethodPost, "/request", `{"mediaType":"`+tt.kind+`","mediaId":30}`); code != tt.want || at("status") != fmt.Sprint(tt.want) {
			t.Errorf("%v: status %d, not %d", tt.err, code, tt.want)
		}
	}
	if s.woken != 2 {
		t.Error("woken for a request that was refused")
	}
	if code, _ := s.ask(t, http.MethodPost, "/request/99/retry", ""); code != http.StatusNotFound {
		t.Errorf("retrying what isn't there: status %d", code)
	}
}
