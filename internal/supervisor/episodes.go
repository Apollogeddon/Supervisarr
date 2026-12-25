package supervisor

import (
	"cmp"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
)

// plan is what to get for a show.
type plan struct {
	missing []arr.Episode // in the order they're watched
	deleted map[int]bool
	aired   map[int]int // aired episodes by season
}

// planEpisodes picks the episodes a show should have and lacks. Stream mode wants every one, as
// it only costs space for what is watched; download mode wants the first few that the user hasn't
// deleted. Specials are left out. had holds the episodes that ever had a file.
func planEpisodes(episodes []arr.Episode, had map[int]bool, mode config.Mode, ahead int, now time.Time) plan {
	p := plan{deleted: map[int]bool{}, aired: map[int]int{}}
	var keep []arr.Episode
	for _, e := range episodes {
		if e.Season == 0 || e.Aired == nil || e.Aired.After(now) {
			continue
		}
		p.aired[e.Season]++
		if !e.HasFile && had[e.ID] {
			p.deleted[e.ID] = true
			continue
		}
		keep = append(keep, e)
	}
	slices.SortFunc(keep, func(a, b arr.Episode) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Number, b.Number))
	})
	if mode == config.Download && len(keep) > ahead {
		keep = keep[:ahead]
	}
	for _, e := range keep {
		if !e.HasFile {
			p.missing = append(p.missing, e)
		}
	}
	return p
}
