package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// Where a request is up to, by Seerr's numbers. There is nobody to approve one, so a title that is
// still being looked for is what counts as pending.
const (
	requestPending   = 1
	requestApproved  = 2
	requestCompleted = 5
)

// What there is of a title, by Seerr's numbers.
const (
	mediaUnknown    = 1
	mediaPending    = 2
	mediaProcessing = 3
	mediaPartly     = 4
	mediaAvailable  = 5
	mediaDeleted    = 7
)

const (
	// theUser is the ID of the only user, the owner of the watchlist.
	theUser    = 1
	pageOf     = 10 // how many there are on a page unless asked otherwise
	issueOther = 4
	issueOpen  = 1
	dateOnly   = time.DateOnly
)

// obj is a JSON object. Seerr's have many fields that supervisarr has nothing to say in, which
// clients still need to be there.
type obj = map[string]any

// kindOf is Seerr's name for a kind of title.
func kindOf(kind string) string {
	if kind == "movie" {
		return "movie"
	}
	return "tv"
}

// seerrID is a number for a title that no other has, and that it keeps if it leaves the watchlist
// and comes back.
func seerrID(kind string, d arr.Details) int {
	if kind == "movie" {
		return 2 * d.TMDB
	}
	return 2*d.TVDB + 1
}

// titleOf is what seerrID made a number of: a kind, with the TMDB ID of a film or the TVDB ID of a show.
func titleOf(id int) (kind string, known int) {
	if id%2 == 0 {
		return "movie", id / 2
	}
	return "series", id / 2
}

func requestStatus(t supervisor.TitleStatus) int {
	switch t.State {
	case supervisor.Looking:
		return requestPending
	case supervisor.Coming, supervisor.Unaired:
		return requestApproved
	}
	return requestCompleted
}

func mediaStatus(t supervisor.TitleStatus) int {
	switch {
	case t.State == supervisor.Ready:
		return mediaAvailable
	case t.Has(supervisor.Ready):
		return mediaPartly
	case t.State == supervisor.Deleted:
		return mediaDeleted
	case t.State == supervisor.Looking:
		return mediaPending
	}
	return mediaProcessing
}

// known is a number, or null when it isn't known.
func known(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

func text(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// updated is when a title last changed, as far as is known.
func updated(t supervisor.TitleStatus) time.Time {
	if t.Grab != nil && t.Grab.At.After(t.Added) {
		return t.Grab.At
	}
	return t.Added
}

func newUser(requests int) obj {
	since := stamp(time.Unix(0, 0))
	return obj{
		"id": theUser, "displayName": "Plex", "username": "plex", "plexUsername": nil, "email": nil, "avatar": "/assets/icon-192.png",
		"permissions": 2, "userType": 1, "requestCount": requests, "createdAt": since, "updatedAt": since, "recoveryLinkExpirationDate": nil,
		"movieQuotaLimit": nil, "movieQuotaDays": nil, "tvQuotaLimit": nil, "tvQuotaDays": nil,
	}
}

func newMedia(kind string, d arr.Details, status int, added, changed time.Time) obj {
	return obj{
		"id": seerrID(kind, d), "mediaType": kindOf(kind), "tmdbId": known(d.TMDB), "tvdbId": known(d.TVDB), "imdbId": text(d.IMDB),
		"status": status, "status4k": mediaUnknown, "createdAt": stamp(added), "updatedAt": stamp(changed),
		"downloadStatus": []obj{}, "downloadStatus4k": []obj{},
	}
}

func mediaOf(t supervisor.TitleStatus) obj {
	m := newMedia(t.Kind, t.About, mediaStatus(t), t.Added, updated(t))
	if t.Has(supervisor.Coming) {
		m["downloadStatus"] = []obj{{"mediaType": kindOf(t.Kind), "externalId": t.ID, "title": t.Title, "status": "downloading", "size": t.Download.Size, "sizeLeft": t.Download.Left}}
	}
	return m
}

// requestOf leaves out the media, which has its requests in it in some answers.
func requestOf(t supervisor.TitleStatus, user obj) obj {
	id, seasons := seerrID(t.Kind, t.About), []obj{}
	for _, s := range t.Seasons {
		seasons = append(seasons, obj{"id": s.Number, "seasonNumber": s.Number, "status": requestStatus(t)})
	}
	return obj{
		"id": id, "type": kindOf(t.Kind), "status": requestStatus(t), "is4k": false, "createdAt": stamp(t.Added), "updatedAt": stamp(updated(t)),
		"requestedBy": user, "modifiedBy": user, "seasons": seasons, "seasonCount": len(seasons),
	}
}

func requestWithMedia(t supervisor.TitleStatus, user obj) obj {
	r := requestOf(t, user)
	r["media"] = mediaOf(t)
	return r
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	st, err := a.read(r.Context())
	if err != nil {
		a.failed(w, "read the status", err)
		return
	}
	connections := map[string]string{}
	for _, c := range st.Connections {
		state := "ok"
		switch {
		case errors.Is(c.Err, supervisor.ErrWrongKey):
			state = "wrong API key"
		case c.Err != nil:
			state = "down"
		case c.At.IsZero() && c.Version == "":
			state = "unused"
		}
		connections[map[string]string{"Plex": "plex", client: "torrentClient", permanent: "permanentTorrentClient", "Radarr": "radarr", "Sonarr": "sonarr", "Home Assistant": "homeAssistant"}[c.Name]] = state
	}
	last := obj{"at": nil, "ok": false}
	if !st.Last.At.IsZero() {
		last = obj{"at": stamp(st.Last.At), "ok": st.Last.Err == nil}
	}
	writeJSON(w, http.StatusOK, obj{
		"version": a.version, "commitTag": "local", "updateAvailable": false, "commitsBehind": 0, "restartRequired": false,
		// The rest is supervisarr's own.
		"dryRun": st.DryRun, "lastCheck": last, "connections": connections,
	})
}

func (a *api) me(w http.ResponseWriter, r *http.Request) {
	// Clients test their settings with this, so it must not depend on the other apps.
	st, err := a.read(r.Context())
	if err != nil {
		a.failed(w, "read the titles", err)
		return
	}
	writeJSON(w, http.StatusOK, newUser(len(st.Titles)))
}

func (a *api) user(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("id") != strconv.Itoa(theUser) {
		refuse(w, http.StatusNotFound, "User not found.")
		return
	}
	a.me(w, r)
}

func (a *api) users(w http.ResponseWriter, r *http.Request) {
	st, err := a.read(r.Context())
	if err != nil {
		a.failed(w, "read the titles", err)
		return
	}
	writePage(w, r, []obj{newUser(len(st.Titles))}, func(u obj) any { return u })
}

// writePage answers with the part of a list that take and skip pick.
func writePage[T any](w http.ResponseWriter, r *http.Request, all []T, as func(T) any) {
	number := func(name string, otherwise, least int) int {
		if n, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil && n >= least {
			return n
		}
		return otherwise
	}
	take, skip := number("take", pageOf, 1), number("skip", 0, 0)
	results := []any{}
	for _, t := range all[min(skip, len(all)):] {
		if len(results) == take {
			break
		}
		results = append(results, as(t))
	}
	writeJSON(w, http.StatusOK, obj{
		"pageInfo": obj{"pages": (len(all) + take - 1) / take, "pageSize": take, "results": len(all), "page": skip/take + 1},
		"results":  results,
	})
}

// requestFilters are the filters that Seerr has for requests. They agree with the counts.
var requestFilters = map[string]func(supervisor.TitleStatus) bool{
	"pending":     func(t supervisor.TitleStatus) bool { return t.State == supervisor.Looking },
	"approved":    func(t supervisor.TitleStatus) bool { return requestStatus(t) == requestApproved },
	"processing":  func(t supervisor.TitleStatus) bool { return t.State == supervisor.Coming },
	"available":   func(t supervisor.TitleStatus) bool { return t.State == supervisor.Ready },
	"completed":   func(t supervisor.TitleStatus) bool { return t.State == supervisor.Ready },
	"unavailable": func(t supervisor.TitleStatus) bool { return requestStatus(t) != requestCompleted },
	"deleted":     func(t supervisor.TitleStatus) bool { return t.State == supervisor.Deleted },
	"failed":      func(supervisor.TitleStatus) bool { return false },
}

func (a *api) listRequests(w http.ResponseWriter, r *http.Request) {
	titles, ok := a.titles(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	fits, filtered := requestFilters[q.Get("filter")]
	user := newUser(len(titles))
	var out []supervisor.TitleStatus
	for _, t := range titles {
		kind := q.Get("mediaType")
		if filtered && !fits(t) || kind != "" && kind != "all" && kind != kindOf(t.Kind) || !byTheUser(q) {
			continue
		}
		out = append(out, t)
	}
	at := func(t supervisor.TitleStatus) time.Time { return t.Added }
	if q.Get("sort") == "modified" {
		at = updated
	}
	slices.SortStableFunc(out, func(a, b supervisor.TitleStatus) int { return at(b).Compare(at(a)) })
	if q.Get("sortDirection") == "asc" {
		slices.Reverse(out)
	}
	writePage(w, r, out, func(t supervisor.TitleStatus) any { return requestWithMedia(t, user) })
}

func byTheUser(q url.Values) bool {
	by := q.Get("requestedBy")
	return by == "" || by == strconv.Itoa(theUser)
}

// titleWith finds the title that an ID in the path is for. It has answered already when it returns
// false.
func (a *api) titleWith(w http.ResponseWriter, r *http.Request, titles []supervisor.TitleStatus, missing string) (supervisor.TitleStatus, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	i := slices.IndexFunc(titles, func(t supervisor.TitleStatus) bool { return seerrID(t.Kind, t.About) == id })
	if err != nil || i < 0 {
		refuse(w, http.StatusNotFound, missing)
		return supervisor.TitleStatus{}, false
	}
	return titles[i], true
}

func (a *api) oneRequest(w http.ResponseWriter, r *http.Request) {
	titles, ok := a.titles(w, r)
	if !ok {
		return
	}
	if t, ok := a.titleWith(w, r, titles, "Request not found."); ok {
		writeJSON(w, http.StatusOK, requestWithMedia(t, newUser(len(titles))))
	}
}

// retry searches for what a title lacks, without waiting for its turn.
func (a *api) retry(w http.ResponseWriter, r *http.Request) {
	titles, ok := a.titles(w, r)
	if !ok {
		return
	}
	t, ok := a.titleWith(w, r, titles, "Request not found.")
	if !ok {
		return
	}
	if err := a.source.SearchNow(r.Context(), t.Kind, t.ID); err != nil {
		a.refused(w, "retry a request", err)
		return
	}
	a.changed()
	writeJSON(w, http.StatusOK, requestWithMedia(t, newUser(len(titles))))
}

// unrequest takes a title off the watchlist, whether supervisarr looks after it or not. Seerr has nothing to say
// to that. Removing the media does no more, as Seerr doesn't delete files by that either.
func (a *api) unrequest(missing string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		kind, known := titleOf(id)
		if err != nil || known <= 0 {
			refuse(w, http.StatusNotFound, missing)
			return
		}
		switch err := a.source.Unrequest(r.Context(), kind, known); {
		case errors.Is(err, supervisor.ErrUnknownTitle):
			refuse(w, http.StatusNotFound, missing)
		case err != nil:
			a.refused(w, "take back a request", err)
		default:
			a.changed()
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func (a *api) request(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind string `json:"mediaType"`
		TMDB int    `json:"mediaId"`
		// Which seasons were asked for is ignored, as a watchlist has whole shows.
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&in)
	kind, ok := map[string]string{"movie": "movie", "tv": "series"}[in.Kind]
	if err != nil || !ok || in.TMDB <= 0 {
		refuse(w, http.StatusBadRequest, "A request needs a mediaType of movie or tv, and a mediaId.")
		return
	}
	f, err := a.source.Request(r.Context(), kind, in.TMDB)
	if errors.Is(err, supervisor.ErrHaveIt) && in.Kind == "tv" {
		// Seerr's answer for a show without seasons left to ask for, which clients look out for.
		refuse(w, http.StatusAccepted, "No seasons available to request")
		return
	}
	if err != nil {
		a.refused(w, "make a request", err)
		return
	}
	a.changed()
	t := supervisor.TitleStatus{Kind: kind, Title: f.Title, State: supervisor.Unaired, Added: a.now(), About: f.Details}
	for _, s := range f.Seasons {
		if s.Number > 0 {
			t.Seasons = append(t.Seasons, supervisor.Season{Number: s.Number})
		}
	}
	writeJSON(w, http.StatusCreated, requestWithMedia(t, newUser(1)))
}

func (a *api) refused(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, supervisor.ErrHaveIt):
		refuse(w, http.StatusConflict, "Request for this media already exists.")
	case errors.Is(err, supervisor.ErrDryRun):
		refuse(w, http.StatusConflict, "This is a dry run, which changes nothing.")
	case errors.Is(err, supervisor.ErrNotLive):
		refuse(w, http.StatusConflict, "supervisarr only acts on the titles in watchlist.only, and this isn't one.")
	case errors.Is(err, supervisor.ErrNotOnPlex):
		refuse(w, http.StatusNotFound, "Plex doesn't have this title, so it can't go on the watchlist.")
	case errors.Is(err, supervisor.ErrUnknownTitle):
		refuse(w, http.StatusNotFound, "Media not found. Search for a show before you ask for it.")
	default:
		a.failed(w, what, err)
	}
}

// stuck returns the titles that need the user, which are what Seerr calls issues.
func (a *api) stuck(w http.ResponseWriter, r *http.Request) (stuck []supervisor.TitleStatus, user obj, ok bool) {
	titles, ok := a.titles(w, r)
	for _, t := range titles {
		if t.Stuck(a.now()) {
			stuck = append(stuck, t)
		}
	}
	return stuck, newUser(len(titles)), ok
}

func issueOf(t supervisor.TitleStatus, user obj) obj {
	id, at := seerrID(t.Kind, t.About), stamp(t.Since.Add(supervisor.StuckAfter))
	return obj{
		"id": id, "issueType": issueOther, "status": issueOpen, "problemSeason": 0, "problemEpisode": 0, "createdAt": at, "updatedAt": at,
		"createdBy": user, "modifiedBy": user, "media": mediaOf(t),
		"comments": []obj{{"id": id, "message": t.Title + " can't be found. " + lastSearch(t), "createdAt": at, "updatedAt": at, "user": user}},
	}
}

func (a *api) listIssues(w http.ResponseWriter, r *http.Request) {
	stuck, user, ok := a.stuck(w, r)
	if !ok {
		return
	}
	// One is only here for as long as it's open.
	if q := r.URL.Query(); q.Get("filter") == "resolved" || !byTheUser(q) {
		stuck = nil
	}
	writePage(w, r, stuck, func(t supervisor.TitleStatus) any { return issueOf(t, user) })
}

func (a *api) oneIssue(w http.ResponseWriter, r *http.Request) {
	stuck, user, ok := a.stuck(w, r)
	if !ok {
		return
	}
	if t, ok := a.titleWith(w, r, stuck, "Issue not found."); ok {
		writeJSON(w, http.StatusOK, issueOf(t, user))
	}
}

func (a *api) watchlist(w http.ResponseWriter, r *http.Request) {
	titles, ok := a.titles(w, r)
	if !ok {
		return
	}
	results := []obj{}
	for _, t := range titles {
		id := seerrID(t.Kind, t.About)
		results = append(results, obj{"id": id, "ratingKey": strconv.Itoa(id), "title": t.Title, "mediaType": kindOf(t.Kind), "tmdbId": known(t.About.TMDB)})
	}
	writeJSON(w, http.StatusOK, onePage(results))
}

func onePage(results []obj) obj {
	return obj{"page": 1, "totalPages": 1, "totalResults": len(results), "results": results}
}

func (a *api) search(w http.ResponseWriter, r *http.Request) {
	term := r.URL.Query().Get("query")
	// Home Assistant encodes it twice.
	if again, err := url.PathUnescape(term); err == nil {
		term = again
	}
	if term == "" {
		refuse(w, http.StatusBadRequest, "There is nothing to search for.")
		return
	}
	titles, ok := a.titles(w, r)
	if !ok {
		return
	}
	results := []obj{}
	// Everything is on the first page.
	if page := r.URL.Query().Get("page"); page == "" || page == "1" {
		found, err := a.source.Find(r.Context(), term)
		if err != nil {
			a.failed(w, "search", err)
			return
		}
		for _, f := range found {
			results = append(results, newResult(f, titles))
		}
	}
	writeJSON(w, http.StatusOK, onePage(results))
}

// newResult is what a search and a title's details have in common. mediaInfo is left out for a title
// that isn't there, as Seerr does.
func newResult(f supervisor.Found, titles []supervisor.TitleStatus) obj {
	out := obj{
		"id": f.TMDB, "mediaType": kindOf(f.Kind), "overview": f.Overview, "popularity": 0, "voteAverage": 0, "voteCount": 0, "genreIds": []int{},
		"originalLanguage": "", "posterPath": text(f.TMDBImage("poster")), "backdropPath": text(f.TMDBImage("fanart")),
	}
	if f.Kind == "movie" {
		out["title"], out["originalTitle"], out["adult"], out["video"] = f.Title, f.Title, false, false
		out["releaseDate"] = date(f.Year, f.Cinemas, f.Digital, f.Physical)
	} else {
		out["name"], out["originalName"], out["originCountry"] = f.Title, f.Title, []string{}
		out["firstAirDate"] = date(f.Year, f.FirstAired)
	}
	id := seerrID(f.Kind, f.Details)
	i := slices.IndexFunc(titles, func(t supervisor.TitleStatus) bool { return seerrID(t.Kind, t.About) == id })
	switch {
	case i >= 0:
		media := mediaOf(titles[i])
		media["requests"] = []obj{requestOf(titles[i], newUser(len(titles)))}
		out["mediaInfo"] = media
	case f.Have:
		media := newMedia(f.Kind, f.Details, mediaAvailable, time.Unix(0, 0), time.Unix(0, 0))
		media["requests"] = []obj{}
		out["mediaInfo"] = media
	}
	return out
}

// date is the first date that is known, or the start of the year when none is.
func date(year int, dates ...*time.Time) string {
	for _, d := range dates {
		if d != nil {
			return d.Format(dateOnly)
		}
	}
	if year == 0 {
		return ""
	}
	return time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).Format(dateOnly)
}

// details answers with a title, and more says what else there is to say about its kind.
func (a *api) details(w http.ResponseWriter, r *http.Request, kind string, more func(obj, supervisor.Found, *supervisor.TitleStatus)) {
	titles, ok := a.titles(w, r)
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		refuse(w, http.StatusNotFound, "Media not found.")
		return
	}
	var on *supervisor.TitleStatus
	if i := slices.IndexFunc(titles, func(t supervisor.TitleStatus) bool { return t.Kind == kind && t.About.TMDB == id }); i >= 0 {
		on = &titles[i]
	}
	f, err := a.lookUp(r.Context(), kind, id, on)
	if err != nil {
		a.refused(w, "look a title up", err)
		return
	}
	out := newResult(f, titles)
	genres := []obj{}
	for i, g := range f.Genres {
		genres = append(genres, obj{"id": i + 1, "name": g})
	}
	out["genres"], out["keywords"], out["tagline"] = genres, []obj{}, ""
	more(out, f, on)
	writeJSON(w, http.StatusOK, out)
}

// lookUp saves asking the apps about a title that was just read.
func (a *api) lookUp(ctx context.Context, kind string, id int, on *supervisor.TitleStatus) (supervisor.Found, error) {
	if on != nil {
		return supervisor.Found{Kind: kind, Details: on.About}, nil
	}
	return a.source.LookUp(ctx, kind, id)
}

func (a *api) movie(w http.ResponseWriter, r *http.Request) {
	a.details(w, r, "movie", func(out obj, f supervisor.Found, _ *supervisor.TitleStatus) {
		out["runtime"], out["imdbId"], out["budget"], out["revenue"] = f.Runtime, text(f.IMDB), 0, 0
	})
}

func (a *api) tv(w http.ResponseWriter, r *http.Request) {
	a.details(w, r, "series", func(out obj, f supervisor.Found, on *supervisor.TitleStatus) {
		seasons, episodes := []obj{}, 0
		for _, s := range f.Seasons {
			if s.Number == 0 {
				continue // specials, which supervisarr leaves alone
			}
			episodes += s.Statistics.Episodes
			seasons = append(seasons, obj{
				"id": s.Number, "seasonNumber": s.Number, "name": "Season " + strconv.Itoa(s.Number), "overview": "",
				"episodeCount": s.Statistics.Episodes, "airDate": nil, "posterPath": "",
			})
		}
		out["seasons"], out["numberOfSeasons"], out["numberOfEpisodes"], out["languages"] = seasons, len(seasons), episodes, []string{}
		out["externalIds"] = obj{"tvdbId": known(f.TVDB), "imdbId": text(f.IMDB)}
		out["lastAirDate"] = date(f.Year, f.LastAired, f.FirstAired)
		var last, next supervisor.Episode
		if on != nil {
			last, next = aroundNow(on.Seasons, a.now())
		}
		out["lastEpisodeToAir"], out["nextEpisodeToAir"] = episodeOf(last), nil
		if next.ID != 0 {
			out["nextEpisodeToAir"] = episodeOf(next)
		}
	})
}

// aroundNow returns the latest episode to air and the next one, each empty when there isn't one.
func aroundNow(seasons []supervisor.Season, now time.Time) (last, next supervisor.Episode) {
	for _, s := range seasons {
		for _, e := range s.Episodes {
			switch {
			case e.Aired == nil:
			case e.Aired.After(now):
				if next.Aired == nil || e.Aired.Before(*next.Aired) {
					next = e
				}
			case last.Aired == nil || !e.Aired.Before(*last.Aired):
				last = e
			}
		}
	}
	return last, next
}

func episodeOf(e supervisor.Episode) obj {
	var aired any
	if e.Aired != nil {
		aired = e.Aired.Format(dateOnly)
	}
	return obj{"id": e.ID, "name": cmp.Or(e.Title, "TBA"), "overview": "", "episodeNumber": e.Number, "stillPath": "", "airDate": aired}
}
