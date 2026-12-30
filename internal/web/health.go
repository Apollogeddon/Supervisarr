package web

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// trouble is something that is wrong and needs the user: a few words, and once it's opened what it
// stops, what to do about it, and what the app said.
type trouble struct {
	Key, Says, Stops string
	Path, Title      string // of the title that it's about, if it has a page
	Details          []string
	Fixes            []fixLink
}

// fixLink leads to where something can be fixed.
type fixLink struct{ Path, Name string }

// check is how one thing is doing, in a line. Mark is the icon in front, which only repeats the words.
type check struct{ Mark, Text string }

const (
	markOK      = "circle-check"
	markWarn    = "triangle-alert"
	markUnknown = "info" // also for what is only good to know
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
// from coming. clientDown means that there's no torrent client, whose row has what comes with that.
func newTroubles(st supervisor.Status, clientDown bool) []trouble {
	h := st.Health
	out := folderTroubles(slices.DeleteFunc(slices.Clone(h.Folders), func(f supervisor.Folder) bool { return f.Settling || clientDown && f.Streams }))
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
	out = append(out, versionTroubles(h.Versions)...)
	return append(out, appErrors(h.Messages, clientDown)...)
}

// alongside puts what comes with the torrent client being down in its row.
func (t *trouble) alongside(h supervisor.Health) {
	var apps []string
	for _, f := range h.Folders {
		if f.Streams && !f.Settling {
			apps = append(apps, f.App)
		}
	}
	if len(apps) > 0 {
		t.Stops = "What it streams can't be watched, as the folder for " + kept(apps) + " is missing or empty without it. New downloads can't start either. Check that it's running."
	}
	for _, m := range h.Messages {
		if m.Error && slices.Contains(fromClient, m.Source) {
			t.Details = append(t.Details, and(m.Apps)+isOr(len(m.Apps), " says: ", " say: ")+m.Text)
		}
	}
}

// folderTroubles has a row for the folders that are missing, and one for those that are empty.
func folderTroubles(folders []supervisor.Folder) []trouble {
	var out []trouble
	for _, state := range []string{"missing", "empty"} {
		var apps, paths []string
		titles := 0
		for _, f := range folders {
			if f.Missing == (state == "missing") {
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

// appErrors has a row for each app, and one for a client that throws streams away. Other warnings are
// only among the checks.
func appErrors(messages []supervisor.Message, clientDown bool) []trouble {
	var out []trouble
	for _, m := range messages {
		if m.Act {
			out = append(out, trouble{
				Key: "removes " + m.Text, Says: "The torrent client removes finished downloads",
				Stops:   "A stream stops working once it's removed. Turn that off there, so that supervisarr decides when.",
				Details: []string{and(m.Apps) + isOr(len(m.Apps), " says: ", " say: ") + m.Text},
			})
			continue
		}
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
	for _, r := range in {
		t.Fixes = append(t.Fixes, fixLink{fixPath(r.Kind, r.Hash), "Fix " + cmp.Or(r.Title, r.Name)})
	}
	t.Says = sentence(several(len(in), "download")) + " couldn't be added"
	t.Stops = "They finished downloading, but " + and(apps) + " can't add them without you. They can't be watched until you fix them."
	if r := in[0]; len(in) == 1 {
		t.Says, t.Stops = cmp.Or(r.Title, r.Name)+" couldn't be added", "It finished downloading, but "+r.App+" can't add it without you. It can't be watched until you fix it."
		t.Details = []string{r.App + " says: " + reasons(r)}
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
		return []check{{markUnknown, "Disks and folders: not checked yet"}}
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

	var bad, room []string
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
		text := strings.TrimSuffix(m.Text, ".") + " (" + and(m.Apps) + ")"
		if m.Error { // which has a row with what it says
			text = "an error in " + and(m.Apps)
		} else if m.Act {
			text = "a warning in " + and(m.Apps)
		}
		if !slices.Contains(bad, text) {
			bad = append(bad, text)
		}
	}
	say("Reported by the apps", supervisor.CheckMessages, "nothing", bad)
	return out
}

// newIndexers has every indexer once, by its name, with those that need a look first.
func newIndexers(h supervisor.Health) []indicator {
	type merged struct {
		name      string
		apps, off []string
	}
	var all []merged
	for _, i := range h.Indexers {
		at := slices.IndexFunc(all, func(m merged) bool { return strings.EqualFold(m.name, i.Name) })
		if at < 0 {
			at = len(all)
			all = append(all, merged{name: i.Name})
		}
		all[at].apps, all[at].off = append(all[at].apps, i.Apps...), append(all[at].off, i.Off...)
	}
	silent := h.Silent(supervisor.CheckIndexers)
	var off, unknown, fine []indicator
	for _, m := range all {
		switch {
		case len(m.off) == 0:
			fine = append(fine, indicator{markOK, m.name, ""})
		case len(m.off) == len(m.apps) && len(silent) == 0:
			off = append(off, indicator{markWarn, m.name, "Off"})
		default: // the other app has it on, or didn't say
			off = append(off, indicator{markWarn, m.name, "Off in " + and(m.off)})
		}
	}
	for _, app := range silent {
		unknown = append(unknown, indicator{markUnknown, app + "'s indexers", "Not checked"})
	}
	return slices.Concat(off, unknown, fine)
}

// sameCause is how an error starts that comes from an app being down.
var sameCause = map[string]string{"Plex": "read the watchlist: ", "Radarr": "radarr: ", "Sonarr": "sonarr: "}

// others returns what is left of an error without the parts about an app that has a row, as a check of
// the watchlist can fail for several reasons at once.
func others(err error, st supervisor.Status) string {
	if all, ok := any(err).(interface{ Unwrap() []error }); ok {
		var left []string
		for _, one := range all.Unwrap() {
			if text := others(one, st); text != "" {
				left = append(left, text)
			}
		}
		return strings.Join(left, "\n")
	}
	if slices.ContainsFunc(st.Connections, func(c supervisor.Connection) bool {
		return c.Err != nil && sameCause[c.Name] != "" && strings.HasPrefix(err.Error(), sameCause[c.Name])
	}) {
		return ""
	}
	return err.Error()
}

// unsaid leaves out of the warnings at the top what a row says.
func unsaid(in []warning, st supervisor.Status) []warning {
	var out []warning
	for _, w := range in {
		if w.Text == onHold && slices.ContainsFunc(st.Health.Disks, func(d supervisor.Disk) bool { return d.Low }) {
			continue
		}
		if w.err != nil {
			if w.Detail = others(w.err, st); w.Detail == "" {
				continue
			}
		}
		out = append(out, w)
	}
	return out
}

// newRows is what is wrong, how every service is doing, and the other checks.
func newRows(st supervisor.Status, now time.Time) ([]trouble, []indicator, []check) {
	services, broken := newServices(st, now)
	// With a wrong key it does run, and has its folder.
	at := slices.IndexFunc(st.Connections, func(c supervisor.Connection) bool {
		return c.Name == client && c.Err != nil && !errors.Is(c.Err, supervisor.ErrWrongKey)
	})
	for i := range broken {
		if at >= 0 && broken[i].Key == client {
			broken[i].alongside(st.Health)
		}
	}
	checks := newChecks(st.Health)
	var versions []string
	for _, c := range st.Connections {
		if c.Err == nil && c.Version != "" {
			versions = append(versions, c.Name+" "+strings.TrimPrefix(c.Version, "v"))
		}
		// Why an app that is there didn't say. One that is down has a row.
		for _, u := range st.Health.Unknown {
			if u.App == c.Name && c.Err == nil {
				checks = append(checks, check{markUnknown, c.Name + ": couldn't check " + and(u.Checks) + ", as " + cause(u.Err)})
			}
		}
	}
	if len(versions) > 0 {
		checks = append(checks, check{markUnknown, "Versions: " + strings.Join(versions, ", ")})
	}
	return append(broken, newTroubles(st, at >= 0)...), services, append(checks, limits(st.Health.Versions)...)
}

// versionTroubles has a row for each app whose version isn't one that supervisarr is tested with.
func versionTroubles(in []supervisor.Version) (out []trouble) {
	for _, v := range in {
		app := majorOf(v)
		switch v.Known {
		case arr.TooOld:
			out = append(out, trouble{
				Key: "version " + v.App, Says: app + " is too old for supervisarr",
				Stops: fmt.Sprintf("Some things may not work. Update it to %s %d or later.", v.App, arr.First(v.App)), Details: []string{"It has " + v.Version + "."},
			})
		case arr.TooNew:
			out = append(out, trouble{
				Key: "version " + v.App, Says: app + " is newer than supervisarr knows",
				Stops: "Some things may not work. Look for an update of supervisarr.", Details: []string{"It has " + v.Version + "."},
			})
		}
	}
	return out
}

func majorOf(v supervisor.Version) string {
	major, _, _ := strings.Cut(v.Version, ".")
	return v.App + " " + major
}

// limits is what an app's version can't do, which is no problem.
func limits(in []supervisor.Version) (out []check) {
	for _, v := range in {
		if v.Known == arr.Limited {
			out = append(out, check{markUnknown, majorOf(v) + " can't take packs of several seasons. Sonarr 5 can"})
		}
	}
	return out
}
