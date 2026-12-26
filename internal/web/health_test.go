package web

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func says(troubles []trouble) string {
	var out []string
	for _, t := range troubles {
		out = append(out, t.Title+t.Says+". "+t.Stops+" "+strings.Join(t.Details, " "))
	}
	return strings.Join(out, "\n")
}

func TestTroubles(t *testing.T) {
	now := time.Now()
	both := []string{"Radarr", "Sonarr"}
	hour := now.Add(-time.Hour)
	for name, tt := range map[string]struct {
		in   supervisor.Health
		want []string // in order
	}{
		"nothing": {supervisor.Health{
			Indexers: []supervisor.Indexer{{Name: "One", Apps: both}}, Disks: []supervisor.Disk{{Folders: []string{"/films"}, Free: 9e11, Total: 1e12}},
			Folders:  []supervisor.Folder{{App: "Radarr", Path: "/films", Settling: true}},
			Messages: []supervisor.Message{{Apps: both, Chosen: true, Error: true, Text: "No RSS"}},
			Unknown:  []supervisor.Unknown{{App: "Radarr", Checks: []string{"folders"}, Err: errors.New("x")}},
		}, nil},
		"one indexer off": {supervisor.Health{
			Indexers: []supervisor.Indexer{{Name: "One", Apps: both, Off: both, Since: hour}, {Name: "Two", Apps: both}},
		}, []string{"One of two indexers is switched off after failures. ", "One is off in Radarr and Sonarr, first seen 60 minutes ago."}},
		"all off in one app": {supervisor.Health{
			Indexers:  []supervisor.Indexer{{Name: "One", Apps: both, Off: []string{"Sonarr"}, Since: hour}},
			NoIndexer: []supervisor.NoIndexer{{App: "Sonarr"}},
		}, []string{"No indexer works in Sonarr. New episodes can't be found."}},
		"none set up": {supervisor.Health{
			NoIndexer: []supervisor.NoIndexer{{App: "Radarr", None: true}},
		}, []string{"Radarr has no indexer to search. New films can't be found. Add an indexer"}},
		"worst first": {supervisor.Health{
			Folders:   []supervisor.Folder{{App: "Radarr", Path: "/films", Missing: true, Titles: 3, Since: hour}, {App: "Sonarr", Path: "/shows", Titles: 1, Since: hour}},
			NoIndexer: []supervisor.NoIndexer{{App: "Radarr"}, {App: "Sonarr"}},
			Disks:     []supervisor.Disk{{Folders: []string{"/films", "/shows"}, Free: 4e10, Total: 1e12, Low: true}},
			Messages:  []supervisor.Message{{Apps: []string{"Radarr"}, Error: true, Text: "It broke"}, {Apps: both, Text: "It creaks."}},
			Refused:   []supervisor.Refused{{App: "Radarr", Kind: "movie", ID: 4, Title: "A Film", Name: "a.film", Reasons: []string{"Sample."}}},
		}, []string{
			"Radarr can't find the folder /films. There should be three titles in it", "The folder /shows is empty, or can't be read. There should be a title in it",
			"No indexer works in Radarr and Sonarr. New films and episodes", "Only 40 GB is free on the disk with /films and /shows.",
			"Radarr reports a problem. It broke. See System in Radarr.", "A Film finished downloading but wasn't imported.", "Radarr says: Sample.", "Radarr and Sonarr report a problem. It creaks. See",
		}},
		"several downloads": {supervisor.Health{
			Refused: []supervisor.Refused{{App: "Radarr", Name: "a.film"}, {App: "Sonarr", Name: "b.show", Reasons: []string{"1.", "2.", "3.", "4.", "5."}}},
		}, []string{"Two downloads finished but weren't imported. They can't be watched until Radarr and Sonarr import them.", "a.film, in Radarr: no reason given.", "b.show, in Sonarr: 1. 2. 3. And two other reasons."}},
	} {
		got := says(newTroubles(supervisor.Status{Health: tt.in}, now))
		if len(tt.want) == 0 && got != "" {
			t.Errorf("%s: %s", name, got)
		}
		rest := got
		for _, want := range tt.want {
			_, after, ok := strings.Cut(rest, want)
			if !ok {
				t.Errorf("%s: no %q, or not in its place, in\n%s", name, want, got)
				break
			}
			rest = after
		}
	}
}

func TestOverviewHealth(t *testing.T) {
	now := time.Now()
	connected := []supervisor.Connection{{Name: "Radarr", Version: "7"}}
	page := func(st supervisor.Status) string {
		st.Connections = connected
		_, body, _ := send(t, &fakeSource{status: st}, get("/"))
		return body
	}
	fine := supervisor.Health{At: now, Indexers: []supervisor.Indexer{{Name: "One"}, {Name: "Two"}}, Disks: []supervisor.Disk{{Folders: []string{"/films"}, Free: 9e11, Total: 1.5e12}}, NoSize: []string{"/stream"}}
	body := page(supervisor.Status{Health: fine})
	for _, want := range []string{"Everything is working", "all two work", "900 GB free of 1.5 TB", "/stream", "checked just now"} {
		if !strings.Contains(body, want) {
			t.Errorf("all well: no %q", want)
		}
	}
	if strings.Contains(body, "Needs a look") {
		t.Error("something needs a look when all is well")
	}

	if body := page(supervisor.Status{}); strings.Contains(body, "Everything is working") || !strings.Contains(body, "still being checked") {
		t.Error("says that all is well before anything was checked")
	}
	unknown := fine
	unknown.Unknown = []supervisor.Unknown{{App: "Radarr", Checks: []string{"indexers", "folders"}, Err: context.DeadlineExceeded}}
	if body := page(supervisor.Status{Health: unknown}); strings.Contains(body, "Everything is working") || !strings.Contains(body, "Not known: Radarr&#39;s indexers and folders. Problem: it took too long to answer.") {
		t.Error("what isn't known is taken for fine")
	}

	bad := fine
	bad.Messages = []supervisor.Message{{Apps: []string{"Radarr"}, Source: "ProxyCheck", Text: "<script>alert(1)</script> http://x/?apikey=0123456789abcdef"}}
	bad.Refused = []supervisor.Refused{{App: "Radarr", Kind: "movie", ID: 4, Title: "<b>Film</b>", Reasons: []string{"<i>no</i>"}}}
	bad.Unknown = []supervisor.Unknown{{App: "Radarr", Checks: []string{"folders"}, Err: errors.New("http://x/?token=0123456789abcdef")}}
	body = page(supervisor.Status{Health: bad, Problems: []error{errors.New("http://x/?apikey=0123456789abcdef")}})
	for _, not := range []string{"<script>alert", "<b>Film", "<i>no", "0123456789abcdef"} {
		if strings.Contains(body, not) {
			t.Errorf("the page has %q", not)
		}
	}
	if !strings.Contains(body, `<a href="/title/movie/4">`) || !strings.Contains(body, "Connections and checks") {
		t.Error("no link to the title, or no full state")
	}

	low := fine
	low.Disks = []supervisor.Disk{{Folders: []string{"/films"}, Free: 1e10, Total: 1.5e12, Low: true}}
	full := supervisor.Status{Health: low, Last: supervisor.LastPass{At: now, Full: true}}
	if body := page(full); strings.Contains(body, onHoldEscaped) || !strings.Contains(body, "Downloads are on hold until") {
		t.Error("the overview has the low disk twice, or not that downloads are on hold")
	}
	full.Health = fine
	if body := page(full); !strings.Contains(body, onHoldEscaped) {
		t.Error("no word of downloads being on hold")
	}
}

var onHoldEscaped = strings.ReplaceAll(onHold, "'", "&#39;")

func TestWaitsForAnIndexer(t *testing.T) {
	now := time.Now()
	film := supervisor.TitleStatus{Kind: "movie", ID: 1, Title: "A Film", State: supervisor.Looking, Reason: "nothing suitable among 0 found", NoIndexer: true, Since: now.Add(-100 * time.Hour), Next: now.Add(time.Hour)}
	show := supervisor.TitleStatus{Kind: "series", ID: 2, Title: "A Show", NoIndexer: true, Seasons: []supervisor.Season{{Number: 1, Episodes: []supervisor.Episode{{Number: 1, State: supervisor.Ready}, {Number: 2, State: supervisor.Looking}}}}}
	if got := where(film, "", now); got != "Can't look for it, as no indexer works" {
		t.Errorf("a film: %s", got)
	}
	if got := where(show, "", now); !strings.HasSuffix(got, "Can't look for season 1, episode 2, as no indexer works") {
		t.Errorf("a show: %s", got)
	}
	n := newNeed(film, now)
	if n.What != "Can't look for" || strings.Contains(n.Why, "sharing") || strings.Contains(n.Why, "again in") {
		t.Errorf("on the overview: %s, %s", n.What, n.Why)
	}
	_, more := newLead(film, now)
	if got := strings.Join(more, " "); !strings.Contains(got, "None of Radarr's indexers is working") {
		t.Errorf("on its page: %s", got)
	}
}
