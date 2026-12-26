package web

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// trouble is something that is wrong, with what it stops and what to do about it. Says starts in the
// middle of a line when there is a Title, which is in front of it.
type trouble struct {
	Key, Says, Stops string
	Path, Title      string // of the title or download that it's about
	Details          []string
}

// maxReasons is how many of an app's reasons fit on a card.
const maxReasons = 3

// holds is what to do about a full disk.
const holds = "Downloads are on hold until there's more room. Delete something you've finished with."

// newTroubles puts what is wrong in order: what stops things from playing, then what stops new ones
// from coming, then the rest.
func newTroubles(st supervisor.Status, now time.Time) []trouble {
	h := st.Health
	var out []trouble
	for _, f := range h.Folders {
		if !f.Settling {
			out = append(out, folderTrouble(f, now))
		}
	}
	out = append(out, noIndexer(h.NoIndexer)...)
	for _, d := range h.Disks {
		if d.Low {
			t := trouble{Key: "disk " + d.Folders[0], Says: "Only " + bytesOf(d.Free) + " is free on the disk with " + and(d.Folders), Stops: "New titles may not fit. Delete something you've finished with."}
			if st.Last.Full {
				t.Stops = holds
			}
			out = append(out, t)
		}
	}
	messages := func(errors bool) {
		for _, m := range h.Messages {
			if m.Error == errors && !m.Chosen {
				out = append(out, appTrouble(m))
			}
		}
	}
	messages(true)
	if t := refusals(h.Refused); t != nil {
		out = append(out, *t)
	}
	if t := someOff(h, now); t != nil {
		out = append(out, *t)
	}
	messages(false)
	return out
}

func folderTrouble(f supervisor.Folder, now time.Time) trouble {
	t := trouble{Key: "folder " + f.App + f.Path, Says: f.App + " can't find the folder " + f.Path}
	check := "Check that its disk is mounted, or that the torrent client is running, and that " + f.App + " can see it."
	if !f.Missing {
		t.Says = "The folder " + f.Path + " is empty, or can't be read"
	}
	switch f.Titles {
	case 0:
		t.Stops = "Nothing new can be added to it. " + check
	case 1:
		t.Stops = "There should be a title in it, which can't be watched until it's back. " + check
	default:
		t.Stops = "There should be " + several(f.Titles, "title") + " in it, which can't be watched until it's back. " + check
	}
	t.Details = []string{"First seen " + ago(now.Sub(f.Since)) + "."}
	return t
}

// finds is what an app's indexers are for.
var finds = map[string]string{"Radarr": "films", "Sonarr": "episodes"}

func noIndexer(in []supervisor.NoIndexer) []trouble {
	var out []trouble
	for _, none := range []bool{false, true} {
		var apps, what []string
		for _, n := range in {
			if n.None == none {
				apps, what = append(apps, n.App), append(what, finds[n.App])
			}
		}
		if len(apps) == 0 {
			continue
		}
		t := trouble{Key: "no indexer", Says: "No indexer works in " + and(apps), Stops: "New " + and(what) + " can't be found. The indexers failed too often and are switched off for now. They're tried again by themselves, so check them in " + and(apps) + " if this lasts."}
		if none {
			t = trouble{Key: "none set up", Says: and(apps) + " " + has(apps) + " no indexer to search", Stops: "New " + and(what) + " can't be found. Add an indexer there, with interactive search turned on."}
		}
		out = append(out, t)
	}
	return out
}

func has(of []string) string {
	if len(of) == 1 {
		return "has"
	}
	return "have"
}

// someOff is about the indexers that are off while others work.
func someOff(h supervisor.Health, now time.Time) *trouble {
	n, matters := 0, false // which it doesn't where nothing works, as that is said already
	t := trouble{Key: "indexers"}
	for _, i := range h.Indexers {
		if len(i.Off) == 0 {
			continue
		}
		t.Details = append(t.Details, offSince(i, now))
		n++
		matters = matters || slices.ContainsFunc(i.Off, h.Searchable)
	}
	if !matters {
		return nil
	}
	t.Says = sentence(number(n)) + " of " + several(len(h.Indexers), "indexer") + " " + isOr(n, "is", "are") + " switched off after failures"
	t.Stops = "Fewer copies turn up until " + isOr(n, "it's", "they're") + " back. The apps try again by themselves, so only look into it if this lasts."
	return &t
}

func isOr(n int, one, more string) string {
	if n == 1 {
		return one
	}
	return more
}

func offSince(i supervisor.Indexer, now time.Time) string {
	return i.Name + " is off in " + and(i.Off) + ", first seen " + ago(now.Sub(i.Since)) + "."
}

func appTrouble(m supervisor.Message) trouble {
	verb := " reports a problem"
	if len(m.Apps) > 1 {
		verb = " report a problem"
	}
	stops := strings.TrimSpace(m.Text)
	if !strings.HasSuffix(stops, ".") {
		stops += "."
	}
	return trouble{Key: "app " + strings.Join(m.Apps, " ") + m.Source, Says: and(m.Apps) + verb, Stops: stops + " See System in " + and(m.Apps) + "."}
}

// refusals is about the downloads that a person must import.
func refusals(in []supervisor.Refused) *trouble {
	if len(in) == 0 {
		return nil
	}
	const both = "Look under Activity there, and import or remove "
	t := trouble{Key: "refused"}
	if len(in) == 1 {
		r := in[0]
		t.Says, t.Title = " finished downloading but wasn't imported", cmp.Or(r.Title, r.Name)
		if r.ID != 0 {
			t.Path = titlePath(r.Kind, r.ID)
		}
		t.Stops = "It can't be watched until " + r.App + " imports it. " + both + "it."
		t.Details = []string{r.App + " says: " + reasons(r)}
		return &t
	}
	var apps []string
	for _, r := range in {
		if !slices.Contains(apps, r.App) {
			apps = append(apps, r.App)
		}
		t.Details = append(t.Details, refusal(r))
	}
	t.Says = sentence(several(len(in), "download")) + " finished but weren't imported"
	t.Stops = "They can't be watched until " + and(apps) + " " + isOr(len(apps), "imports", "import") + " them. " + both + "them."
	return &t
}

func refusal(r supervisor.Refused) string {
	return cmp.Or(r.Title, r.Name) + ", in " + r.App + ": " + reasons(r)
}

func reasons(r supervisor.Refused) string {
	said := r.Reasons
	if len(said) == 0 {
		return "no reason given."
	}
	more := len(said) - maxReasons
	out := strings.Join(said[:min(len(said), maxReasons)], " ")
	if more > 0 {
		out += " And " + several(more, "other reason") + "."
	}
	return out
}

// newChecks is the full state, with what is fine and what nobody knows.
func newChecks(h supervisor.Health, now time.Time) []string {
	if h.At.IsZero() {
		return []string{"Indexers, disks and folders are still being checked."}
	}
	var out []string
	if n := len(h.Indexers); n > 0 {
		var off []string
		for _, i := range h.Indexers {
			if len(i.Off) > 0 {
				off = append(off, offSince(i, now))
			}
		}
		if len(off) == 0 {
			out = append(out, "Indexers: "+isOr(n, "the only one works.", "all "+number(n)+" work."))
		} else {
			out = append(out, "Indexers: "+number(n-len(off))+" of "+number(n)+" work everywhere. "+strings.Join(off, " "))
		}
	}
	for _, d := range h.Disks {
		out = append(out, "Disk with "+and(d.Folders)+": "+bytesOf(d.Free)+" free of "+bytesOf(d.Total)+".")
	}
	for _, path := range h.NoSize {
		out = append(out, "Disk with "+path+": it doesn't say how much is free, which is normal for a stream.")
	}
	for _, f := range h.Folders {
		state := "empty"
		if f.Missing {
			state = "missing"
		}
		text := "Folder " + f.Path + ": " + state + " in " + f.App + ", first seen " + ago(now.Sub(f.Since)) + "."
		if f.Settling {
			text += " That can happen for a few minutes after a restart."
		}
		out = append(out, text)
	}
	for _, m := range h.Messages {
		out = append(out, "Reported by "+and(m.Apps)+": "+m.Text)
	}
	for _, r := range h.Refused {
		out = append(out, "Not imported: "+refusal(r))
	}
	for _, u := range h.Unknown {
		out = append(out, "Not known: "+u.App+"'s "+and(u.Checks)+". Problem: "+cause(u.Err)+".")
	}
	return append(out, "Indexers, disks and folders were checked "+ago(now.Sub(h.At))+".")
}

// summary is what the full state is called.
func summary(o overview, h supervisor.Health) string {
	switch {
	case len(o.Broken)+len(o.Troubles) > 0:
		return "Connections and checks"
	case h.At.IsZero():
		return "Everything is connected"
	case len(h.Unknown) > 0:
		return "Everything is connected, but not everything could be checked"
	case slices.ContainsFunc(h.Folders, func(f supervisor.Folder) bool { return f.Settling }):
		return "Everything is connected, but a folder is still coming back"
	}
	return "Everything is working"
}
