package web

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func says(troubles []trouble) string {
	var out []string
	for _, t := range troubles {
		out = append(out, t.Says+". "+strings.Join(append([]string{t.Stops}, t.Details...), " "))
	}
	return strings.Join(out, "\n")
}

func TestTroubles(t *testing.T) {
	now := time.Now()
	radarr, sonarr, both := []string{"Radarr"}, []string{"Sonarr"}, []string{"Radarr", "Sonarr"}
	down := []supervisor.Connection{{Name: "Torrent", Err: errors.New("refused")}}
	missing := supervisor.Folder{App: "Radarr", Path: "/films", Missing: true, Titles: 3}
	empty := supervisor.Folder{App: "Sonarr", Path: "/shows", Titles: 1}
	streams := supervisor.Folder{App: "Sonarr", Path: "/streams", Titles: 1, Streams: true}
	for name, tt := range map[string]struct {
		in   supervisor.Status
		want string // a line for each row
	}{
		"nothing to do": {supervisor.Status{Health: supervisor.Health{
			Indexers: []supervisor.Indexer{{Name: "One", Apps: both, Off: both}, {Name: "Two", Apps: both}},
			Disks:    []supervisor.Disk{{Apps: radarr, Folders: []string{"/films"}, Free: 9e11, Total: 1e12}},
			Folders:  []supervisor.Folder{{App: "Radarr", Path: "/films", Settling: true}},
			Messages: []supervisor.Message{{Apps: both, Text: "It creaks"}},
			Unknown:  []supervisor.Unknown{{App: "Radarr", Checks: []string{supervisor.CheckFolders}, Err: errors.New("x")}},
		}}, ""},
		"no indexers": {supervisor.Status{Health: supervisor.Health{
			Indexers:  []supervisor.Indexer{{Name: "One", Apps: sonarr, Off: sonarr}},
			NoIndexer: []supervisor.NoIndexer{{App: "Sonarr"}, {App: "Radarr", None: true}},
		}}, `No indexer works in Sonarr. Nothing new can be found for your shows. They're tried again by themselves, so look into it if this lasts.
No indexer set up in Radarr. Nothing new can be found for your films. Add an indexer there, with interactive search on.`},
		"worst first": {supervisor.Status{Health: supervisor.Health{
			Folders:   []supervisor.Folder{empty, missing},
			NoIndexer: []supervisor.NoIndexer{{App: "Radarr"}, {App: "Sonarr"}},
			Disks:     []supervisor.Disk{{Apps: both, Folders: []string{"/films", "/shows"}, Free: 4e10, Total: 1e12, Low: true}},
			Messages:  []supervisor.Message{{Apps: radarr, Error: true, Text: "It broke"}, {Apps: radarr, Error: true, Text: "Again"}, {Apps: both, Error: true, Text: "Both"}},
			Refused:   []supervisor.Refused{{App: "Radarr", Kind: "movie", ID: 4, Title: "A Film", Name: "a.film", Reasons: []string{"Sample."}}},
		}}, `Films folder is missing. What was in it can't be watched. Check that the disk is connected and the torrent client is running. Radarr looks for it in /films.
Shows folder is empty. What was in it can't be watched. Check that the disk is connected and the torrent client is running. Sonarr looks for it in /shows.
No indexer works in Radarr and Sonarr. Nothing new can be found for your films and shows. They're tried again by themselves, so look into it if this lasts.
Films and shows disk almost full, 40 GB left. New titles may not fit. Delete something you've finished with. It has /films and /shows.
A Film couldn't be added. It finished downloading, but Radarr can't add it without you. It can't be watched until you fix it. Radarr says: Sample.
Radarr reports two errors. This can stop new titles from arriving. See System in Radarr. It broke Again
Radarr and Sonarr report an error. This can stop new titles from arriving. See System in Radarr and Sonarr. Both`},
		"one cause": {supervisor.Status{Connections: down, Health: supervisor.Health{
			Folders:  []supervisor.Folder{streams, {App: "Radarr", Path: "/new", Missing: true, Streams: true, Settling: true}},
			Messages: []supervisor.Message{{Apps: radarr, Error: true, Source: "RemotePathMappingCheck", Text: "It isn't there"}},
		}}, "The torrent client isn't answering. What it streams can't be watched, as the folder for shows is missing or empty without it. New downloads can't start either. Check that it's running. Problem: refused. Radarr says: It isn't there"},
		"another cause": {supervisor.Status{Connections: down, Health: supervisor.Health{Folders: []supervisor.Folder{streams, missing}}}, `The torrent client isn't answering. What it streams can't be watched, as the folder for shows is missing or empty without it. New downloads can't start either. Check that it's running. Problem: refused.
Films folder is missing. What was in it can't be watched. Check that the disk is connected and the torrent client is running. Radarr looks for it in /films.`},
		"streams that go missing": {supervisor.Status{Health: supervisor.Health{Messages: []supervisor.Message{
			{Apps: both, Act: true, Text: "It is set to remove them"}, {Apps: both, Text: "It creaks"},
		}}}, "The torrent client removes finished downloads. A stream stops working once it's removed. Turn that off there, so that supervisarr decides when. Radarr and Sonarr say: It is set to remove them"},
		"two causes": {supervisor.Status{Connections: []supervisor.Connection{{Name: "Torrent", Err: supervisor.ErrWrongKey}}, Health: supervisor.Health{
			Folders: []supervisor.Folder{{App: "Radarr", Path: "/new", Missing: true}, {App: "Radarr", Path: "/kept", Missing: true}},
		}}, `The torrent client turned down its API key. New downloads can't start until the key in the settings is right.
Films folders are missing. Nothing new can go in them. Check that the disk is connected and the torrent client is running. Radarr looks for it in /new. Radarr looks for it in /kept.`},
		"several downloads": {supervisor.Status{Health: supervisor.Health{
			Refused: []supervisor.Refused{{App: "Radarr", Name: "a.film"}, {App: "Sonarr", Name: "b.show", Reasons: []string{"1.", "2.", "3.", "4.", "5."}}},
		}}, "Two downloads couldn't be added. They finished downloading, but Radarr and Sonarr can't add them without you. They can't be watched until you fix them. a.film: no reason given. b.show: 1. 2. 3. And two other reasons."},
	} {
		rows, _, _ := newRows(tt.in, now)
		if got := says(rows); got != tt.want {
			t.Errorf("%s: got\n%s", name, got)
		}
	}
}

func TestChecks(t *testing.T) {
	both := []string{"Radarr", "Sonarr"}
	fine := supervisor.Health{
		At: time.Now(), Indexers: []supervisor.Indexer{{Name: "One"}, {Name: "Two"}},
		Disks: []supervisor.Disk{{Apps: both, Free: 9e11, Total: 1.5e12}},
	}
	bad := fine
	bad.Indexers = []supervisor.Indexer{{Name: "One", Off: both}, {Name: "Two"}}
	bad.Disks = []supervisor.Disk{{Apps: both[:1], Free: 1e10, Low: true}, {Apps: both[1:], Free: 9e11}}
	bad.Folders = []supervisor.Folder{{App: "Radarr", Missing: true}, {App: "Sonarr", Settling: true}}
	bad.Refused = []supervisor.Refused{{App: "Radarr"}}
	bad.Messages = []supervisor.Message{{Apps: both[:1], Error: true, Text: "It broke"}, {Apps: both, Text: "It creaks."}}
	silent := fine
	silent.Indexers, silent.Disks = nil, nil
	silent.Unknown = []supervisor.Unknown{{App: "Radarr", Checks: []string{supervisor.CheckIndexers, supervisor.CheckFolders}, Err: errors.New("x")}}
	for name, tt := range map[string]struct {
		in   supervisor.Health
		want []check
	}{
		"not looked yet": {supervisor.Health{}, []check{{markUnknown, "Disks and folders: not checked yet"}}},
		"fine": {fine, []check{
			{markOK, "Disks: 900 GB free for films and shows"},
			{markOK, "Folders: all there"},
			{markOK, "Finished downloads: all imported"},
			{markOK, "Reported by the apps: nothing"},
		}},
		"wrong": {bad, []check{
			{markWarn, "Disks: only 10 GB free for films"},
			{markWarn, "Folders: films missing, shows empty just now, which can happen after a restart"},
			{markWarn, "Finished downloads: one not imported"},
			{markWarn, "Reported by the apps: an error in Radarr, It creaks (Radarr and Sonarr)"},
		}},
		"not known": {silent, []check{
			{markUnknown, "Folders: all there, Radarr didn't say"},
			{markOK, "Finished downloads: all imported"},
			{markOK, "Reported by the apps: nothing"},
		}},
	} {
		if got := newChecks(tt.in); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestIndexers(t *testing.T) {
	radarr, sonarr, both := []string{"Radarr"}, []string{"Sonarr"}, []string{"Radarr", "Sonarr"}
	got := newIndexers(supervisor.Health{Indexers: []supervisor.Indexer{
		{Name: "One", Apps: both},
		{Name: "Two", Apps: both, Off: both},
		{Name: "Three", Apps: both, Off: radarr},
		{Name: "Four", Apps: radarr, Off: radarr},
		{Name: "Five", Apps: radarr},
		{Name: "five", Apps: sonarr, Off: sonarr}, // at another address
	}})
	want := []indicator{{markWarn, "Two", "Off"}, {markWarn, "Three", "Off in Radarr"}, {markWarn, "Four", "Off"}, {markWarn, "Five", "Off in Sonarr"}, {markOK, "One", ""}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v", got)
	}
	// An app that didn't say may have others, or the same ones on.
	got = newIndexers(supervisor.Health{
		Indexers: []supervisor.Indexer{{Name: "One", Apps: radarr}, {Name: "Two", Apps: radarr, Off: radarr}},
		Unknown:  []supervisor.Unknown{{App: "Sonarr", Checks: []string{supervisor.CheckIndexers}}},
	})
	want = []indicator{{markWarn, "Two", "Off in Radarr"}, {markUnknown, "Sonarr's indexers", "Not checked"}, {markOK, "One", ""}}
	if !slices.Equal(got, want) {
		t.Errorf("Sonarr is silent: %+v", got)
	}
	for says, h := range map[string]supervisor.Health{"Not checked yet": {}, "None set up": {At: time.Now(), NoIndexer: []supervisor.NoIndexer{{App: "Radarr", None: true}}}} {
		if _, body, _ := send(t, &fakeSource{status: supervisor.Status{Health: h}}, get("/")); !strings.Contains(body, `<p class="quiet">`+says+"</p>") {
			t.Errorf("no %q", says)
		}
	}
}

func TestOverviewHealth(t *testing.T) {
	now := time.Now()
	page := func(st supervisor.Status) string {
		st.Connections = []supervisor.Connection{{Name: "Radarr", Version: "7"}}
		_, body, _ := send(t, &fakeSource{status: st}, get("/"))
		return body
	}
	fine := supervisor.Health{At: now, Indexers: []supervisor.Indexer{{Name: "Example"}}}
	if body := page(supervisor.Status{Health: fine}); strings.Contains(body, "Needs a look") || !strings.Contains(body, "<summary>Other checks</summary>") || !strings.Contains(body, "Example<span class=\"sr-only\">: working") {
		t.Error("something needs a look when all is well, or the checks aren't there")
	}

	const fake = "0123456789abcdef"
	bad := fine
	bad.Messages = []supervisor.Message{{Apps: []string{"Radarr"}, Error: true, Text: "<script>alert(1)</script> http://x/?apikey=" + fake}, {Apps: []string{"Radarr"}, Text: "http://x/?token=" + fake}}
	bad.Indexers = []supervisor.Indexer{{Name: "<u>One</u>"}, {Name: "http://x/?apikey=" + fake}}
	bad.Refused = []supervisor.Refused{{App: "Radarr", Kind: "movie", ID: 4, Title: "<b>Film</b>", Hash: "AB", Reasons: []string{"<i>no</i>"}}}
	body := page(supervisor.Status{Health: bad, Problems: []error{errors.New("http://x/?apikey=" + fake)}})
	for _, not := range []string{"<script>alert", "<b>Film", "<i>no", "<u>One", fake, "<details open"} {
		if strings.Contains(body, not) {
			t.Errorf("the page has %q", not)
		}
	}
	if !strings.Contains(body, `<a href="/fix/movie/AB">`) || strings.Count(body, `class="card troubles"`) != 1 {
		t.Error("no link to fix it, or not one card")
	}

	low := fine
	low.Disks = []supervisor.Disk{{Apps: []string{"Radarr"}, Folders: []string{"/films"}, Free: 1e10, Total: 1.5e12, Low: true}}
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
	if p := placeOf(film, time.Time{}, now); p.Says != "No indexer works" || p.Tone != "tone-warn" {
		t.Errorf("a film: %+v", p)
	}
	if got := told(journey(supervisor.Details{TitleStatus: show}, now)); !strings.Contains(got, "[No indexer works warn (1 episode)]") {
		t.Errorf("a show: %s", got)
	}
	for _, f := range newFacts(supervisor.Details{TitleStatus: film}, now) {
		if strings.Contains(f.Value, "None of Radarr's indexers is working") {
			return
		}
	}
	t.Error("its page doesn't say why")
}
