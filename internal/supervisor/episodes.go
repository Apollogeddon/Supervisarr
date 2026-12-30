package supervisor

import (
	"cmp"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// plan is what to get for a show.
type plan struct {
	missing []arr.Episode // the next few in the order they're watched, then the others that were asked for
	extra   map[int]bool  // the missing ones that aren't among the next few
	deleted map[int]bool  // or watched, and so not wanted either
	aired   map[int]int   // aired episodes by season
	airing  map[int]bool  // seasons with an episode to come, or one that is newer than packDelay
}

// packDelay is how long after its last episode a season still counts as airing, as it takes a while
// for someone to share all of it at once.
const packDelay = 14 * 24 * time.Hour

// planEpisodes picks the episodes a show should have and lacks: the next few after where the user is
// up to that they haven't deleted, or every one when ahead is 0. Those that they asked for come on
// top of that. Specials are left out, and so are those in seen. had holds the episodes that ever had a file.
func planEpisodes(episodes []arr.Episode, had map[int]bool, asked map[int]time.Time, seen map[int]bool, from store.Place, ahead int, now time.Time) plan {
	p := plan{extra: map[int]bool{}, deleted: map[int]bool{}, aired: map[int]int{}, airing: map[int]bool{}}
	var keep, rest []arr.Episode
	for _, e := range episodes {
		if e.Aired == nil || e.Aired.After(now.Add(-packDelay)) {
			p.airing[e.Season] = true
		}
		if e.Aired == nil || e.Aired.After(now) {
			continue
		}
		if e.Season == 0 {
			continue
		}
		p.aired[e.Season]++
		if !e.HasFile && (had[e.ID] || seen[e.ID]) {
			p.deleted[e.ID] = true
			continue
		}
		if seen[e.ID] {
			continue
		}
		if ahead > 0 && from.Past(e.Season, e.Number) {
			rest = append(rest, e)
			continue
		}
		keep = append(keep, e)
	}
	slices.SortFunc(keep, inOrder)
	if ahead > 0 && len(keep) > ahead {
		rest = append(rest, keep[ahead:]...)
		keep = keep[:ahead]
	}
	slices.SortFunc(rest, inOrder)
	for _, e := range keep {
		if !e.HasFile {
			p.missing = append(p.missing, e)
		}
	}
	for _, e := range rest {
		if _, ok := asked[e.ID]; ok && !e.HasFile {
			p.missing = append(p.missing, e)
			p.extra[e.ID] = true
		}
	}
	return p
}

// inOrder sorts episodes the way they're watched.
func inOrder(a, b arr.Episode) int {
	return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Number, b.Number))
}
