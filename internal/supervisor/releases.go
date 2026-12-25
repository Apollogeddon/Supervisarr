package supervisor

import (
	"cmp"
	"slices"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

// rank returns the approved releases, best first: those with enough seeders in the app's own order
// (quality, then score), then the rest by seeders. The apps only use seeders to break ties.
func rank(releases []arr.Release, minSeeders int) []arr.Release {
	var seeded, weak []arr.Release
	for _, r := range releases {
		switch {
		case !r.Approved:
		case r.Seeders >= minSeeders:
			seeded = append(seeded, r)
		default:
			weak = append(weak, r)
		}
	}
	slices.SortStableFunc(weak, func(a, b arr.Release) int { return cmp.Compare(b.Seeders, a.Seeders) })
	return append(seeded, weak...)
}

// season is what a choice of releases for one season depends on.
type season struct {
	wanted  map[int]bool // episodes to get
	deleted map[int]bool // episodes the user deleted, which must not come back
	packs   bool         // whether a season pack is worth its size
}

// next returns the best release for the episodes still left to cover, leaving out those in failed.
func (s season) next(ranked []arr.Release, left map[int]bool, minSeeders int, failed map[string]bool) (arr.Release, bool) {
	fits := func(r arr.Release) bool {
		if failed[r.GUID] || r.FullSeason && !s.packs {
			return false
		}
		useful := false
		for _, e := range r.Episodes {
			// Skip a release that repeats an episode grabbed here, or brings back a deleted one.
			if s.deleted[e.ID] || s.wanted[e.ID] && !left[e.ID] {
				return false
			}
			useful = useful || left[e.ID]
		}
		return useful
	}
	// A well-seeded pack covers everything at once, so it goes before single episodes.
	for _, r := range ranked {
		if r.FullSeason && r.Seeders >= minSeeders && fits(r) {
			return r, true
		}
	}
	for _, r := range ranked {
		if fits(r) {
			return r, true
		}
	}
	return arr.Release{}, false
}
