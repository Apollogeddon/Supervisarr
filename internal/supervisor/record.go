package supervisor

import (
	"time"

	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// recording is all that a feed is made from, to make it again without asking anybody. See TestHideAndFind.
type recording struct {
	Now     time.Time
	In      feed.Input
	Seen    map[feed.Key]taped
	Wanted  map[feed.Key]int
	Held    map[feed.Key]bool
	Kept    map[feed.Key]bool
	Marks   []store.Marked
	About   map[feed.Key]described
	Credits map[string][]feed.Key
}

type taped struct {
	Name                 string
	Year                 int
	At                   time.Time
	History, Count       int // episodes that were played, and that were watched at all
	Views, Out           int
	Each                 time.Duration
	Part, Rating         float64
	All, Watched, Played bool
	Marked               bool
}

type described struct {
	Title   feed.Title
	Similar []feed.Key
}
