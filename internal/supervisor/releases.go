package supervisor

import (
	"cmp"
	"maps"
	"slices"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

// rank returns the approved releases, best first: those with enough seeders by quality, then score, then
// in the app's own order, and the rest by seeders. The apps put any repack first, and only use seeders to break ties.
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
	slices.SortStableFunc(seeded, func(a, b arr.Release) int { return arr.Rank(b, a) })
	slices.SortStableFunc(weak, func(a, b arr.Release) int { return cmp.Compare(b.Seeders, a.Seeders) })
	return append(seeded, weak...)
}

// season is what a choice of releases for one season depends on.
type season struct {
	wanted   map[int]bool           // episodes to get
	deleted  map[int]bool           // episodes the user deleted, which must not come back
	packs    bool                   // whether a season pack is worth its size
	need     map[int]bool           // the whole show's episodes that are still to get, which series packs can cover
	part     bool                   // whether a season pack has episodes that aren't wanted, or not yet
	settled  bool                   // whether such a pack is no longer a last resort, as single episodes won't do
	choosy   bool                   // whether to wait for better than such a pack with too few seeders
	choose   bool                   // whether only the wanted files of a pack are taken, so that one costs nothing extra
	packOnly bool                   // whether single episodes won't do, as the season is over and packs of it can be had
	min      int                    // how many seeders are enough
	whole    bool                   // whether to search for the season before its episodes
	found    map[string]arr.Release // the series packs that this pass found for the show, by GUID
	unheard  map[int]bool           // episodes whose release may be on its way
}

// withPacks adds the series packs found for other seasons, as a search for season 2 often misses a
// pack named S01-S04. It also notes the new ones.
func (s season) withPacks(releases []arr.Release) []arr.Release {
	here := map[string]bool{}
	for _, r := range releases {
		here[r.GUID] = true
		if r.SeriesPack() {
			s.found[r.GUID] = r
		}
	}
	for _, guid := range slices.Sorted(maps.Keys(s.found)) {
		if !here[guid] {
			releases = append(releases, s.found[guid])
		}
	}
	return releases
}

// neededFrom returns the episodes that a series pack is still needed for, and whether that is all of it.
func (s season) neededFrom(r arr.Release) (needed []int, all bool) {
	for _, id := range r.Wanted {
		if s.need[id] {
			needed = append(needed, id)
		}
	}
	return needed, len(needed) == len(r.Episodes)
}

// fits reports whether a release has any of the episodes in left, and nothing it shouldn't.
func (s season) fits(r arr.Release, left map[int]bool) bool {
	if r.Wanted != nil {
		needed, _ := s.neededFrom(r)
		return slices.ContainsFunc(needed, func(id int) bool { return left[id] })
	}
	if r.FullSeason && !s.packs {
		return false
	}
	if s.packOnly && len(r.Episodes) < 2 {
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

// spare reports whether a release is a last resort, as a pack with episodes that aren't needed is,
// though still better than a release that hardly anyone has.
func (s season) spare(r arr.Release) bool {
	return !s.settled && !s.packOnly && s.extra(r) && !s.chosen(r)
}

// chosen reports whether a release is a well-seeded pack that only the wanted files are taken from.
func (s season) chosen(r arr.Release) bool {
	return s.choose && r.Wanted != nil && r.Seeders >= s.min
}

// packsFirst puts the well-seeded packs before the other releases: those with every episode in left
// first, then by quality, score and seeders. Sonarr's own order also goes by how much a pack holds,
// and has no place for those that another season's search found.
func (s season) packsFirst(ranked []arr.Release, left map[int]bool) []arr.Release {
	var packs, others []arr.Release
	for _, r := range ranked {
		if r.FullSeason && r.Seeders >= s.min {
			packs = append(packs, r)
		} else {
			others = append(others, r)
		}
	}
	all := func(r arr.Release) int {
		has := 0
		for _, id := range s.gets(r) {
			if left[id] {
				has++
			}
		}
		if has == len(left) {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(packs, func(a, b arr.Release) int { return cmp.Or(cmp.Compare(all(b), all(a)), betterFirst(a, b)) })
	return append(packs, others...)
}

// betterFirst sorts releases by quality, then score, then seeders.
func betterFirst(a, b arr.Release) int {
	return cmp.Or(arr.Rank(b, a), cmp.Compare(b.Seeders, a.Seeders))
}

// gets returns the episodes that a release would bring.
func (s season) gets(r arr.Release) []int {
	if r.Wanted != nil {
		needed, _ := s.neededFrom(r)
		return needed
	}
	ids := make([]int, 0, len(r.Episodes))
	for _, e := range r.Episodes {
		ids = append(ids, e.ID)
	}
	return ids
}

// extra reports whether a release is a pack with episodes that aren't needed.
func (s season) extra(r arr.Release) bool {
	if r.Wanted == nil {
		return r.FullSeason && s.part
	}
	_, all := s.neededFrom(r)
	return !all
}

// needsSpare reports whether some of the episodes in left have nothing better than a spare pack.
func (s season) needsSpare(releases []arr.Release, left map[int]bool, minSeeders int) bool {
	return !s.covered(releases, left, minSeeders) && slices.ContainsFunc(releases, func(r arr.Release) bool {
		return r.Approved && s.spare(r) && s.fits(r, left)
	})
}

// disliked reports whether some of the episodes in left have no release with enough seeders but single
// ones that the app scores below zero, such as a dub. A search for the episode itself may find better.
func (s season) disliked(releases []arr.Release, left map[int]bool, minSeeders int) bool {
	bad := func(r arr.Release) bool { return r.Score < 0 && !r.FullSeason && r.Wanted == nil }
	liked := slices.DeleteFunc(slices.Clone(releases), bad)
	return !s.covered(liked, left, minSeeders) && slices.ContainsFunc(releases, func(r arr.Release) bool {
		return r.Approved && bad(r) && s.fits(r, left)
	})
}

// covered reports whether releases with enough seeders have every episode in left without a spare pack.
func (s season) covered(releases []arr.Release, left map[int]bool, minSeeders int) bool {
	has := map[int]bool{}
	for _, r := range releases {
		if r.Approved && r.Seeders >= minSeeders && !s.spare(r) && s.fits(r, left) {
			for _, id := range s.gets(r) {
				has[id] = true
			}
		}
	}
	for id := range left {
		if !has[id] {
			return false
		}
	}
	return true
}

// next returns the best release for the episodes still left to cover, leaving out those in failed.
func (s season) next(ranked []arr.Release, left map[int]bool, minSeeders int, failed map[string]bool) (arr.Release, bool) {
	seeded := func(r arr.Release) bool { return r.Seeders >= minSeeders }
	for _, good := range []func(arr.Release) bool{
		// A well-seeded pack covers everything at once, so it goes before single episodes.
		func(r arr.Release) bool { return r.FullSeason && seeded(r) && !s.spare(r) },
		func(r arr.Release) bool { return seeded(r) && !s.spare(r) },
		func(r arr.Release) bool { return seeded(r) || !s.extra(r) },
		func(arr.Release) bool { return !s.choosy },
	} {
		for _, r := range ranked {
			if good(r) && !failed[r.GUID] && s.fits(r, left) {
				if r.Wanted != nil {
					r.Wanted, _ = s.neededFrom(r)
				}
				return r, true
			}
		}
	}
	return arr.Release{}, false
}
