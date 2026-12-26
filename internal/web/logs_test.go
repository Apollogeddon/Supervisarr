package web

import (
	"errors"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/logs"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func (f *fakeSource) Lines() []logs.Line { return f.lines }

func (f *fakeSource) Redact(text string) string {
	return logs.Redact(strings.ReplaceAll(text, password, "[hidden]"))
}

func line(at time.Time, level slog.Level, text string, fields ...string) logs.Line {
	l := logs.Line{At: at, First: at, Times: 1, Level: level, Text: text}
	for i := 0; i < len(fields); i += 2 {
		l.Fields = append(l.Fields, logs.Field{Name: fields[i], Value: fields[i+1]})
	}
	return l
}

func someLogs(now time.Time) *fakeSource {
	often := line(now, slog.LevelError, "could not search", "title", "Quarry", "err", "radarr: status 500")
	often.Times, often.First = 3, now.Add(-time.Second)
	return &fakeSource{
		lines: []logs.Line{often, line(now.Add(-2*time.Second), slog.LevelWarn, "not fetching", "free_gb", "3"), line(now.Add(-4*time.Second), slog.LevelInfo, "started")},
		decisions: []store.Decision{
			{At: now.Add(-3 * time.Second), Action: "grab", Kind: "movie", Title: "Pell", Reason: "best quality: Pell.2021.1080p"},
			{At: now.Add(-50 * time.Hour), DryRun: true, Action: "grab", Title: "Old"},
			{At: now.Add(-51 * time.Hour), Action: "other", Title: "Odd"},
		},
	}
}

// inOrder reports whether a page has every text, each after the one before.
func inOrder(body string, texts ...string) bool {
	for _, text := range texts {
		_, after, ok := strings.Cut(body, text)
		if !ok {
			return false
		}
		body = after
	}
	return true
}

func TestLogs(t *testing.T) {
	now := time.Now()
	f := someLogs(now)
	_, body, _ := send(t, f, get("/logs"))
	if !inOrder(body, "Could not search", "<dt>error</dt> <dd>radarr: status 500</dd>", "3 times since", "Not fetching", "<dt>free gb</dt>", "Decision</span>",
		"Started getting Pell", "best quality: Pell.2021.1080p", "Started</p>", past(now.Add(-50*time.Hour), now), "Would get Old", "Other: Odd") {
		t.Errorf("not newest first: %s", body)
	}
	for show, want := range map[string][]string{
		"decisions": {"Pell", "Old", "Odd"}, "error": {"Could not search"}, "warning": {"Not fetching"}, "info": {"Started</p>"},
	} {
		_, body, _ := send(t, f, get("/logs?show="+show))
		if n := strings.Count(body, "<li><time"); n != len(want) || !inOrder(body, want...) {
			t.Errorf("%s: %d entries, want %q", show, n, want)
		}
		if strings.Count(body, `aria-current="true"`) != 1 {
			t.Errorf("%s: not one kind is marked", show)
		}
	}
}

func TestLogsSearch(t *testing.T) {
	now := time.Now()
	for query, want := range map[string]int{
		"find=PELL": 1, "find=1080p+getting": 1, "find=500+quarry": 1, "find=error+quarry": 1, "find=pell+quarry": 0, "find=quarry&show=info": 0, "find=+": 6, "show=odd": 6,
	} {
		if _, body, _ := send(t, someLogs(now), get("/logs?"+query)); strings.Count(body, "<li><time") != want {
			t.Errorf("%s: %d entries, want %d", query, strings.Count(body, "<li><time"), want)
		}
	}
	_, body, _ := send(t, someLogs(now), get("/logs?find=a%26b+nowhere&show=error"))
	for _, want := range []string{"Nothing under Errors has every word of “a&amp;b nowhere”", `href="/logs?find=a%26b&#43;nowhere"`, `value="a&amp;b nowhere"`, `name="show" value="error"`} {
		if !strings.Contains(body, want) && !strings.Contains(body, html.UnescapeString(want)) {
			t.Errorf("no %q in the page", want)
		}
	}
}

func TestEmptyLogs(t *testing.T) {
	for path, want := range map[string]string{"/logs": "Nothing yet", "/logs?show=decisions": "No decisions yet", "/logs?show=error": "No errors", "/logs?find=x": "Clear the search"} {
		if _, body, _ := send(t, &fakeSource{}, get(path)); !strings.Contains(body, want) {
			t.Errorf("%s: no %q", path, want)
		}
	}
}

func TestActivityMoved(t *testing.T) {
	for from, to := range map[string]string{
		"/activity": "/logs?show=decisions", "/activity?find=Pell": "/logs?find=Pell&show=decisions",
		"/activity?show=error": "/logs?show=error", "/activity?show=ready&kind=movie": "/logs?show=decisions",
	} {
		if res, _, _ := send(t, &fakeSource{}, get(from)); res.Code != http.StatusMovedPermanently || res.Header().Get("Location") != to {
			t.Errorf("%s: %d to %s", from, res.Code, res.Header().Get("Location"))
		}
	}
}

func TestLogsAreTextWithoutSecrets(t *testing.T) {
	const fake = "0f1e2d3c4b5a69788796a5b4c3d2e1f0"
	now := time.Now()
	f := &fakeSource{
		lines:     []logs.Line{line(now, slog.LevelError, "<b>text</b>", "<i>name</i>", `"><script>alert(1)</script>`)},
		decisions: []store.Decision{{At: now, Action: "swap", Title: "<u>Pell</u>", Reason: "<s>magnet:?xt=" + fake + "</s> https://a.example/?k=" + fake + " " + password}},
	}
	for _, path := range []string{"/logs", "/logs?find=" + url.QueryEscape("<u>")} {
		_, body, _ := send(t, f, get(path))
		for _, bad := range []string{"<b>", "<i>", "<u>", "<s>", "<script>", fake, password} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: %q is in the page", path, bad)
			}
		}
		if !strings.Contains(body, "&lt;u&gt;Pell") {
			t.Errorf("%s: no title", path)
		}
	}
	// Looking for a key must not say whether it's there.
	if _, body, _ := send(t, f, get("/logs?find="+fake)); strings.Contains(body, "<li><time") {
		t.Error("finds a key")
	}
}

// The log is what says why the database can't be read.
func TestLogsWithoutDecisions(t *testing.T) {
	f := &fakeSource{err: errors.New("disk is full"), lines: []logs.Line{line(time.Now(), slog.LevelError, "could not search")}}
	if res, body, _ := send(t, f, get("/logs")); res.Code != http.StatusOK || !inOrder(body, "couldn&#39;t read its decisions", "disk is full", "Could not search") && !inOrder(body, "couldn't read its decisions", "disk is full", "Could not search") {
		t.Errorf("%d %s", res.Code, body)
	}
}

// The start of a long detail is enough, and a search still looks in all of it.
func TestLongLines(t *testing.T) {
	f := &fakeSource{lines: []logs.Line{line(time.Now(), slog.LevelError, "x", "err", strings.Repeat("é", longValue)+"end")}}
	if _, body, _ := send(t, f, get("/logs?find=end")); !inOrder(body, strings.Repeat("é", longValue/2)+"…<details>", "éend</p>") {
		t.Error("not folded away")
	}
}

func TestManyLogs(t *testing.T) {
	f := &fakeSource{}
	for i := range shownEntries + 1 {
		f.lines = append(f.lines, line(time.Now().Add(-time.Duration(i)*time.Second), slog.LevelInfo, "x"))
	}
	if _, body, _ := send(t, f, get("/logs")); strings.Count(body, "<li><time") != shownEntries || !strings.Contains(body, "the newest 300 entries") {
		t.Errorf("%d entries", strings.Count(body, "<li><time"))
	}
}

func TestLogsLinkToTitles(t *testing.T) {
	now := time.Now()
	f := &fakeSource{
		decisions: []store.Decision{
			{At: now, Action: "grab", Kind: "series", Title: "Fog & Tide S02E03"},
			{At: now, Action: "undo", Kind: "movie", Title: "Pell"},
			{At: now, Action: "add movie", Kind: "movie", Title: "Gone"},
			{At: now, Action: "add movie", Kind: "movie", Title: "Twice"},
			{At: now, Action: "add movie", Title: "Pell"}, // from before a kind was kept
		},
		pages: []supervisor.Page{{Kind: "series", ID: 4, Title: "Fog & Tide"}, {Kind: "movie", ID: 5, Title: "Pell"}, {Kind: "movie", ID: 6, Title: "Twice"}, {Kind: "movie", ID: 7, Title: "Twice"}, {Kind: "series", ID: 8, Title: "Gone"}},
	}
	_, body, _ := send(t, f, get("/logs"))
	for _, want := range []string{
		`<p>Started getting season 2, episode 3 of <a href="/title/series/4">Fog &amp; Tide</a></p>`,
		`<p>Took <a href="/title/movie/5">Pell</a> off your watchlist again</p>`,
		"<p>Added Gone from your watchlist</p>", "<p>Added Twice from your watchlist</p>", "<p>Added Pell from your watchlist</p>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
}

// An open page asks every few seconds, which must not reach Radarr and Sonarr each time.
func TestRemembersPaths(t *testing.T) {
	f, p, now := &fakeSource{pages: make([]supervisor.Page, 1)}, &paths{}, time.Now()
	if len(p.get(t.Context(), f, now)) != 1 {
		t.Fatal("no pages")
	}
	f.pages = nil
	if len(p.get(t.Context(), f, now.Add(pathsAge))) != 1 || len(p.get(t.Context(), f, now.Add(pathsAge+1))) != 0 {
		t.Error("asks too soon, or not at all")
	}
}
