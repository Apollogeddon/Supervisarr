package web

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// trouble is something that is wrong and needs the user: a few words, and once it's opened what it
// stops, what to do about it, and what the app said.
type trouble struct {
	Key, Says, Stops string
	Path, Title      string // of the title that it's about, if it has a page
	Details          []string
}

// check is how one thing is doing, in a line. Mark is the icon in front, which only repeats the words.
type check struct{ Mark, Text string }

const (
	markOK      = "circle-check"
	markWarn    = "triangle-alert"
	markUnknown = "info"
)

// maxReasons is how many of an app's reasons are shown.
const maxReasons = 3

// keeps is what each app has.
var keeps = map[string]string{"Radarr": "films", "Sonarr": "shows"}

func kept(apps []string) string {
	var out []string
	for _, app := range apps {
		if !slices.Contains(out, keeps[app]) {
			out = append(out, keeps[app])
		}
	}
	return and(out)
}

func isOr(n int, one, more string) string {
	if n == 1 {
		return one
	}
	return more
}

// newTroubles puts what is wrong in order: what stops things from playing, then what stops new ones
// from coming. clientDown means that there's no torrent client, which has a row of its own.
func newTroubles(st supervisor.Status, clientDown bool) []trouble {
	h := st.Health
	var out []trouble
	if !clientDown {
		out = folderTroubles(h.Folders)
	}
	out = append(out, noIndexer(h.NoIndexer)...)
	for _, d := range h.Disks {
		if !d.Low {
			continue
		}
		t := trouble{
			Key: "disk " + d.Folders[0], Says: sentence(kept(d.Apps)) + " disk almost full, " + bytesOf(d.Free) + " left",
			Stops: "New titles may not fit. Delete something you've finished with.", Details: []string{"It has " + and(d.Folders) + "."},
		}
		if st.Last.Full {
			t.Stops = "Downloads are on hold until there's more room. Delete something you've finished with."
		}
		out = append(out, t)
	}
	if t := refusals(h.Refused); t != nil {
		out = append(out, *t)
	}
	return append(out, appErrors(h.Messages, clientDown)...)
}

// folderTroubles has a row for the folders that are missing, and one for those that are empty.
func folderTroubles(folders []supervisor.Folder) []trouble {
	var out []trouble
	for _, state := range []string{"missing", "empty"} {
		var apps, paths []string
		titles := 0
		for _, f := range folders {
			if !f.Settling && f.Missing == (state == "missing") {
				apps, paths, titles = append(apps, f.App), append(paths, f.App+" looks for it in "+f.Path+"."), titles+f.Titles
			}
		}
		n := len(paths)
		if n == 0 {
			continue
		}
		t := trouble{Key: "folders " + state, Says: sentence(kept(apps)) + isOr(n, " folder is ", " folders are ") + state, Details: paths}
		t.Stops = "What was in " + isOr(n, "it", "them") + " can't be watched"
		if titles == 0 {
			t.Stops = "Nothing new can go in " + isOr(n, "it", "them")
		}
		t.Stops += ". Check that the disk is connected and the torrent client is running."
		out = append(out, t)
	}
	return out
}

func noIndexer(in []supervisor.NoIndexer) []trouble {
	var out []trouble
	for _, none := range []bool{false, true} {
		var apps []string
		for _, n := range in {
			if n.None == none {
				apps = append(apps, n.App)
			}
		}
		if len(apps) == 0 {
			continue
		}
		t := trouble{Key: "no indexer", Says: "No indexer works in " + and(apps), Stops: "Nothing new can be found for your " + kept(apps) + ". They're tried again by themselves, so look into it if this lasts."}
		if none {
			t = trouble{Key: "none set up", Says: "No indexer set up in " + and(apps), Stops: "Nothing new can be found for your " + kept(apps) + ". Add an indexer there, with interactive search on."}
		}
		out = append(out, t)
	}
	return out
}

// fromClient is the checks of the apps that fail along with the torrent client.
var fromClient = []string{"DownloadClientCheck", "DownloadClientStatusCheck", "RemotePathMappingCheck"}

// appErrors has a row for each app. Its warnings are only among the checks.
func appErrors(messages []supervisor.Message, clientDown bool) []trouble {
	var out []trouble
	for _, m := range messages {
		if !m.Error || clientDown && slices.Contains(fromClient, m.Source) {
			continue
		}
		app := and(m.Apps)
		at := slices.IndexFunc(out, func(t trouble) bool { return t.Key == "app "+app })
		if at < 0 {
			at = len(out)
			out = append(out, trouble{Key: "app " + app, Stops: "This can stop new titles from arriving. See System in " + app + "."})
		}
		t := &out[at]
		t.Details = append(t.Details, m.Text)
		t.Says = app + isOr(len(m.Apps), " reports ", " report ") + isOr(len(t.Details), "an error", several(len(t.Details), "error"))
	}
	return out
}

// refusals is about the downloads that a person must import.
func refusals(in []supervisor.Refused) *trouble {
	if len(in) == 0 {
		return nil
	}
	t := trouble{Key: "refused"}
	var apps []string
	for _, r := range in {
		if !slices.Contains(apps, r.App) {
			apps = append(apps, r.App)
		}
		t.Details = append(t.Details, cmp.Or(r.Title, r.Name)+": "+reasons(r))
	}
	t.Says = sentence(several(len(in), "download")) + " weren't imported"
	t.Stops = "They can't be watched yet. Import or remove them under Activity in " + and(apps) + "."
	if r := in[0]; len(in) == 1 {
		t.Says, t.Stops = cmp.Or(r.Title, r.Name)+" wasn't imported", "It can't be watched yet. Import or remove it under Activity in "+r.App+"."
		t.Details = []string{r.App + " says: " + reasons(r)}
		if r.ID != 0 {
			t.Path, t.Title = titlePath(r.Kind, r.ID), r.Title
		}
	}
	return &t
}

func reasons(r supervisor.Refused) string {
	if len(r.Reasons) == 0 {
		return "no reason given."
	}
	out := strings.Join(r.Reasons[:min(len(r.Reasons), maxReasons)], " ")
	if more := len(r.Reasons) - maxReasons; more > 0 {
		out += " And " + several(more, "other reason") + "."
	}
	return out
}

// newChecks is a line for everything that is looked at, whether it's fine, wrong or not known.
func newChecks(h supervisor.Health) []check {
	if h.At.IsZero() {
		return []check{{markUnknown, "Indexers, disks and folders: not checked yet"}}
	}
	var out []check
	// say adds a line, unless there's nothing to say. bad is what is wrong.
	say := func(name, of, fine string, bad []string) {
		c := check{markOK, fine}
		if len(bad) > 0 {
			c = check{markWarn, strings.Join(bad, ", ")}
		}
		if silent := h.Silent(of); len(silent) > 0 {
			if c.Mark == markOK {
				c.Mark = markUnknown
			}
			c.Text = strings.TrimPrefix(c.Text+", "+and(silent)+" didn't say", ", ")
		}
		if c.Text != "" {
			out = append(out, check{c.Mark, name + ": " + c.Text})
		}
	}

	var bad []string
	for _, i := range h.Indexers {
		if len(i.Off) > 0 {
			bad = append(bad, i.Name+" is off in "+and(i.Off))
		}
	}
	fine := ""
	if n := len(h.Indexers); n > 0 {
		fine = isOr(n, "working", "all "+number(n)+" working")
	} else if len(h.NoIndexer) > 0 {
		bad = []string{"none set up"}
	}
	say("Indexers", supervisor.CheckIndexers, fine, bad)

	var room []string
	bad = nil
	for _, d := range h.Disks {
		text := bytesOf(d.Free) + " free for " + kept(d.Apps)
		if d.Low {
			bad = append(bad, "only "+text)
		}
		room = append(room, text)
	}
	say("Disks", supervisor.CheckDisks, strings.Join(room, ", "), bad)

	bad = nil
	for _, f := range h.Folders {
		state := kept([]string{f.App}) + " empty"
		if f.Missing {
			state = kept([]string{f.App}) + " missing"
		}
		if f.Settling {
			state += " just now, which can happen after a restart"
		}
		bad = append(bad, state)
	}
	say("Folders", supervisor.CheckFolders, "all there", bad)

	bad = nil
	if n := len(h.Refused); n > 0 {
		bad = []string{number(n) + " not imported"}
	}
	say("Finished downloads", supervisor.CheckDownloads, "all imported", bad)

	bad = nil
	for _, m := range h.Messages {
		if text := strings.TrimSuffix(m.Text, ".") + " (" + and(m.Apps) + ")"; !m.Error {
			bad = append(bad, text)
		} else if text = "an error in " + and(m.Apps); !slices.Contains(bad, text) {
			bad = append(bad, text) // which has a row with what it says
		}
	}
	say("Reported by the apps", supervisor.CheckMessages, "nothing", bad)
	return out
}

// sameCause is how an error starts that comes from an app being down.
var sameCause = map[string]string{"Plex": "read the watchlist: ", "Radarr": "radarr: ", "Sonarr": "sonarr: "}

// said reports whether a row says what a warning at the top does.
func (o overview) said(w warning, st supervisor.Status) bool {
	if w.Text == onHold {
		return slices.ContainsFunc(st.Health.Disks, func(d supervisor.Disk) bool { return d.Low })
	}
	return slices.ContainsFunc(st.Connections, func(c supervisor.Connection) bool {
		return c.Err != nil && sameCause[c.Name] != "" && strings.HasPrefix(w.Detail, sameCause[c.Name])
	})
}

// newRows is every app and check, and what is wrong with them.
func newRows(st supervisor.Status, now time.Time) ([]trouble, []check) {
	checks, broken := newConnections(st.Connections, now)
	// With a wrong key it does run, and has its folder.
	clientDown := slices.ContainsFunc(st.Connections, func(c supervisor.Connection) bool {
		return c.Name == "Torrent client" && c.Err != nil && !errors.Is(c.Err, supervisor.ErrWrongKey)
	})
	if clientDown {
		for i := range broken {
			// An empty folder comes with it, and matters more.
			if broken[i].Key == "Torrent client" && slices.ContainsFunc(st.Health.Folders, func(f supervisor.Folder) bool { return !f.Settling }) {
				broken[i].Stops = "Its folder is gone or empty, so what is in it can't be watched, and new downloads can't start. Check that it's running."
			}
		}
	}
	return append(broken, newTroubles(st, clientDown)...), append(checks, newChecks(st.Health)...)
}
