package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/logs"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const password = "correct horse battery"

func (f *fakeSource) PausedStill(_ context.Context, kind string, without []string) supervisor.Paused {
	f.asked = kind + " " + strings.Join(without, ",")
	return f.still
}

type fakeSource struct {
	still      supervisor.Paused
	viewed     []supervisor.Viewed
	parts      []supervisor.Part
	settings   config.Config
	setUp      supervisor.SetUpState
	indexers   []supervisor.SetIndexer
	unread     error // of what Prowlarr has
	sites      []arr.Site
	tried      []config.Indexer
	fails      func(config.Indexer) error
	gone       bool // what is removed was all there was
	asked      string
	about      supervisor.EpisodeInfo
	aboutErr   error
	suggestion supervisor.Suggestion
	result     supervisor.Result
	offered    supervisor.Offered
	status     supervisor.Status
	decisions  []store.Decision
	err        error
	refuse     error // of a request
	poster     []byte
	kept       *supervisor.Details // what isn't supervisarr's any more
	details    supervisor.Details
	calls      []string
	found      []supervisor.Found
	forYou     *supervisor.ForYou       // nil when it's off
	better     *supervisor.BetterCopies // likewise
	rules      *supervisor.QualityRules // likewise
	offers     supervisor.Offers
	pages      []supervisor.Page
	keptOnes   []supervisor.KeptTitle
	keptErr    error
	seen       map[int]time.Time
	fix        supervisor.Fix
	lines      []logs.Line
}

func (f *fakeSource) Offer(_ context.Context, term string) (supervisor.Offers, error) {
	f.calls = append(f.calls, "offer "+term)
	return f.offers, f.err
}

func (f *fakeSource) SetWants(_ context.Context, id int, seasons []int, fresh bool) error {
	f.calls = append(f.calls, fmt.Sprintf("seasons %d %v %t", id, seasons, fresh))
	return f.refuse
}

func (f *fakeSource) StopFollowing(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("unfollow %s %d", kind, id))
	return f.refuse
}

func (f *fakeSource) Remove(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("remove title %s %d", kind, id))
	return f.refuse
}

func (f *fakeSource) Unrequest(_ context.Context, kind string, known int) error {
	f.calls = append(f.calls, fmt.Sprintf("unrequest %s %d", kind, known))
	return f.refuse
}

func (f *fakeSource) Stream(_ context.Context, kind string, tmdb int) error {
	f.calls = append(f.calls, fmt.Sprintf("stream %s %d", kind, tmdb))
	return f.refuse
}

func (f *fakeSource) Undo(_ context.Context, kind string, tmdb int) error {
	f.calls = append(f.calls, fmt.Sprintf("undo %s %d", kind, tmdb))
	return f.refuse
}

func (f *fakeSource) KeepNew(_ context.Context, kind string, tmdb int) error {
	f.calls = append(f.calls, fmt.Sprintf("keep new %s %d", kind, tmdb))
	return f.refuse
}

func (f *fakeSource) FoundPoster(_ context.Context, kind string, tmdb int) ([]byte, error) {
	f.calls = append(f.calls, fmt.Sprintf("found poster %s %d", kind, tmdb))
	return f.poster, f.err
}

func (f *fakeSource) Keep(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("keep %s %d", kind, id))
	return f.refuse
}

func (f *fakeSource) KeepOff(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("keep off %s %d", kind, id))
	return f.refuse
}

func (f *fakeSource) StartFrom(_ context.Context, kind string, id, episode int) error {
	f.calls = append(f.calls, fmt.Sprintf("start %s %d %d", kind, id, episode))
	return f.refuse
}

func (f *fakeSource) RemoveFiles(_ context.Context, kind string, id int, which supervisor.Which) (bool, error) {
	f.calls = append(f.calls, fmt.Sprintf("remove files %s %d %+v", kind, id, which))
	return f.gone, f.refuse
}

func (f *fakeSource) List(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("list %s %d", kind, id))
	return f.refuse
}

func (f *fakeSource) Unlist(_ context.Context, kind string, id int) (bool, error) {
	f.calls = append(f.calls, fmt.Sprintf("unlist %s %d", kind, id))
	return f.gone, f.refuse
}

func (f *fakeSource) MarkWatched(_ context.Context, kind string, id int, part supervisor.Stretch, watched bool) error {
	f.calls = append(f.calls, fmt.Sprintf("watched %s %d %+v %t", kind, id, part, watched))
	return f.refuse
}

func (f *fakeSource) GetAll(_ context.Context, kind string, id, season int) error {
	f.calls = append(f.calls, fmt.Sprintf("all %s %d %d", kind, id, season))
	return f.refuse
}

func (f *fakeSource) SeenFilms(context.Context) map[int]time.Time { return f.seen }

func (f *fakeSource) PlexPoster(_ context.Context, key string) ([]byte, error) {
	if key != "5" {
		return nil, supervisor.ErrUnknownTitle
	}
	return []byte("\x89PNG\r\n\x1a\n"), nil
}

func (f *fakeSource) Pages(context.Context) []supervisor.Page { return f.pages }

func (f *fakeSource) KeptTitles(context.Context) ([]supervisor.KeptTitle, error) {
	return f.keptOnes, f.keptErr
}

func (f *fakeSource) History(context.Context) ([]supervisor.Viewed, error) { return f.viewed, f.err }

func (f *fakeSource) HistoryPoster(_ context.Context, kind, id string) ([]byte, error) {
	f.asked = kind + "/" + id
	return []byte("\x89PNG\r\n\x1a\n"), f.err
}

func (f *fakeSource) HistoryEpisodes(context.Context, string) (supervisor.Viewed, []supervisor.Part, error) {
	if f.err != nil {
		return supervisor.Viewed{}, nil, f.err
	}
	return f.viewed[0], f.parts, nil
}

func (f *fakeSource) Unwatch(_ context.Context, kind, id string, part supervisor.Part) error {
	f.asked = fmt.Sprintf("%s/%s %d/%d", kind, id, part.Season, part.Episode)
	return f.err
}

func (f *fakeSource) BetterCopiesOn() bool { return f.better != nil }

func (f *fakeSource) BetterCopies(context.Context) (supervisor.BetterCopies, error) {
	return *f.better, f.err
}

func (f *fakeSource) Settings() config.Config { return f.settings }

func (f *fakeSource) SetUpState(context.Context) supervisor.SetUpState { return f.setUp }

func (f *fakeSource) ProwlarrState(context.Context) supervisor.SetUpState { return f.setUp }

func (f *fakeSource) SetIndexers(context.Context) ([]supervisor.SetIndexer, error) {
	return f.indexers, f.unread
}

func (f *fakeSource) ChangeIndexers(change func([]config.Indexer) []config.Indexer) error {
	next, err := f.settings.ChangeIndexers(change)
	if err == nil {
		f.settings = next
	}
	return err
}

func (f *fakeSource) Sites(context.Context) ([]arr.Site, error) { return f.sites, f.unread }

func (f *fakeSource) TryIndexer(_ context.Context, i config.Indexer) error {
	f.tried = append(f.tried, i)
	return f.fails(i)
}

func (f *fakeSource) RemoveIndexer(_ context.Context, name string) error {
	f.asked = "remove " + name
	return f.refuse
}

func (f *fakeSource) ChangeSettings(changes map[string]string) error {
	if f.err != nil {
		return f.err
	}
	next, err := f.settings.Change(changes)
	if err == nil {
		f.settings = next
	}
	return err
}

func (f *fakeSource) QualityOn() bool { return f.rules != nil }

func (f *fakeSource) QualityRules(context.Context) supervisor.QualityRules { return *f.rules }

func (f *fakeSource) ForYouOn() bool { return f.forYou != nil }

func (f *fakeSource) ForYou(_ context.Context, genre string) (supervisor.ForYou, error) {
	out := *f.forYou
	for _, g := range out.Genres {
		if strings.EqualFold(g, genre) {
			out.Genre = g
		}
	}
	return out, f.err
}

func (f *fakeSource) AddSuggested(_ context.Context, kind, id string) error {
	f.calls = append(f.calls, "add "+kind+" "+id)
	return f.refuse
}

func (f *fakeSource) Dismiss(_ context.Context, kind, id string, why store.Mark) error {
	f.calls = append(f.calls, string(why)+" "+kind+" "+id)
	return f.refuse
}

func (f *fakeSource) SeeTitle(_ context.Context, kind, id string, part supervisor.Part) error {
	f.calls = append(f.calls, fmt.Sprintf("see %s %s %d %d", kind, id, part.Season, part.Episode))
	return f.refuse
}

func (f *fakeSource) UnseeTitle(_ context.Context, kind, id string) error {
	f.calls = append(f.calls, "unsee "+kind+" "+id)
	return f.refuse
}

func (f *fakeSource) SuggestedPoster(_ context.Context, kind, id string) ([]byte, error) {
	f.calls = append(f.calls, "poster "+kind+" "+id)
	return f.poster, f.err
}

func (f *fakeSource) Suggestion(_ context.Context, kind, id string) (supervisor.Suggestion, error) {
	f.calls = append(f.calls, "suggestion "+kind+" "+id)
	return f.suggestion, f.err
}

func (f *fakeSource) Result(_ context.Context, kind string, tmdb int) (supervisor.Result, error) {
	f.calls = append(f.calls, fmt.Sprintf("result %s %d", kind, tmdb))
	return f.result, f.err
}

func (f *fakeSource) Find(_ context.Context, term string) ([]supervisor.Found, error) {
	f.calls = append(f.calls, "find "+term)
	return f.found, f.err
}

func (f *fakeSource) LookUp(_ context.Context, kind string, tmdb int) (supervisor.Found, error) {
	for _, x := range f.found {
		if x.Kind == kind && x.TMDB == tmdb {
			return x, f.err
		}
	}
	return supervisor.Found{}, supervisor.ErrUnknownTitle
}

func (f *fakeSource) Request(ctx context.Context, kind string, tmdb int) (supervisor.Found, error) {
	f.calls = append(f.calls, fmt.Sprintf("request %s %d", kind, tmdb))
	if f.refuse != nil {
		return supervisor.Found{}, f.refuse
	}
	return f.LookUp(ctx, kind, tmdb)
}

func (f *fakeSource) Decisions(context.Context, int) ([]store.Decision, error) {
	return f.decisions, f.err
}

func (f *fakeSource) Status(context.Context) (supervisor.Status, error) { return f.status, f.err }

func (f *fakeSource) Poster(_ context.Context, kind string, id int) ([]byte, error) {
	f.calls = append(f.calls, fmt.Sprintf("poster %s %d", kind, id))
	return f.poster, f.err
}

func (f *fakeSource) Details(_ context.Context, kind string, id int) (supervisor.Details, error) {
	f.calls = append(f.calls, fmt.Sprintf("details %s %d", kind, id))
	return f.details, f.err
}

func (f *fakeSource) Kept(_ context.Context, kind string, id int) (supervisor.Details, error) {
	if f.kept == nil {
		return supervisor.Details{}, supervisor.ErrUnknownTitle
	}
	return *f.kept, nil
}

func episodes(states ...supervisor.State) []supervisor.Episode {
	var out []supervisor.Episode
	for i, s := range states {
		out = append(out, supervisor.Episode{Number: i + 1, State: s})
	}
	return out
}

func (f *fakeSource) PlexEpisodeInfo(_ context.Context, id string, season, number int) (supervisor.EpisodeInfo, error) {
	f.asked = fmt.Sprintf("episode %d of season %d of %s", number, season, id)
	return f.about, f.aboutErr
}

func (f *fakeSource) EpisodeInfo(_ context.Context, series, episode int) (supervisor.EpisodeInfo, error) {
	f.asked = fmt.Sprintf("episode %d of %d", episode, series)
	return f.about, f.aboutErr
}

func (f *fakeSource) OfferSwap(_ context.Context, kind string, id int, scope supervisor.Scope, episode int) (supervisor.Offered, error) {
	f.calls = append(f.calls, fmt.Sprintf("offer %s %d %q %d", kind, id, scope, episode))
	return f.offered, f.err
}

func (f *fakeSource) Swap(_ context.Context, kind string, id int, pick supervisor.Picked) error {
	f.calls = append(f.calls, fmt.Sprintf("swap %s %d %+v", kind, id, pick))
	return f.refuse
}

func (f *fakeSource) OfferPick(_ context.Context, kind string, id int, scope supervisor.Scope, episode int) (supervisor.Offered, error) {
	f.calls = append(f.calls, fmt.Sprintf("offer pick %s %d %q %d", kind, id, scope, episode))
	return f.offered, f.err
}

func (f *fakeSource) Pick(_ context.Context, kind string, id int, pick supervisor.Picked) error {
	f.calls = append(f.calls, fmt.Sprintf("pick %s %d %+v", kind, id, pick))
	return f.refuse
}

func (f *fakeSource) KeepLooking(_ context.Context, kind string, id int, pick supervisor.Picked) error {
	f.calls = append(f.calls, fmt.Sprintf("look %s %d %+v", kind, id, pick))
	return f.refuse
}

func (f *fakeSource) StopSwap(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("stop %s %d", kind, id))
	return f.refuse
}

func (f *fakeSource) SearchNow(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("search %s %d", kind, id))
	return f.err
}

func (f *fakeSource) GetAgain(_ context.Context, kind string, id int) error {
	f.calls = append(f.calls, fmt.Sprintf("again %s %d", kind, id))
	return f.err
}

// send makes a request as someone who has logged in.
func send(t *testing.T, f *fakeSource, r *http.Request) (res *httptest.ResponseRecorder, body string, woken int) {
	t.Helper()
	h := New(f, NewGuard(password), slog.New(slog.DiscardHandler), func() { woken++ })
	r.AddCookie(logIn(t, h))
	res = httptest.NewRecorder()
	h.ServeHTTP(res, r)
	return res, res.Body.String(), woken
}

func logIn(t *testing.T, h http.Handler) *http.Cookie {
	t.Helper()
	res := try(h, password)
	c, err := http.ParseSetCookie(res.Header().Get("Set-Cookie"))
	if err != nil || res.Code != http.StatusSeeOther || !c.HttpOnly || c.Secure {
		t.Fatalf("login: status %d, cookie %v, error %v", res.Code, c, err)
	}
	return c
}

func try(h http.Handler, given string) *httptest.ResponseRecorder {
	res := httptest.NewRecorder()
	h.ServeHTTP(res, form("/login", url.Values{"password": {given}}))
	return res
}

func get(path string) *http.Request { return httptest.NewRequest(http.MethodGet, path, nil) }

func form(path string, values url.Values) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	return r
}

func post(path, kind, id string) *http.Request {
	return form(path, url.Values{"kind": {kind}, "id": {id}})
}

func TestNeedsALogin(t *testing.T) {
	f := &fakeSource{}
	h := New(f, NewGuard(password), slog.New(slog.DiscardHandler), func() { t.Error("woken") })
	for _, cookie := range []string{"", "made-up"} {
		for _, r := range []*http.Request{get("/"), get("/titles"), get("/title/movie/1"), get("/poster/movie/1"), get("/logs"), get("/activity"), post("/search", "movie", "1"), post("/again", "movie", "1"), post("/swap", "movie", "1")} {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
			res := httptest.NewRecorder()
			h.ServeHTTP(res, r)
			if res.Code != http.StatusSeeOther || res.Header().Get("Location") != "/login" || len(f.calls) > 0 {
				t.Errorf("%s with cookie %q: status %d, calls %v", r.URL, cookie, res.Code, f.calls)
			}
		}
	}
}

func TestLogout(t *testing.T) {
	h := New(&fakeSource{}, NewGuard(password), slog.New(slog.DiscardHandler), func() {})
	c := logIn(t, h)
	for i, want := range []int{http.StatusOK, http.StatusSeeOther, http.StatusSeeOther} {
		r := get("/logs")
		if i == 1 {
			r = form("/logout", nil)
		}
		r.AddCookie(c)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, r)
		if res.Code != want {
			t.Errorf("step %d: status %d", i, res.Code)
		}
	}
}

func TestWrongPasswords(t *testing.T) {
	h := New(&fakeSource{}, NewGuard(password), slog.New(slog.DiscardHandler), func() {})
	for range maxFailures {
		if res := try(h, "wrong"); res.Code != http.StatusUnauthorized || res.Header().Get("Set-Cookie") != "" {
			t.Fatalf("status %d", res.Code)
		}
	}
	if res := try(h, password); res.Code != http.StatusTooManyRequests {
		t.Errorf("after %d failures: status %d", maxFailures, res.Code)
	}
}

func TestSessionsRunOut(t *testing.T) {
	g := NewGuard(password)
	clock := time.Now()
	g.now = func() time.Time { return clock }
	session, _, _ := g.login(password)
	r := get("/")
	r.AddCookie(&http.Cookie{Name: cookieName, Value: session})
	for _, step := range []struct {
		after time.Duration
		want  bool
	}{{sessionFor - time.Hour, true}, {sessionFor - time.Hour, true}, {sessionFor + time.Hour, false}} {
		clock = clock.Add(step.after)
		if g.valid(r) != step.want {
			t.Errorf("after %s: valid is %v", step.after, !step.want)
		}
	}
	for range maxFailures {
		g.login("wrong")
	}
	clock = clock.Add(failureWindow)
	if _, problem, _ := g.login(password); problem != "" {
		t.Errorf("still locked out: %s", problem)
	}
}

func TestSecureCookieOverHTTPS(t *testing.T) {
	r := form("/login", url.Values{"password": {password}})
	r.Header.Set("X-Forwarded-Proto", "https")
	res := httptest.NewRecorder()
	New(&fakeSource{}, NewGuard(password), slog.New(slog.DiscardHandler), func() {}).ServeHTTP(res, r)
	if c := res.Header().Get("Set-Cookie"); !strings.Contains(c, "Secure") {
		t.Errorf("cookie %q", c)
	}
}

func TestButtons(t *testing.T) {
	for path, call := range map[string]string{"/search": "search series 4", "/again": "again series 4"} {
		f := &fakeSource{}
		res, _, woken := send(t, f, post(path, "series", "4"))
		if res.Code != http.StatusSeeOther || len(f.calls) != 1 || f.calls[0] != call || woken != 1 {
			t.Errorf("%s: status %d, calls %v, woken %d", path, res.Code, f.calls, woken)
		}
	}
}

func TestRefusedButtons(t *testing.T) {
	foreign := post("/again", "movie", "1")
	foreign.Header.Set("Sec-Fetch-Site", "cross-site")
	for name, tt := range map[string]struct {
		r    *http.Request
		err  error
		want int
	}{
		"another site":  {foreign, nil, http.StatusForbidden},
		"no ID":         {post("/search", "movie", "x"), nil, http.StatusBadRequest},
		"unknown title": {post("/search", "movie", "1"), supervisor.ErrUnknownTitle, http.StatusNotFound},
		"app down":      {post("/search", "movie", "1"), errors.New("private detail"), http.StatusBadGateway},
		"wrong method":  {get("/search"), nil, http.StatusMethodNotAllowed},
	} {
		res, body, woken := send(t, &fakeSource{err: tt.err}, tt.r)
		if res.Code != tt.want || woken != 0 || strings.Contains(body, "private") {
			t.Errorf("%s: status %d, woken %d, body %q", name, res.Code, woken, body)
		}
	}
}

// Each button that can't do what it says ends on a page like the others, which leads back.
func TestFailedButtons(t *testing.T) {
	title := func(path, from string) *http.Request {
		return form(path, url.Values{"kind": {"series"}, "id": {"4"}, "from": {from}, "filter": {"find=harbour"}})
	}
	pick := func(do string) *http.Request {
		return form("/new", url.Values{"do": {do}, "kind": {"movie"}, "id": {"7"}, "filter": {"find=harbour"}})
	}
	down := errors.New("private")
	for name, tt := range map[string]struct {
		r      *http.Request
		refuse error
		status int
		said   string
		link   string
	}{
		"app down, from a title": {title("/keep", "title"), down, http.StatusBadGateway, "Sonarr didn&#39;t answer", "/title/series/4"},
		"app down, from titles":  {title("/keep", "titles"), down, http.StatusBadGateway, "Sonarr didn&#39;t answer", "/titles?find=harbour"},
		"title gone":             {title("/keep", "title"), supervisor.ErrUnknownTitle, http.StatusNotFound, "isn&#39;t here any more", "/titles"},
		"nowhere to keep it":     {title("/keep", "title"), supervisor.ErrNowhereToKeep, http.StatusConflict, "no permanent library", "/title/series/4"},
		"not live":               {title("/keep", "title"), supervisor.ErrNotLive, http.StatusConflict, "isn&#39;t live yet", "/title/series/4"},
		"found, not live":        {pick("stream"), supervisor.ErrNotLive, http.StatusConflict, "<code>watchlist.only</code>, in the configuration file", "/titles?find=harbour"},
		"bad request":            {post("/search", "movie", "x"), nil, http.StatusBadRequest, "didn&#39;t understand", "/titles"},
		"found, app down":        {pick("keep"), down, http.StatusBadGateway, "Radarr didn&#39;t answer", "/titles?find=harbour"},
		"found, Plex down":       {pick("stream"), down, http.StatusBadGateway, "Plex or Radarr didn&#39;t answer", "/titles?find=harbour"},
		"found, not on Plex":     {pick("stream"), supervisor.ErrNotOnPlex, http.StatusConflict, "Plex doesn&#39;t know this title", "/titles?find=harbour"},
		"found, unknown button":  {pick("eat"), nil, http.StatusBadRequest, "didn&#39;t understand", "/titles?find=harbour"},
	} {
		res, body, _ := send(t, &fakeSource{refuse: tt.refuse}, tt.r)
		if res.Code != tt.status || !strings.Contains(res.Header().Get("Content-Type"), "text/html") || strings.Contains(body, "private") {
			t.Errorf("%s: status %d, %s", name, res.Code, res.Header())
		}
		for _, want := range []string{`<nav class="tabs"`, tt.said, `href="` + tt.link + `">`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: no %q in the page", name, want)
			}
		}
	}
}

func TestPage(t *testing.T) {
	now := time.Now()
	f := &fakeSource{status: supervisor.Status{
		DryRun: true,
		Last:   supervisor.LastPass{At: now.Add(-3 * time.Minute), Full: true, Err: errors.New("plex is down")},
		Titles: []supervisor.TitleStatus{
			{Kind: "movie", ID: 1, Title: "<script>alert(1)</script>", State: supervisor.Looking, Reason: "no usable release among 3 found", Next: now.Add(5*time.Hour + time.Minute)},
			{Kind: "series", ID: 2, Title: "A show", State: supervisor.Ready, Seasons: []supervisor.Season{
				{Number: 1, Episodes: episodes(supervisor.Ready, supervisor.Deleted)}, {Number: 2, Episodes: episodes(supervisor.Later)},
			}},
			{Kind: "movie", ID: 3, Title: "Gone", State: supervisor.Deleted},
		},
		Problems: []error{errors.New("sonarr: gone")},
	}}
	res, body, _ := send(t, f, get("/titles?done=again"))
	if res.Code != http.StatusOK || !strings.Contains(res.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("status %d, headers %v", res.Code, res.Header())
	}
	for _, want := range []string{
		"dry run", "3 minutes ago, didn&#39;t finish", "plex is down", "too little free space", "sonarr: gone", "Getting it again",
		"&lt;script&gt;", "Finding a copy", ">1 episode<", `<option value="looking">`, "<svg",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Error("a title was not escaped")
	}
}

func TestSaysHowManyTitlesAreLive(t *testing.T) {
	for want, l := range map[string]supervisor.Limits{
		"Only 2 titles are live.":    {On: true, Known: true, Titles: 2},
		"Only 1 title is live.":      {On: true, Known: true, Titles: 1},
		"No title is live.":          {On: true, Known: true},
		"Only some titles are live.": {On: true},
	} {
		for _, path := range []string{"/", "/titles"} {
			if _, body, _ := send(t, &fakeSource{status: supervisor.Status{Limits: l}}, get(path)); !strings.Contains(body, want) || !strings.Contains(body, "<code>watchlist.only</code>") {
				t.Errorf("%s: no %q", path, want)
			}
		}
	}
	if _, body, _ := send(t, &fakeSource{}, get("/titles")); strings.Contains(body, "live.") {
		t.Error("says so when all of them are")
	}
	if p := newTitlePage(supervisor.Details{TitleStatus: supervisor.TitleStatus{NotLive: true}}, "", time.Now()); p.Trial == nil {
		t.Error("a title's page doesn't say that it isn't live")
	}
}

// What would be refused isn't offered, and everything else still is.
func TestOnlyLiveTitlesHaveButtons(t *testing.T) {
	for _, notLive := range []bool{false, true} {
		long := time.Now().AddDate(0, 0, -9)
		film := supervisor.TitleStatus{Kind: "movie", ID: 1, Title: "Fog", State: supervisor.Looking, Reason: "no usable release among 0 found", Since: long, KeepsIn: "Films", NotLive: notLive}
		gone := supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Rain", State: supervisor.Deleted, NotLive: notLive}
		show := supervisor.TitleStatus{Kind: "series", ID: 3, Title: "Hail", State: supervisor.Ready, KeepsIn: "Shows", CanStart: true, NotLive: notLive, Seasons: []supervisor.Season{
			{Number: 1, Episodes: episodes(supervisor.Ready, supervisor.Deleted, supervisor.Later)},
		}}
		status := supervisor.Status{Limits: supervisor.Limits{On: true}, Titles: []supervisor.TitleStatus{film, gone, show}}
		picks := suggestions()
		picks.NotLive = map[feed.Key]bool{}
		for _, p := range picks.Rows[0].Picks {
			picks.NotLive[p.Key] = notLive
		}
		found := supervisor.Offers{Limits: status.Limits, Titles: []supervisor.Offer{{
			Found: supervisor.Found{Kind: "movie", Details: arr.Details{Title: "Sleet", TMDB: 9}}, KeepsIn: "Films", NotLive: notLive,
		}}}
		for name, page := range map[string]struct {
			path    string
			from    *fakeSource
			buttons []string
			stays   string
		}{
			"overview": {"/", &fakeSource{status: status}, []string{`action="/search"`}, "Fog"},
			"titles":   {"/titles?show=deleted", &fakeSource{status: status}, nil, "Rain"},
			"deleted":  {"/title/movie/2", &fakeSource{details: supervisor.Details{TitleStatus: gone}}, []string{`action="/again"`}, "Rain"},
			"film":     {"/title/movie/1", &fakeSource{details: supervisor.Details{TitleStatus: film}}, []string{`action="/search"`, `action="/keep"`, `class="title-actions"`}, "Fog"},
			"show": {"/title/series/3", &fakeSource{details: supervisor.Details{TitleStatus: show}}, []string{
				`id="swap"`, `action="/start"`, `action="/again"`, `action="/all"`, `action="/keep"`, "data-opens=\"start-from\"", " data-starts",
			}, "Season 1"},
			"search":  {"/new?find=sleet", &fakeSource{offers: found}, []string{`value="stream"`, `value="keep"`}, "Sleet"},
			"for you": {"/for-you", &fakeSource{forYou: picks}, []string{`value="add"`, "puts it on your Plex watchlist"}, `title="Watched"`},
		} {
			_, body, _ := send(t, page.from, get(page.path))
			if !strings.Contains(body, page.stays) {
				t.Errorf("%s: no %q", name, page.stays)
			}
			for _, b := range page.buttons {
				if strings.Contains(body, b) == notLive {
					t.Errorf("%s, not live is %v: %q is there or missing", name, notLive, b)
				}
			}
			if notLive && name != "for you" && !strings.Contains(body, "<code>watchlist.only</code> in the configuration file") {
				t.Errorf("%s: doesn't say why", name)
			}
		}
	}
}

func TestEmptyAndFailedPages(t *testing.T) {
	if _, body, _ := send(t, &fakeSource{}, get("/titles")); !strings.Contains(body, "No titles yet") || !strings.Contains(body, "still running") {
		t.Errorf("empty page: %s", body)
	}
	if res, body, _ := send(t, &fakeSource{err: errors.New("private")}, get("/")); res.Code != http.StatusInternalServerError || strings.Contains(body, "private") {
		t.Errorf("failed page: %d %s", res.Code, body)
	}
}

func TestAssets(t *testing.T) {
	for path, kind := range map[string]string{"style.css": "text/css", "inter.woff2": "font/woff2", "favicon.svg": "image/svg+xml", "refresh.js": "text/javascript", "logs.js": "text/javascript", "manifest.json": "application/json", "icon-180.png": "image/png", "icon-192.png": "image/png", "icon-512.png": "image/png"} {
		if res, _, _ := send(t, &fakeSource{}, get("/assets/"+path)); res.Code != http.StatusOK || !strings.HasPrefix(res.Header().Get("Content-Type"), kind) {
			t.Errorf("%s: %d %s", path, res.Code, res.Header().Get("Content-Type"))
		}
	}
}

func (f *fakeSource) Fix(_ context.Context, kind, hash string, title int) (supervisor.Fix, error) {
	f.calls = append(f.calls, fmt.Sprintf("fix %s %s %d", kind, hash, title))
	return f.fix, f.err
}

func (f *fakeSource) MatchFiles(_ context.Context, kind, hash string, title int, picks map[string][]int) error {
	f.calls = append(f.calls, fmt.Sprintf("match %s %s %d %v", kind, hash, title, picks))
	return f.refuse
}

func (f *fakeSource) OfferFix(_ context.Context, kind, hash string) (supervisor.Offered, error) {
	f.calls = append(f.calls, fmt.Sprintf("offer fix %s %s", kind, hash))
	return f.offered, f.err
}

func (f *fakeSource) FixWith(_ context.Context, kind, hash string, pick supervisor.Picked) error {
	f.calls = append(f.calls, fmt.Sprintf("fix with %s %s %s %v", kind, hash, pick.Choice, pick.Never))
	return f.refuse
}

func (f *fakeSource) KeepFixing(_ context.Context, kind, hash string, pick supervisor.Picked) error {
	f.calls = append(f.calls, fmt.Sprintf("keep fixing %s %s %v", kind, hash, pick.Never))
	return f.refuse
}

func (f *fakeSource) RemoveDownload(_ context.Context, kind, hash string, never bool) error {
	f.calls = append(f.calls, fmt.Sprintf("remove %s %s %v", kind, hash, never))
	return f.refuse
}

// Browsers keep an asset for a while, so its address has to change with it.
func TestAsksForThisReleasesAssets(t *testing.T) {
	_, page, _ := send(t, &fakeSource{}, get("/logs"))
	found := regexp.MustCompile(`(?:href|src)="(/assets/[^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(found) < 4 {
		t.Fatalf("found only %v", found)
	}
	for _, f := range found {
		if !strings.HasSuffix(f[1], "?v="+assetsVersion) {
			t.Errorf("%s has no version", f[1])
		}
		if res, _, _ := send(t, &fakeSource{}, get(f[1])); res.Code != http.StatusOK {
			t.Errorf("%s is a %d", f[1], res.Code)
		}
	}
}

func TestShowsThePosterFromPlex(t *testing.T) {
	for key, want := range map[string]string{"5": "image/png", "6": "image/gif"} {
		if res, _, _ := send(t, &fakeSource{}, get("/plex/poster/"+key)); res.Code != http.StatusOK || res.Header().Get("Content-Type") != want {
			t.Errorf("%s is a %d, %s", key, res.Code, res.Header().Get("Content-Type"))
		}
	}
	f := &fakeSource{keptOnes: []supervisor.KeptTitle{{Kind: "movie", Title: "Home Film", State: supervisor.Ready, OnlyPlex: true, Key: "5"}}}
	if _, body, _ := send(t, f, get("/titles?view=library")); !strings.Contains(body, `<img src="/plex/poster/5"`) {
		t.Error("the page doesn't ask for it")
	}
}
