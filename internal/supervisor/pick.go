package supervisor

import (
	"context"
	"maps"
	"slices"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// The user can also pick a copy of what a title waits for: when the rules like nothing that was found, someone
// has to look at it. It goes the way of a swap that has no old copy.

const (
	// pickAtOnce is how many episodes are picked for together, unless the user says so.
	pickAtOnce = 5
	// singlesOf is how many episodes of a season are each searched for too, and airingOf while it still airs, when
	// there is hardly ever a pack.
	singlesOf, airingOf = 3, 5
)

// wantedOf returns the episodes that a title waits for and that nothing is on its way for, in order. For a film
// that is one without an ID.
func (s *Supervisor) wantedOf(ctx context.Context, o copies) ([]arr.Episode, error) {
	swapping, err := s.swappingNow(ctx, o.kind, o.id)
	if err != nil {
		return nil, err
	}
	if o.kind == kindFilm {
		if m, err := s.movie(ctx, o.id); err != nil || m.HasFile || len(o.have) > 0 || swapping[0] || !m.IsAvailable {
			return nil, err
		}
		return []arr.Episode{{}}, nil
	}
	episodes := slices.SortedFunc(maps.Values(o.episodes), inOrder)
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return nil, err
	}
	var wanted []arr.Episode
	if o.theirs {
		shows, err := s.sonarr.Series(ctx)
		i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == o.id })
		if err != nil || i < 0 {
			return nil, err
		}
		missing, err := s.missing(ctx, shows[i], episodes)
		if err != nil {
			return nil, err
		}
		for _, id := range missing {
			wanted = append(wanted, o.episodes[id])
		}
	} else {
		from, err := s.upTo(ctx, o.id)
		if err != nil {
			return nil, err
		}
		had, asked, err := s.hadAndAsked(ctx, o.id)
		if err != nil {
			return nil, err
		}
		seen, err := s.seen(ctx, o.id)
		if err != nil {
			return nil, err
		}
		wanted = s.plan(episodes, had, asked, seen, from).missing
	}
	wanted = slices.DeleteFunc(wanted, func(e arr.Episode) bool { return queued.Has(e.ID) || swapping[e.ID] })
	slices.SortFunc(wanted, inOrder)
	return wanted, nil
}

// freshPicker is picker for what a title waits for.
func (s *Supervisor) freshPicker(ctx context.Context, kind string, id int, scope Scope, episode int) (picker, error) {
	o, err := s.copiesOf(ctx, kind, id)
	if err != nil {
		return picker{}, err
	}
	wanted, err := s.wantedOf(ctx, o)
	if err != nil {
		return picker{}, err
	}
	o.have = nil
	seasons, airing := map[int]bool{}, map[int]bool{}
	for _, e := range wanted {
		// Like a download, anything is better than it.
		o.have = append(o.have, held{Episode: e, download: true})
		seasons[e.Season] = true
	}
	if len(o.have) == 0 {
		return picker{}, ErrNothingToSwap
	}
	for _, e := range o.episodes {
		if e.Aired == nil || e.Aired.After(s.now().Add(-packDelay)) {
			airing[e.Season] = true
		}
	}
	switch {
	case kind == kindFilm:
		scope = ""
	case scope == "" && episode != 0:
		scope = ScopeEpisode(episode)
	case scope == "" && (len(seasons) == 1 || len(o.have) <= pickAtOnce):
		scope = ScopeShow
	case scope == "":
		scope = ScopeSeason(o.have[0].Season)
	}
	p := picker{copies: o, scope: scope, around: o.have[0], min: s.cfg.Releases.MinSeeders, partly: true, fresh: true, airing: airing}
	if p.first = o.about(scope, p.around); len(p.first) == 0 {
		return p, ErrNothingToSwap
	}
	return p, nil
}

// freshPieces returns the searches for what isn't there: for each season, and for its episodes when they are few.
func (p picker) freshPieces() []piece {
	bySeason := map[int][]piece{}
	for _, h := range p.have {
		if p.first[h.ID] {
			bySeason[h.Season] = append(bySeason[h.Season], piece{h.Season, h.ID, p.theirs})
		}
	}
	var out []piece
	for _, n := range slices.Sorted(maps.Keys(bySeason)) {
		out = append(out, piece{season: n, theirs: p.theirs})
		most := singlesOf
		if p.airing[n] {
			most = airingOf
		}
		if len(bySeason[n]) <= most {
			out = append(out, bySeason[n]...)
		}
	}
	return out
}

// apiece makes one choice out of a release for each episode, with what else there is for each. Those that the
// rules turn down only count when an episode has no other.
func (p picker) apiece() (Choice, bool) {
	out := Choice{ID: eachEpisode, Others: map[int][]Copy{}}
	left := maps.Clone(p.first)
	for _, h := range p.have {
		if !left[h.ID] {
			continue
		}
		var single []Copy
		for _, c := range p.releases {
			if !c.FullSeason && slices.ContainsFunc(c.Replaces, func(r Held) bool { return r.ID == h.ID }) &&
				!slices.ContainsFunc(c.Replaces, func(r Held) bool { return !left[r.ID] }) {
				single = append(single, c)
			}
		}
		good, turnedDown := p.ranked(single, map[int]bool{h.ID: true})
		all := slices.Concat(good, turnedDown)
		if len(all) == 0 {
			out.Missing = append(out.Missing, h.about())
			continue
		}
		for _, r := range all[0].Replaces {
			delete(left, r.ID)
		}
		// One with fewer or more episodes would leave a gap, or clash with the next.
		all = slices.DeleteFunc(all, func(c Copy) bool { return !slices.Equal(c.Replaces, all[0].Replaces) })
		out.Parts, out.Others[all[0].Replaces[0].ID] = append(out.Parts, all[0]), all[:min(len(all), maxChoices)]
		for _, why := range all[0].why {
			if !slices.Contains(out.Against, why) {
				out.Against = append(out.Against, why)
			}
		}
	}
	return out, len(out.Parts) > 1
}

// lacking returns what was asked for and isn't in a release.
func (p picker) lacking(c Copy) (out []Held) {
	for _, h := range p.have {
		if p.first[h.ID] && !slices.ContainsFunc(c.Replaces, func(r Held) bool { return r.ID == h.ID }) {
			out = append(out, h.about())
		}
	}
	return out
}

// OfferPick is OfferSwap for what a title waits for.
func (s *Supervisor) OfferPick(ctx context.Context, kind string, id int, scope Scope, episode int) (Offered, error) {
	out := Offered{DryRun: s.cfg.DryRun, Fresh: true, Around: episode}
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return out, err
	}
	p, err := s.freshPicker(ctx, kind, id, scope, episode)
	if err != nil {
		return out, err
	}
	out.TitleStatus = TitleStatus{Kind: kind, ID: id, Title: p.Title}
	out.Scope, out.Current = p.scope, p.around.about()
	for _, h := range p.have {
		out.Have = append(out.Have, h.about())
		if p.first[h.ID] {
			out.About = append(out.About, h.about())
		}
	}
	return out, s.offer(forTheirs(ctx, p.theirs), &p, &out)
}

// Pick gets a copy that was found of what a title waits for.
func (s *Supervisor) Pick(ctx context.Context, kind string, id int, pick Picked) error {
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	p, err := s.freshPicker(ctx, kind, id, pick.Scope, pick.Episode)
	if err != nil {
		return err
	}
	c, err := s.chosen(ctx, &p, pick)
	if err != nil {
		return err
	}
	return s.startSwap(ctx, p, c, false)
}

// acts is what the end of a swap is recorded as.
func acts(r store.Replacing) (moved, stopped, failed string) {
	if r.Fresh {
		return "get picked", "stop picked", "not get picked"
	}
	return "replace", "stop swap", "not swap"
}

// wholeFirst puts the choices with everything that was asked for before the others.
func wholeFirst(all []Choice) {
	slices.SortStableFunc(all, func(a, b Choice) int { return rankOf(len(a.Missing) == 0) - rankOf(len(b.Missing) == 0) })
}
