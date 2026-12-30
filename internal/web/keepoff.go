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
	switch {
	case d.Saving != nil && d.Saving.Adding:
		return nil // it's nearly there
	case d.Saving != nil && d.Saving.Why == "":
		return &keepOff{[]string{"Stops saving your copy. The stream stays."}}
	case d.Keeping:
		return &keepOff{[]string{"Stops its download. The stream stays."}}
	}
	if !d.Frees {
		return &keepOff{[]string{"Finds a stream first, then deletes your copy.", "Its torrent stays until you remove it yourself."}}
	}
	return &keepOff{[]string{"Finds a stream first, then deletes your copy.", "Frees " + cmp.Or(sizeOf(d.Size), "the space it takes") + "."}}
}

// saving shows how the copy that is there becomes the one that is kept, if it does.
func (p *titlePage) saving(d supervisor.Details) bool {
	if d.Saving == nil || d.Saving.Why != "" {
		return false
	}
	p.Saving, p.Known, p.Percent = true, d.Saving.Known, d.Saving.Percent
	p.CanSwap, p.CanPick, p.OtherCopy, p.Swap, p.Starts, p.Rest, p.Note = false, false, false, nil, nil, "", ""
	p.Journey = []step{{Icon: "hard-drive", Name: "Saving your copy", Mark: "now", Current: true}, {Icon: "heart", Name: "Adding it to " + cmp.Or(d.KeepsIn, "your library"), Mark: "todo"}}
	if d.Saving.Adding {
		p.Journey[0].Mark, p.Journey[0].Current = "done", false
		p.Journey[1].Mark, p.Journey[1].Current = "now", true
	}
	p.Doing = "You can go on watching it."
	p.Main = nil
	if p.Off != nil {
		p.Main = []string{"unkeep"}
	}
	return true
}

// turn shows how a title goes from being kept to being a stream, if it does, and leaves out what doesn't hold while
// its app is told to look elsewhere, and the buttons that would get in the way.
func (p *titlePage) turn(off *supervisor.Off) bool {
	if off == nil || off.Why != "" {
		return false
	}
	p.Turning, p.Known, p.Erase, p.Badges = true, false, nil, nil
	p.CanSwap, p.CanPick, p.OtherCopy, p.Waiting, p.Swap = false, false, false, nil, nil
	p.Seasons, p.Key, p.Starts, p.Rest, p.Copy, p.Note = nil, nil, nil, "", "", ""
	switch {
	case off.Undoing:
		p.Journey, p.Doing = nil, "Keeping it. You can go on watching it."
		return true
	case off.Cancel:
		p.Journey, p.Doing = nil, "Going back to a stream. You can go on watching it."
		return true
	}
	p.Journey = []step{{Icon: "search", Name: "Finding a stream"}, {Icon: "tv", Name: "Getting it ready"}, {Icon: "hard-drive", Name: "Freeing space"}}
	for i := range p.Journey {
		one := &p.Journey[i]
		switch n := i + 1; {
		case n < off.Step:
			one.Mark = "done"
		case n == off.Step:
			one.Mark, one.Current = "now", true
		default:
			one.Mark = "todo"
		}
	}
	p.Percent, p.Known, p.Doing = off.Percent, off.Known, "You can go on watching it."
	if off.Step < supervisor.OffFreeing {
		p.Main = []string{"keep-on"}
	}
	return true
}
