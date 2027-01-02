package web

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func aFix() supervisor.Fix {
	return supervisor.Fix{
		Waiting: supervisor.Waiting{Kind: "series", Hash: "AB", Name: "some.pack", Refused: true, Reasons: []string{"Episode 1x01 was <i>unexpected</i>."}},
		ID:      4, Title: "Harbour Lights", CanReplace: true,
		Files: []supervisor.FixFile{
			{ID: "f1", Name: "One <b>01.mkv", Size: 1.2e9, For: []int{21}}, {ID: "f2", Name: "One 02-03.mkv", For: []int{22, 23}}, {ID: "f3", Name: "Extra.mkv"},
		},
		Choices: []arr.Episode{
			{ID: 21, Season: 2, Number: 1, Title: "Fog"}, {ID: 22, Season: 2, Number: 2, HasFile: true}, {ID: 23, Season: 2, Number: 3}, {ID: 1, Season: 0, Number: 5},
		},
	}
}

func TestFixPage(t *testing.T) {
	f := &fakeSource{fix: aFix()}
	res, body, _ := send(t, f, get("/fix/series/AB"))
	if res.Code != http.StatusOK {
		t.Fatalf("status %d", res.Code)
	}
	has(t, body, true, "<h1>Fix Harbour Lights</h1>", `href="/title/series/4"`, "Episode 1x01 was &lt;i&gt;unexpected", "One &lt;b&gt;01.mkv", "1.2 GB",
		`<option value="21" selected>S02 E01: Fog</option>`, "S02 E02 (you have it)", "Special 5", `<option value="22,23" selected>Season 2, episodes 2 and 3</option>`,
		"2 matched</summary>", "Which episode is this?", "Replaces what you have of Season 2, episode 2", `data-asks="Fix Harbour Lights?"`, `data-from="/fix/series/AB/copies"`, "Never use this copy again")
	has(t, body, false, "Which title is it?", "name=\"never\" value=\"yes\" checked", " checked")

	change := func(edit func(*supervisor.Fix)) string {
		f.fix = aFix()
		edit(&f.fix)
		_, body, _ := send(t, f, get("/fix/series/AB"))
		return body
	}
	unknown := change(func(x *supervisor.Fix) {
		x.ID, x.Title, x.CanReplace, x.Files, x.Titles = 0, "", false, nil, []supervisor.Page{{Kind: "series", ID: 9, Title: "Tidewater"}}
	})
	has(t, unknown, true, "<h1>Fix a download</h1>", "Which title is it?", `<option value="9">Tidewater</option>`, `action="/fix/remove"`)
	has(t, unknown, false, "Match the files", "Swap it")
	chosen := change(func(x *supervisor.Fix) {
		x.ID, x.Title, x.Chosen, x.CanReplace, x.Titles = 9, "Tidewater", true, false, []supervisor.Page{{Kind: "series", ID: 9, Title: "Tidewater"}}
	})
	has(t, chosen, true, `<option value="9" selected>Tidewater</option>`, "Match the files", `name="id" value="9"`, `name="id" value="0"`)
	has(t, change(func(x *supervisor.Fix) { x.Files = x.Files[:1] }), false, "Replaces what you have")
	has(t, change(func(x *supervisor.Fix) { x.Files, x.FilesErr = nil, errors.New("no") }), true, "couldn&#39;t read the files")
	has(t, change(func(x *supervisor.Fix) { x.Files = nil }), true, "no video in it")
	working := change(func(x *supervisor.Fix) { x.Working = true })
	has(t, working, true, "is adding the files")
	has(t, working, false, `action="/fix/`)
	has(t, change(func(x *supervisor.Fix) { x.Refused = false }), true, "nothing to fix")
	has(t, change(func(x *supervisor.Fix) { x.Failed = "Sonarr didn't take 1 of the 2 files." }), true, "take 1 of the 2 files")
	film := change(func(x *supervisor.Fix) {
		x.Kind, x.Choices, x.Files = "movie", nil, []supervisor.FixFile{{ID: "a", Name: "film.mkv", For: []int{0}}, {ID: "b", Name: "extra.mkv"}}
	})
	if n := strings.Count(film, `<option value="0" selected>This is the film`); n != 1 {
		t.Errorf("%d files are the film", n)
	}

	f.err = supervisor.ErrNoDownload
	if res, body, _ := send(t, f, get("/fix/series/AB")); res.Code != http.StatusNotFound || !strings.Contains(body, "isn&#39;t waiting any more") {
		t.Errorf("a download that is gone: status %d", res.Code)
	}
}

func TestFixButtons(t *testing.T) {
	base := url.Values{"kind": {"series"}, "hash": {"A/B"}, "id": {"4"}}
	with := func(more url.Values) url.Values {
		out := url.Values{}
		for _, in := range []url.Values{base, more} {
			for k, v := range in {
				out[k] = v
			}
		}
		return out
	}
	for name, c := range map[string]struct {
		path, call, to string
		form           url.Values
	}{
		"match":        {"/fix/match", "match series A/B 4 map[f1:[21] f2:[22 23]]", "/title/series/4?done=match", url.Values{"file-f1": {"21"}, "file-f2": {"22,23"}, "file-f3": {""}}},
		"copy":         {"/fix/copy", "fix with series A/B x1 false", "/title/series/4?done=copy", url.Values{"choice": {"x1"}}},
		"never":        {"/fix/copy", "fix with series A/B x1 true", "/title/series/4?done=copy", url.Values{"choice": {"x1"}, "never": {"yes"}}},
		"keep looking": {"/fix/looking", "keep fixing series A/B false", "/title/series/4?done=looking", nil},
		"remove":       {"/fix/remove", "remove series A/B false", "/title/series/4?done=remove", nil},
		"block":        {"/fix/remove", "remove series A/B true", "/titles?done=remove", url.Values{"id": {"0"}, "never": {"yes"}}},
	} {
		f := &fakeSource{}
		res, _, _ := send(t, f, form(c.path, with(c.form)))
		if to := res.Header().Get("Location"); to != c.to || !slices.Contains(f.calls, c.call) {
			t.Errorf("%s: went to %q after %q", name, to, f.calls)
		}
	}
	for _, r := range []*http.Request{form("/fix/nonsense", base), form("/fix/match", with(url.Values{"file-f1": {"x"}})), form("/fix/remove", with(url.Values{"id": {"x"}}))} {
		f := &fakeSource{}
		if res, _, _ := send(t, f, r); res.Code != http.StatusBadRequest || len(f.calls) > 0 {
			t.Errorf("%s: status %d, calls %q", r.URL, res.Code, f.calls)
		}
	}
	for err, want := range map[error]int{
		supervisor.ErrNoDownload: 404, supervisor.ErrFixing: 409, supervisor.ErrNoFiles: 409, supervisor.ErrTwice: 409, supervisor.ErrNotLive: 409,
		supervisor.ErrOldChoice: 409, supervisor.ErrSwapping: 409, errors.New("down"): 502,
	} {
		if res, body, _ := send(t, &fakeSource{refuse: err}, form("/fix/match", with(url.Values{"file-f1": {"21"}}))); res.Code != want || !strings.Contains(body, `id="failed"`) {
			t.Errorf("%v: status %d", err, res.Code)
		}
	}
}

func TestOfferFix(t *testing.T) {
	f := &fakeSource{offered: aFilm()}
	_, body, _ := send(t, f, get("/fix/movie/AB/copies"))
	has(t, body, true, `action="/fix/copy"`, `name="hash" value="AB"`, ">Swap it</button>", "Never use this copy again", "This download stays until you do")
	has(t, body, false, `action="/swap"`, `name="never" value="yes" checked`)
	f.offered.Choices, f.offered.TurnedDown = nil, nil
	_, body, _ = send(t, f, get("/fix/movie/AB/copies"))
	has(t, body, true, `formaction="/fix/looking"`, "The download stays until one turns up")
	f.err = supervisor.ErrNoDownload
	_, body, _ = send(t, f, get("/fix/movie/AB/copies"))
	has(t, body, true, "isn&#39;t waiting any more")
}

func TestKeptPage(t *testing.T) {
	soon := time.Now().AddDate(0, 0, 5)
	d := supervisor.Details{Kept: true, Size: 41.2e9, TitleStatus: supervisor.TitleStatus{
		Kind: "series", ID: 4, Title: "Harbour Lights", State: supervisor.Stuck, Upcoming: &supervisor.Upcoming{At: soon, Season: 2, Episode: 4},
		Seasons: []supervisor.Season{{Number: 1, Episodes: episodes(supervisor.Ready, supervisor.Ready, supervisor.Skipped)}, {Number: 2, Episodes: episodes(supervisor.Stuck, supervisor.Coming, supervisor.Looking, supervisor.Unaired)}},
	}, Waiting: []supervisor.Waiting{
		{Kind: "series", Hash: "AB", Name: "some.pack", Refused: true, Episodes: []arr.Episode{{ID: 21, Season: 2, Number: 1}}},
		{Kind: "series", Hash: "CD", Name: "other.pack", Known: true, Percent: 40, Episodes: []arr.Episode{{ID: 22, Season: 2, Number: 2}}},
		{Kind: "series", Hash: "GH", Name: "fourth.pack", Known: true, Percent: 12, Queued: true},
		{Kind: "series", Hash: "EF", Name: "third.pack", Refused: true, Working: true},
	}}
	f := &fakeSource{kept: &d, err: supervisor.ErrUnknownTitle}
	_, body, _ := send(t, f, get("/title/series/4"))
	has(t, body, true, "<small>2 of 6</small>", "<b>Needs fixing</b>", `<li class="stuck"`, `<li class="skipped"`, "Not being fetched",
		`href="/fix/series/AB"`, "Season 2, episode 2", "On its way, 40%", "Waiting at 12%", "Stop downloading Harbour Lights?", `name="hash" value="CD"`, "Adding the files as you matched them", "41 GB",
		`id="swap"`, `>Swap it</button>`, `data-opens="swap" data-from="/fix/series/CD/copies"`, "data-select>", `data-opens="episode" data-episode="0"`, ` data-swaps `)
	has(t, body, false, `action="/search"`, `action="/again"`, `/fix/series/AB/copies`, `/fix/series/EF/copies`, `data-opens="start-from"`, `action="/start"`, `name="hash" value="AB"`, `name="hash" value="EF"`)
}

func TestKeptPageGetsWhatIsMissing(t *testing.T) {
	film := supervisor.Details{Kept: true, Missing: 1, TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 4, Title: "Quiet Harbour", State: supervisor.Looking}}
	f := &fakeSource{kept: &film, err: supervisor.ErrUnknownTitle}
	_, body, _ := send(t, f, get("/title/movie/4"))
	has(t, body, true, `action="/again"`, "</svg>Search</button>", "Search for Quiet Harbour?")
	has(t, body, true, `data-from="/pick/movie/4" data-title="Pick a copy of Quiet Harbour?"`, "Pick it")
	has(t, body, false, "Swap it")
	film.State, film.Missing = supervisor.Ready, 0
	_, body, _ = send(t, f, get("/title/movie/4"))
	has(t, body, true, `data-opens="swap"`, `id="swap"`, `data-from="/swap/movie/4"`)
	has(t, body, false, `action="/again"`)
	show := supervisor.Details{Kept: true, Missing: 2, TitleStatus: supervisor.TitleStatus{
		Kind: "series", ID: 4, Title: "Harbour Lights", State: supervisor.Ready, Seasons: []supervisor.Season{{Number: 1, Episodes: episodes(supervisor.Ready, supervisor.Deleted, supervisor.Deleted)}},
	}}
	f.kept = &show
	_, body, _ = send(t, f, get("/title/series/4"))
	has(t, body, true, `action="/again"`, "Downloads every missing episode", "Get all of Harbour Lights?", `>Swap it</button>`)
	show.Swap = &supervisor.SwapState{Rows: []supervisor.SwapRow{{Going: true}}}
	_, body, _ = send(t, f, get("/title/series/4"))
	has(t, body, false, `id="swap"`, `data-opens="swap"`, `action="/again"`)
}

// Every button that does something asks first, but for Undo.
func TestEveryActionAsks(t *testing.T) {
	st := supervisor.Status{Titles: []supervisor.TitleStatus{
		{Kind: "movie", ID: 1, Title: "Lost Film", State: supervisor.Looking, Reason: "nothing usable", Since: time.Now().AddDate(0, 0, -30)}, {Kind: "movie", ID: 2, Title: "Gone Film", State: supervisor.Deleted},
	}}
	film := supervisor.Details{TitleStatus: st.Titles[0], Swap: &supervisor.SwapState{Looking: true}}
	f := &fakeSource{status: st, details: film, fix: aFix(), forYou: &supervisor.ForYou{}, suggestion: aSuggestion("series")}
	forms := regexp.MustCompile(`(?s)<form method="post" action="([^"]+)".*?</form>`)
	buttons := regexp.MustCompile(`<button [^>]*>`)
	checked := map[string]int{}
	for _, path := range []string{"/", "/titles", "/title/movie/1", "/title/movie/2", "/fix/series/AB", "/for-you/series/abc"} {
		f.details = film
		if path == "/title/movie/2" {
			f.details = supervisor.Details{TitleStatus: st.Titles[1]}
		}
		_, body, _ := send(t, f, get(path))
		// What is inside a dialog is the answer to one.
		body = regexp.MustCompile(`(?s)<dialog.*?</dialog>`).ReplaceAllString(body, "")
		for _, m := range forms.FindAllStringSubmatch(body, -1) {
			if m[1] == "/logout" {
				continue
			}
			for _, b := range buttons.FindAllString(m[0], -1) {
				checked[m[1]]++
				if !strings.Contains(b, `data-asks="`) || !strings.Contains(b, `data-tells="`) {
					t.Errorf("%s: %s doesn't ask", path, b)
				}
			}
		}
	}
	for _, action := range []string{"/search", "/again", "/swap/stop", "/fix/match", "/for-you"} {
		if checked[action] == 0 {
			t.Errorf("%s wasn't on any page", action)
		}
	}
}
