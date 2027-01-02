package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/lang"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestTheBookmark(t *testing.T) {
	show := supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Ready, Listing: supervisor.OnList}
	film := show
	film.Kind = "movie"
	bare := film
	bare.State = supervisor.Looking
	for name, c := range map[string]struct {
		title   supervisor.TitleStatus
		kept    bool
		follow  config.Follow
		off, on string // what it tells
	}{
		"followed show":  {show, true, config.FollowOn, "New episodes stop. Your files stay.", "Gets its missing and new episodes. Your copy stays."},
		"followed film":  {film, true, config.FollowOn, "Better copies stop. Your files stay.", "Gets better copies as they come. Your copy stays."},
		"preview":        {show, true, config.FollowPreview, "Only your Plex watchlist changes. Your files stay.", "Only your Plex watchlist changes. Following is still a preview."},
		"not followed":   {show, true, config.FollowOff, "Only your Plex watchlist changes. Your files stay.", "Only your Plex watchlist changes."},
		"stream":         {show, false, config.FollowOn, "New episodes stop. Your files stay, and Remove deletes them.", "Gets its new episodes again."},
		"streamed film":  {film, false, config.FollowOn, "Your file stays, and Remove deletes it.", "It stays as it is."},
		"without a file": {bare, true, config.FollowOn, "It isn't looked for any more, and leaves Radarr.", "Only your Plex watchlist changes."},
	} {
		b := newBookmark(c.title, c.kept, c.follow, "")
		if !b.On || b.Asks != "Take Low Tide off your watchlist?" || b.Tells != c.off || b.Yes != "Take off" {
			t.Errorf("%s, on it: %+v", name, b)
		}
		c.title.Listing = supervisor.OffList
		b = newBookmark(c.title, c.kept, c.follow, "")
		if b.On || b.Asks != "Add Low Tide to your watchlist?" || b.Tells != c.on || b.Yes != "Add it" {
			t.Errorf("%s, off it: %+v", name, b)
		}
	}
	show.Listing = ""
	if newBookmark(show, true, config.FollowOn, "") != nil {
		t.Error("offers it before it's known")
	}
}

func TestCardsHaveTheBookmarkAndWarnings(t *testing.T) {
	english := []supervisor.Speaks{{Season: 1, Lacks: []supervisor.Lacking{{Language: lang.Language{Name: "English"}}}}}
	f := &fakeSource{
		status: supervisor.Status{Titles: []supervisor.TitleStatus{{Kind: "movie", ID: 2, Title: "Far Shore", State: supervisor.Ready, Listing: supervisor.OnList}}},
		keptOnes: []supervisor.KeptTitle{
			{Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Ready, Files: 3, Listing: supervisor.OffList, Lacks: english},
			{Kind: "movie", Title: "Northbound", OnlyPlex: true, Key: "9"},
		},
	}
	_, body, _ := send(t, f, get("/titles?in=downloads"))
	wants(t, "the grid", body, `action="/watchlist/on"`, `aria-label="Watchlist: Low Tide" title="Not on your watchlist"`, `name="filter" value="in=downloads"`, `<span class="corner warn" title="No English`)
	if n := strings.Count(body, `class="mark"`); n != 1 {
		t.Errorf("%d bookmarks", n)
	}
	_, body, _ = send(t, f, get("/titles"))
	wants(t, "the shelves", body, `action="/watchlist/off"`, `aria-pressed="true" aria-label="Watchlist: Far Shore"`)
	_, body, _ = send(t, f, get("/titles?show=warning"))
	if !strings.Contains(body, `href="/title/series/4"`) || strings.Contains(body, `href="/title/movie/2"`) || !strings.Contains(body, "Has a warning") {
		t.Error("the filter doesn't pick those with a warning")
	}
}

func TestPressesTheBookmark(t *testing.T) {
	for name, c := range map[string]struct {
		path string
		in   url.Values
		gone bool
		err  error
		code int
		to   string // or what the page says
		call string
	}{
		"on, from a card": {"/watchlist/on", url.Values{"from": {"titles"}, "filter": {"genre=Drama&page=2"}}, false, nil, 303, "/titles?done=listed&genre=Drama&page=2", "list series 4"},
		"off, its page":   {"/watchlist/off", url.Values{"from": {"title"}}, false, nil, 303, "/title/series/4?done=unlisted", "unlist series 4"},
		"off, and gone":   {"/watchlist/off", url.Values{"from": {"title"}}, true, nil, 303, "/titles?done=erase", "unlist series 4"},
		"gone, a card":    {"/watchlist/off", url.Values{"from": {"titles"}, "filter": {"genre=Drama"}}, true, nil, 303, "/titles?done=erase&genre=Drama", "unlist series 4"},
		"Plex is down":    {"/watchlist/off", url.Values{}, false, supervisor.ErrNoPlex, 502, "Your files are untouched", "unlist series 4"},
		"not in Plex":     {"/watchlist/on", url.Values{}, false, supervisor.ErrNotOnPlex, 409, "Plex doesn&#39;t know this title", "list series 4"},
		"dry run":         {"/watchlist/on", url.Values{}, false, supervisor.ErrDryRun, 409, "Nothing was changed.", "list series 4"},
	} {
		c.in.Set("kind", "series")
		c.in.Set("id", "4")
		f := &fakeSource{refuse: c.err, gone: c.gone}
		res, body, _ := send(t, f, form(c.path, c.in))
		if res.Code != c.code || strings.Join(f.calls, "; ") != c.call || c.code == http.StatusSeeOther && res.Header().Get("Location") != c.to || c.code != http.StatusSeeOther && !strings.Contains(body, c.to) {
			t.Errorf("%s: got %d to %q, calls %v: %s", name, res.Code, res.Header().Get("Location"), f.calls, body)
		}
	}
}

func TestAWarningTakesThePlaceOfWatched(t *testing.T) {
	lacks := []supervisor.Speaks{{Season: 1, Lacks: []supervisor.Lacking{{Language: lang.Language{Name: "English"}}}}}
	f := &fakeSource{status: supervisor.Status{Titles: []supervisor.TitleStatus{{
		Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Ready, Lacks: lacks,
		Seasons: []supervisor.Season{{Number: 1, Episodes: []supervisor.Episode{{ID: 11, Number: 1, State: supervisor.Ready, Seen: true}}}},
	}}}}
	_, body, _ := send(t, f, get("/titles?in=streaming"))
	wants(t, "its card", body, `<span class="corner warn" title="No English`)
	if strings.Contains(body, "corner stage") {
		t.Error("shows both")
	}
	f.status.Titles[0].Lacks = nil
	_, body, _ = send(t, f, get("/titles?in=streaming"))
	wants(t, "without a warning", body, `<span class="corner stage ok on" title="Watched"`)
}

// One that was let go isn't to be watched next, and nothing of it can be looked for.
func TestATitleThatWasLetGo(t *testing.T) {
	show := supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Ready, Listing: supervisor.OffList, LetGo: true}
	if got := placeOf(show, time.Time{}, time.Now()); got.Shelf != onRest {
		t.Errorf("it's on %q", got.Shelf)
	}
	show.LetGo = false
	if got := placeOf(show, time.Time{}, time.Now()); got.Shelf == onRest {
		t.Error("so is one that wasn't")
	}
}
