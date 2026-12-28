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

// turn shows how a title goes from being kept to being a stream, if it does, and leaves out what doesn't hold while
// its app is told to look elsewhere, and the buttons that would get in the way.
func (p *titlePage) turn(off *supervisor.Off) bool {
	if off == nil || off.Why != "" {
		return false
	}
	p.Turning, p.Known, p.Erase, p.Badges = true, false, nil, nil
	p.CanSwap, p.OtherCopy, p.Waiting, p.Swap = false, false, nil, nil
	p.Seasons, p.Key, p.Starts, p.Rest, p.Facts = nil, nil, nil, "", nil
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
