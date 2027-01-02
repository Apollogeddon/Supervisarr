package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// held is two episodes of each of these seasons, all from one torrent unless each has its own.
func held(each bool, seasons ...int) (out []supervisor.Held) {
	for _, n := range seasons {
		from := "pack"
		if each {
			from = fmt.Sprint("season ", n)
		}
		for e := 1; e <= 2; e++ {
			out = append(out, supervisor.Held{ID: 100*n + e, Season: n, Number: e, Quality: "WEBDL-1080p", Size: 1_400_000_000, From: from})
		}
	}
	return out
}

func copyOf(id, title, quality, group string, gigabytes float64, seeders int, replaces ...supervisor.Held) supervisor.Copy {
	r := arr.Release{Title: title, Group: group, Seeders: seeders, Size: int64(gigabytes * 1e9), FullSeason: len(replaces) > 1, Languages: json.RawMessage(`[{"name":"English"}]`)}
	r.Quality.Quality.Name = quality
	c := supervisor.Copy{Release: r, ID: id, Replaces: replaces}
	for _, h := range replaces {
		c.Episodes = append(c.Episodes, struct {
			ID int `json:"id"`
		}{h.ID})
		c.Has = append(c.Has, arr.Episode{ID: h.ID, Season: h.Season, Number: h.Number})
	}
	return c
}

func one(c supervisor.Copy, against ...string) supervisor.Choice {
	return supervisor.Choice{ID: c.ID, Parts: []supervisor.Copy{c}, Against: against}
}

func aFilm() supervisor.Offered {
	return supervisor.Offered{
		TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "The Paper Moon"}, Of: 1, Done: 1,
		Current: supervisor.Held{Quality: "WEBDL-1080p", Size: 5_200_000_000},
		Beats:   true, Choices: []supervisor.Choice{
			one(copyOf("r-1", "The Paper Moon 1080p BluRay x265 10bit DTS 5.1 Tigole", "Bluray-1080p", "Tigole", 6.1, 142)),
			one(copyOf("r-2", "The Paper Moon 1080p AMZN WEB-DL DDP5.1 H.264-FLUX", "WEBDL-1080p", "FLUX", 7.9, 211)),
		},
		TurnedDown: []supervisor.Choice{
			one(copyOf("r-3", "The Paper Moon FRENCH 1080p BluRay x264", "Bluray-1080p", "", 5.6, 38), "Custom Formats Dubbed have score -10000 below Movie's profile minimum 0"),
			one(copyOf("r-4", "The Paper Moon 2160p WEB-DL DDP5.1 HDR H.265-HONE", "WEBDL-2160p", "HONE", 18.4, 97), "WEBDL-2160p is not wanted in profile"),
		},
	}
}

// eachOf is a pack for each season.
func eachOf(have []supervisor.Held) supervisor.Choice {
	c := supervisor.Choice{ID: "seasons", Others: map[int][]supervisor.Copy{}}
	groups := []string{"Tigole", "Tigole", "Silence", "Silence", "afm72", "NTb"}
	for i := 0; i < len(have); i += 2 {
		n, quality := have[i].Season, "Bluray-1080p"
		if n == 6 {
			quality = "WEBDL-1080p"
		}
		best := copyOf(fmt.Sprint("r-s", n), fmt.Sprintf("The Long Road S%02d 1080p", n), quality, groups[(n-1)%6], 5.2+float64(n)/10, 90-10*n, have[i:i+2]...)
		c.Parts = append(c.Parts, best)
		c.Others[n] = []supervisor.Copy{best}
		if n < 4 {
			c.Others[n] = append(c.Others[n], copyOf(fmt.Sprint("r-o", n), fmt.Sprintf("The Long Road S%02d 1080p", n), "WEBDL-1080p", "NTb", 7, 20, have[i:i+2]...))
		}
	}
	return c
}

func aShow(each bool) supervisor.Offered {
	have := held(each, 1, 2, 3, 4, 5, 6)
	o := supervisor.Offered{
		TitleStatus: supervisor.TitleStatus{Kind: "series", ID: 4, Title: "The Long Road"}, Of: 6, Done: 6, Current: have[0], Have: have, About: have,
		Beats: true, Ours: map[string]bool{"pack": true}, Scope: supervisor.ScopeShow,
	}
	for n := 1; n <= 6; n++ {
		o.Ours[fmt.Sprint("season ", n)] = true
	}
	all := one(copyOf("r-all", "The Long Road S01-S06 1080p BluRay x265 5.1 Silence", "Bluray-1080p", "Silence", 31, 118, have...))
	o.Choices = []supervisor.Choice{all, eachOf(have)}
	if !each {
		o.Choices = []supervisor.Choice{eachOf(have), all}
	}
	o.TurnedDown = []supervisor.Choice{one(copyOf("r-old", "The Long Road Complete 720p BluRay x264", "Bluray-720p", "", 18, 52, have...), "Bluray-720p is not wanted in profile")}
	return o
}

func wants(t *testing.T, name, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("%s: no %q", name, w)
		}
	}
}

func TestOffersCopiesForSomeSeasons(t *testing.T) {
	f := &fakeSource{}
	some := aShow(true)
	some.Scope = supervisor.ScopeSeasons([]int{1, 2})
	some.About = slices.DeleteFunc(slices.Clone(some.Have), func(h supervisor.Held) bool { return h.Season > 2 })
	f.offered = some
	_, two, _ := send(t, f, get("/swap/series/4?scope=seasons/1,2"))
	wants(t, "two seasons", two, `name="scope" value="seasons/1,2" checked><span>Seasons 1 and 2</span>`)
	some.About = some.Have
	f.offered = some
	_, all, _ := send(t, f, get("/swap/series/4?scope=seasons/1,2,3,4,5,6"))
	wants(t, "every season", all, `name="scope" value="show" checked`)
}

func TestOffersCopies(t *testing.T) {
	f := &fakeSource{offered: aFilm()}
	_, film, _ := send(t, f, get("/swap/movie/2"))
	wants(t, "film", film,
		`<p>Pick a copy. Yours (1080p web copy, 5.2 GB) stays until the new one is ready.</p>`,
		`value="r-1" data-does="" data-says="" checked required><span><b>1080p Blu-ray</b><span class="best">Best match</span></span><span class="size">6.1 GB</span><small class="marks"><span class="same">`, "<span>Tigole, English, 5.1 sound</span>", `142<span class="sr-only"> people share it</span>`, `Source<span class="sr-only"> better</span>`,
		"<h3>Your rules turn these down</h3>", `<small class="why">Marked down by your profile: Dubbed</small>`, "Not one of the qualities you use",
		`<input type="checkbox" name="never" value="yes">`, "Swap it",
	)
	if strings.Contains(film, "data-scopes") || strings.Contains(film, "formaction") {
		t.Error("a film has more to choose than it should")
	}

	f.offered = aShow(true)
	_, six, _ := send(t, f, get("/swap/series/4?scope=show&season=1&one=101"))
	wants(t, "six packs", six,
		"<b>Replaces seasons 1 to 6</b><small>Your packs are removed once their episodes have moved.</small>",
		"<b>Seasons 1 to 6, 1080p Blu-ray</b>", "31 GB", "Silence, English, 5.1 sound, 2.6 GB an episode", `118<span`,
		"<b>A pack for each season</b>", "Mostly 1080p Blu-ray", `30<span`, "The best pack for each of 6 seasons",
		`<li><span>Season 1<small class="marks"><span>1080p Blu-ray, Tigole</span>`, `<select name="season-1" aria-label="Copy for Season 1" hidden><option value="r-s1"`, `name="scope" value="show" checked`,
	)
	if strings.Contains(six, `name="season-4"`) {
		t.Error("offers another pack for a season that has no other")
	}
	f.offered = aShow(false)
	f.offered.Scope, f.offered.UpTo = "", true
	f.offered.Choices[1].Stays = held(false, 5)
	f.offered.Choices[1].Parts[0].Replaces = held(false, 1, 2, 3, 4)
	_, only, _ := send(t, f, get("/swap/series/4?episode=101"))
	wants(t, "one pack", only,
		"From season 1, episode 1, where you&#39;re up to. Your pack is removed once the last season has moved.",
		`data-does="Replaces seasons 1 to 4" data-says="From season 1, episode 1, where you&#39;re up to. Your season 5 stays, as it&#39;s as good. Your copies stay until the new ones are ready."`,
	)

	for name, o := range map[string]supervisor.Offered{"film": aFilm(), "show": aShow(true)} {
		o.Beats = false
		f.offered = o
		_, body, _ := send(t, f, get("/swap/movie/2"))
		wants(t, "no better "+name, body, "None of these beats what you have.", `name="choice"`)
		if strings.Contains(body, "Best match") || strings.Contains(body, `data-says="" checked`) || strings.Contains(body, " checked required") {
			t.Errorf("%s: picks a copy that is no better", name)
		}
	}

	f.offered = aShow(true)
	f.offered.Searching, f.offered.Done, f.offered.Left = true, 3, 3*time.Minute
	_, looking, _ := send(t, f, get("/swap/series/4"))
	wants(t, "looking", looking, "data-looking", `value="3" max="6"`, "Searched 3 of 6 seasons, about 3 minutes left.", "You can close this meanwhile.")

	f.offered = aFilm()
	f.offered.Choices, f.offered.TurnedDown = nil, nil
	_, none, _ := send(t, f, get("/swap/movie/2"))
	wants(t, "nothing", none, "No other copy right now", `formaction="/swap/look">Search</button>`)
	f.offered.Err = errors.New("no answer")
	_, failed, _ := send(t, f, get("/swap/movie/2"))
	wants(t, "failed", failed, "The search didn&#39;t work.")
	for err, want := range map[error]string{
		supervisor.ErrNothingToSwap: "There is nothing to swap any more.", supervisor.ErrNotLive: "This title isn&#39;t live yet.", errors.New("x"): "Radarr didn&#39;t answer.",
	} {
		f.err = err
		_, body, _ := send(t, f, get("/swap/movie/2"))
		wants(t, err.Error(), body, want)
	}
	want := []string{`offer movie 2 "" 0`, `offer series 4 "show" 0`, `offer series 4 "" 101`}
	if !slices.Equal(f.calls[:3], want) {
		t.Errorf("asked %v", f.calls[:3])
	}
	if res, _, _ := send(t, f, get("/swap/movie/x")); res.Code != http.StatusBadRequest {
		t.Errorf("status %d", res.Code)
	}
}

func TestSwap(t *testing.T) {
	f := &fakeSource{}
	for _, c := range []struct {
		path, form, call, done string
	}{
		{"/swap", "kind=movie&id=2&from=title&scope=&episode=0&choice=r-1", `swap movie 2 {Scope: Episode:0 Choice:r-1 Seasons:map[] Never:false}`, "/title/movie/2?done=swap"},
		{"/swap", "kind=series&id=4&from=title&scope=season/3&episode=301&choice=seasons&season-3=r-2&season-x=1&never=yes", `swap series 4 {Scope:season/3 Episode:301 Choice:seasons Seasons:map[3:r-2] Never:true}`, "/title/series/4?done=swap"},
		{"/swap/look", "kind=series&id=4&from=title&scope=show", `look series 4 {Scope:show Episode:0 Choice: Seasons:map[] Never:false}`, "/title/series/4?done=look"},
		{"/swap/stop", "kind=movie&id=2&from=title", "stop movie 2", "/title/movie/2?done=stop"},
	} {
		f.calls = nil
		values, _ := url.ParseQuery(c.form)
		res, _, _ := send(t, f, form(c.path, values))
		if res.Code != http.StatusSeeOther || res.Header().Get("Location") != c.done || !slices.Equal(f.calls, []string{c.call}) {
			t.Errorf("%s: status %d, to %s, calls %v", c.path, res.Code, res.Header().Get("Location"), f.calls)
		}
	}
	for _, err := range []error{supervisor.ErrNothingToSwap, supervisor.ErrOldChoice, supervisor.ErrNotSearched, supervisor.ErrSwapping, supervisor.ErrNotLive} {
		f.refuse = err
		if res, _, _ := send(t, f, post("/swap", "movie", "2")); res.Code != http.StatusConflict {
			t.Errorf("%v: status %d", err, res.Code)
		}
	}
}

func TestShowsASwap(t *testing.T) {
	r := copyOf("r-1", "x", "Bluray-1080p", "Tigole", 6, 100).Release
	row := func(season, number int, state string, known bool, percent int) supervisor.SwapRow {
		return supervisor.SwapRow{Held: supervisor.Held{ID: 100*season + number, Season: season, Number: number}, State: state, Known: known, Percent: percent, Had: true}
	}
	f := &fakeSource{details: supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "F", State: supervisor.Ready}}}
	film := func(s supervisor.SwapState) string {
		s.Release = r
		f.details.Swap = &s
		_, body, _ := send(t, f, get("/title/movie/2"))
		return body
	}
	body := film(supervisor.SwapState{Rows: []supervisor.SwapRow{row(0, 0, "", true, 62)}})
	wants(t, "film", body, "1080p Blu-ray on its way, 62%", `value="62"`, `action="/swap/stop"`, "Stop it")
	if strings.Contains(body, `data-opens="swap"`) {
		t.Error("offers a second swap")
	}
	held := row(0, 0, "", true, 12)
	held.Queued = true
	wants(t, "waiting film", film(supervisor.SwapState{Rows: []supervisor.SwapRow{held}}), "1080p Blu-ray waiting at 12%", `value="12"`)
	failed := row(0, 0, store.Kept, false, 0)
	failed.Why = "it had the wrong files"
	wants(t, "failed film", film(supervisor.SwapState{Over: true, Rows: []supervisor.SwapRow{failed}}),
		"The swap didn&#39;t work, as it had the wrong files. You still have yours.", "Hide it", `data-opens="swap"`)
	wants(t, "looking", film(supervisor.SwapState{Looking: true, Next: time.Now().Add(5 * time.Hour)}), "Looking for another copy, again in 5 hours", "Stop looking for ")
	wants(t, "stopping", film(supervisor.SwapState{Stopping: true, Rows: []supervisor.SwapRow{row(0, 0, "", false, 0)}}), "Stopping the swap")

	f.details = supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "series", ID: 4, Title: "S", State: supervisor.Ready, CanStart: true}}
	s := &supervisor.SwapState{Release: r}
	for n := 1; n <= 4; n++ {
		f.details.Seasons = append(f.details.Seasons, supervisor.Season{Number: n, Episodes: []supervisor.Episode{{ID: 100*n + 1, Number: 1, State: supervisor.Ready}, {ID: 100*n + 2, Number: 2, State: supervisor.Ready}}})
		for e := 1; e <= 2; e++ {
			state, known := store.Moved, false
			if n == 3 {
				state, known = "", true
			} else if n == 4 && e == 2 {
				state = store.Kept
			}
			s.Rows = append(s.Rows, row(n, e, state, known, 62))
		}
	}
	s.Rows = slices.Delete(s.Rows, 6, 7)
	f.details.Swap = s
	_, show, _ := send(t, f, get("/title/series/4"))
	wants(t, "show", show,
		`<li><span>Seasons 1 and 2</span><span class="status tone-ok">Swapped</span></li>`, `<li><span>Season 3</span><span class="status tone-data">On its way, 62%</span></li>`,
		`<li><span>Season 4, episode 2</span><span class="status tone-warn">Didn&#39;t work, you still have yours</span></li>`, "Stop it",
	)
	for i := range s.Rows {
		s.Rows[i].Queued = true
	}
	_, show, _ = send(t, f, get("/title/series/4"))
	wants(t, "waiting show", show, `<li><span>Season 3</span><span class="status tone-wait">Waiting at 62%</span></li>`, `<span class="status tone-ok">Swapped</span>`)
	f.details.Swap = nil
	_, plain, _ := send(t, f, get("/title/series/4"))
	wants(t, "no swap", plain, `id="swap" aria-labelledby="swap-title" data-from="/swap/series/4"`, `data-episode="101" data-name="Episode 1" data-about="S01 E01" data-starts data-swaps`, "Swap it")
	f.details.NotLive = true
	if _, body, _ = send(t, f, get("/title/series/4")); strings.Contains(body, `data-opens="swap"`) {
		t.Error("offers a swap of a title that isn't live")
	}
}

func aPick() supervisor.Offered {
	have := []supervisor.Held{{ID: 301, Season: 3, Number: 1, Download: true}, {ID: 302, Season: 3, Number: 2, Download: true}}
	low := "SDTV v1 is not wanted in profile"
	good := one(copyOf("r-1", "Harbour Lights S03E01 1080p WEB-DL DDP5.1 H.264-NTb", "WEBDL-1080p", "NTb", 1.8, 64, have[0]))
	good.Missing = have[1:]
	odd := one(copyOf("r-3", "Harbour Lights S01-S03 Complete", "Unknown", "", 38, 41, have...), "Unknown v1 is not wanted in profile")
	each := supervisor.Choice{ID: "episodes", Against: []string{low}, Others: map[int][]supervisor.Copy{}}
	for i, h := range have {
		quality := []string{"WEBDL-1080p", "SDTV"}[i]
		each.Parts = append(each.Parts, copyOf(fmt.Sprint("r-e", i), fmt.Sprintf("Harbour Lights S03E0%d", i+1), quality, "NTb", 1.8, 64, h))
	}
	each.Others[301] = []supervisor.Copy{each.Parts[0], copyOf("r-o", "Harbour Lights S03E01 720p", "WEBDL-720p", "FLUX", 0.9, 12, have[0])}
	return supervisor.Offered{
		TitleStatus: supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Harbour Lights"}, Fresh: true, Of: 3, Done: 3, Beats: true, Current: have[0], Have: have, About: have,
		Scope: supervisor.ScopeShow, Choices: []supervisor.Choice{good}, TurnedDown: []supervisor.Choice{each, odd},
	}
}

func TestPicksForWhatATitleWaitsFor(t *testing.T) {
	f := &fakeSource{offered: aPick()}
	_, body, _ := send(t, f, get("/pick/series/4?episode=301"))
	wants(t, "a show", body, `data-title="Pick a copy of Harbour Lights?"`, `action="/pick"`, "<b>Gets season 3, episode 1</b>", "This doesn&#39;t have season 3, episode 2.", "Season 3, unknown quality", "Not one of the qualities you use",
		"Separate episodes", `<select name="season-301"`, "Everything it waits for", "What should it get?", `<button class="btn btn-primary">Pick it</button>`)
	for _, not := range []string{"Swap it", "Never use this copy", "What your rules suggest", "/swap", "stays"} {
		if strings.Contains(body, not) {
			t.Errorf("says %q", not)
		}
	}
	if !slices.Contains(f.calls, `offer pick series 4 "" 301`) {
		t.Errorf("called %v", f.calls)
	}
	in := url.Values{"kind": {"series"}, "id": {"4"}, "from": {"title"}, "scope": {"show"}, "episode": {"0"}, "choice": {"episodes"}, "season-301": {"r-o"}}
	res, _, _ := send(t, f, form("/pick", in))
	if want := `pick series 4 {Scope:show Episode:0 Choice:episodes Seasons:map[301:r-o] Never:false}`; res.Code != http.StatusSeeOther || !slices.Contains(f.calls, want) {
		t.Errorf("status %d, called %v", res.Code, f.calls)
	}
	f.refuse = supervisor.ErrNothingToSwap
	res, body, _ = send(t, f, form("/pick", in))
	if res.Code != http.StatusConflict || !strings.Contains(body, "waiting for anything any more") {
		t.Errorf("status %d: %s", res.Code, body)
	}

	f.offered = supervisor.Offered{TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Low Tide"}, Fresh: true, Of: 1, Done: 1}
	_, none, _ := send(t, f, get("/pick/movie/2"))
	wants(t, "nothing", none, "No copy right now", "The search goes on by itself.")
	f.err = supervisor.ErrNothingToSwap
	_, gone, _ := send(t, f, get("/pick/movie/2"))
	wants(t, "not waiting", gone, "waiting for anything any more")
}

func TestShowsHowAPickGoes(t *testing.T) {
	row := func(state string) supervisor.SwapRow {
		return supervisor.SwapRow{Held: supervisor.Held{ID: 101, Season: 1, Number: 1}, State: state}
	}
	d := supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Looking, Seasons: []supervisor.Season{{Number: 1, Episodes: []supervisor.Episode{{ID: 101, Number: 1, State: supervisor.Looking}}}}}}
	f := &fakeSource{details: d}
	page := func() string {
		_, body, _ := send(t, f, get("/title/series/4"))
		return body
	}
	wants(t, "waiting", page(), " data-picks ", `data-from="/pick/series/4"`, "Pick it")
	for state, want := range map[string]string{store.Moved: "Ready", store.Gone: "Not used, as you stopped it", store.Kept: "Didn&#39;t work, looking again"} {
		f.details.Swap = &supervisor.SwapState{Fresh: true, Rows: []supervisor.SwapRow{row(state)}}
		wants(t, state, page(), want, "Stop getting Low Tide?")
	}
	f.details.Swap.Over = true
	wants(t, "over", page(), "Hide this for Low Tide?", "Pick it")
	f.details = supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Far Shore", State: supervisor.Looking}, Swap: &supervisor.SwapState{Fresh: true, Over: true, Rows: []supervisor.SwapRow{row(store.Kept)}}}
	wants(t, "a film", page(), "The copy you picked didn&#39;t work. Looking again.")
	f.details.Swap = &supervisor.SwapState{Fresh: true, Stopping: true, Rows: []supervisor.SwapRow{row("")}}
	wants(t, "stopping", page(), "Stopping it")
}

func TestSaysWhatACopyIs(t *testing.T) {
	for in, want := range map[string]string{
		"Remux-2160p": "2160p Blu-ray remux", "HDTV-720p": "720p TV recording", "WEBRip-480p": "480p web copy", "DVD": "DVD", "Unknown": "",
	} {
		if got := qualityName(in); got != want {
			t.Errorf("%s is %q", in, got)
		}
	}
	for in, want := range map[string]string{
		"A 1080p DDP5.1 x": "5.1 sound", "A TrueHD Atmos 7.1": "Atmos sound", "A AAC2.0": "stereo", "A 1080p H.264": "", "A 5 1 x": "5.1 sound", "A v15.1": "",
	} {
		if got := sound(in); got != want {
			t.Errorf("%s has %q", in, got)
		}
	}
	for why, want := range map[string]string{
		"30.1 GB is larger than maximum allowed 20 GB (for 100min)": "Bigger than your settings allow", "Not enough seeders: 0. Minimum seeders: 1": "Too few people share it",
		"English is wanted, but found French": "Not in the language you use", "Something new.": "Something new",
	} {
		if got := supervisor.Plainly([]string{why}); got != want {
			t.Errorf("%s: %q", why, got)
		}
	}
	some := []supervisor.Held{{Season: 1, Number: 1}, {Season: 1, Number: 2}, {Season: 1, Number: 4}}
	if got := placeNames(some, nil); got != "season 1, episodes 1, 2 and 4" {
		t.Error(got)
	}
}

func TestLogsHaveSwaps(t *testing.T) {
	now := time.Now()
	f := &fakeSource{pages: []supervisor.Page{{Kind: "movie", ID: 5, Title: "Pell"}, {Kind: "series", ID: 4, Title: "Fog & Tide"}}}
	want := map[string]string{
		"replace": "Swapped %s for another copy", "not swap": "Kept your copy of %s, as the new one didn&#39;t work", "stop swap": "Stopped swapping %s",
		"lose": "Lost a copy of %s", "remove old": "Removed an old download of %s", "remove stream": "Removed the old stream of %s", "look for swap": "Started looking for another copy of %s",
		"wait to swap": "Couldn&#39;t find another copy of %s yet",
	}
	for action := range want {
		f.decisions = append(f.decisions, store.Decision{At: now, Action: action, Kind: "movie", Title: "Pell", Reason: "x"})
	}
	f.decisions = append(f.decisions, store.Decision{At: now, Action: "replace", Kind: "series", Title: "Fog & Tide S02E03", Reason: "x"})
	want["episode"] = "Swapped season 2, episode 3 of %s for another copy"
	_, body, _ := send(t, f, get("/logs?show=decisions"))
	for action, text := range want {
		link := `<a href="/title/movie/5">Pell</a>`
		if action == "episode" {
			link = `<a href="/title/series/4">Fog &amp; Tide</a>`
		}
		if text = strings.Replace(text, "%s", link, 1); !strings.Contains(body, text) {
			t.Errorf("%s: no %q", action, text)
		}
	}
}
