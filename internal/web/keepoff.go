package web

import (
	"cmp"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// keepOff is what the Keep button of a title that is kept asks before it's turned off.
type keepOff struct{ Facts []string }

func newKeepOff(d supervisor.Details) *keepOff {
	if !d.Streams || d.NotLive || d.Off != nil && d.Off.Why == "" || !d.Kept && !d.Keeping {
		return nil
	}
	if d.Keeping {
		return &keepOff{[]string{"It stays a stream, and its download is called off.", "Nothing is deleted, so this frees no space."}}
	}
	size := cmp.Or(sizeOf(d.Size), "the space it takes")
	if !d.Frees {
		return &keepOff{[]string{"Finds a good stream first, then deletes the copy on disk.", "Removes " + size + " from your library. Its torrent stays in your torrent client."}}
	}
	return &keepOff{[]string{"Finds a good stream first, then deletes the copy on disk.", "Frees " + size + ". It also goes on your Plex watchlist."}}
}

// turning is how far a title is from being kept to being a stream.
type turning struct {
	Text  string // in place of steps
	Steps []turningStep
	Back  bool // whether Keep can still be turned on again
}

type turningStep struct {
	Name, Class string
	Percent     int
	Known       bool
}

func newTurning(off *supervisor.Off) *turning {
	switch {
	case off == nil || off.Why != "":
		return nil
	case off.Undoing:
		return &turning{Text: "Keeping it"}
	case off.Cancel:
		return &turning{Text: "Going back to a stream"}
	}
	out := &turning{Back: off.Step < supervisor.OffFreeing}
	for i, name := range []string{"Finding a stream", "Getting it ready", "Freeing space"} {
		one := turningStep{Name: name}
		switch n := i + 1; {
		case n < off.Step:
			one.Class = "done"
		case n == off.Step:
			one.Class, one.Percent, one.Known = "now", off.Percent, off.Known
		}
		out.Steps = append(out.Steps, one)
	}
	return out
}

// onlyTurning leaves out what doesn't hold while its app is told to look elsewhere, and the buttons that would get in
// the way.
func (p *titlePage) onlyTurning() {
	p.Lead, p.More = "You can go on watching it.", nil
	p.Keep, p.CanSwap, p.OtherCopy, p.Waiting, p.Swap = nil, false, false, nil, nil
	p.Seasons, p.Starts, p.Rest, p.Facts, p.Known = nil, nil, "", nil, false
}
