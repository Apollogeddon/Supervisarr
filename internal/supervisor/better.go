package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// A list of the titles that the user keeps and that there is a better copy of. It only looks: a swap is for
// the user to start. The searches are few, as indexers can block an address that asks too much.

const (
	// betterEvery is the least time between two searches for the list.
	betterEvery = 5 * time.Minute
	// betterAgain is when something is searched for again that hasn't changed.
	betterAgain = 30 * 24 * time.Hour
	// betterReads is how many are read in one pass to find one that needs a search.
	betterReads = 10
)

// BetterCopy is a season, or a film with season 0, that there is a better copy of.
type BetterCopy struct {
	Kind     string
	ID       int
	Title    string
	Season   int
	Swapping bool // it's being swapped already
	store.Better
}

// BetterCopies is what the looks have found so far.
type BetterCopies struct {
	Looked, Of int           // seasons and films
	Failed     int           // of those looked at
	Left       time.Duration // about how long the rest takes
	Copies     []BetterCopy
}

// season or film that is looked at.
type betterOf struct {
	kind   string
	id     int
	season int
	size   int64
	arr.Details
	goal arr.Goal
}

func (b betterOf) key() string { return fmt.Sprintf("%s/%d/%d", b.kind, b.id, b.season) }

// again is when it's due for another look.
func (b betterOf) again(last store.Better) time.Time {
	switch {
	case last.Size != b.size:
		return time.Time{}
	case last.Failed:
		return last.At.Add(retryFailed)
	}
	return last.At.Add(betterAgain)
}

// BetterCopiesOn reports whether there is a list.
func (s *Supervisor) BetterCopiesOn() bool { return s.cfg.BetterCopies }

// allKept returns everything that can be on the list.
func (s *Supervisor) allKept(ctx context.Context) (out []betterOf, err error) {
	if s.radarr != nil {
		tag, err := s.radarr.Tag(ctx, s.cfg.Watchlist.Tag)
		if err != nil {
			return nil, fmt.Errorf("radarr: %w", err)
		}
		movies, err := s.radarr.Movies(ctx)
		if err != nil {
			return nil, fmt.Errorf("radarr: %w", err)
		}
		goals, err := s.radarr.Goals(ctx)
		if err != nil {
			return nil, fmt.Errorf("radarr: %w", err)
		}
		for _, m := range movies {
			if m.HasFile && !managed(m.Tags, tag) {
				out = append(out, betterOf{kindFilm, m.ID, 0, m.Size, m.Details, goals[m.Profile]})
			}
		}
	}
	if s.sonarr != nil {
		tag, err := s.sonarr.Tag(ctx, s.cfg.Watchlist.Tag)
		if err != nil {
			return nil, fmt.Errorf("sonarr: %w", err)
		}
		shows, err := s.sonarr.Series(ctx)
		if err != nil {
			return nil, fmt.Errorf("sonarr: %w", err)
		}
		goals, err := s.sonarr.Goals(ctx)
		if err != nil {
			return nil, fmt.Errorf("sonarr: %w", err)
		}
		for _, sh := range shows {
			for _, n := range sh.Seasons {
				if n.Number > 0 && n.Statistics.Files > 0 && !managed(sh.Tags, tag) {
					out = append(out, betterOf{kindShow, sh.ID, n.Number, n.Statistics.Size, sh.Details, goals[sh.Profile]})
				}
			}
		}
	}
	return out, nil
}

// BetterCopies returns the list, with what gains the most first.
func (s *Supervisor) BetterCopies(ctx context.Context) (BetterCopies, error) {
	all, err := s.allKept(ctx)
	if err != nil {
		return BetterCopies{}, err
	}
	looks, err := s.store.Better(ctx)
	if err != nil {
		return BetterCopies{}, err
	}
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return BetterCopies{}, err
	}
	out := BetterCopies{Of: len(all)}
	for _, b := range all {
		look, ok := looks[b.key()]
		if !ok || look.Size != b.size {
			continue
		}
		out.Looked++
		if look.Failed {
			out.Failed++
		}
		if look.Found {
			r, ok := swaps[s.swapKey(s.forTitle(ctx, b.kind, b.Details), b.kind, b.id)]
			out.Copies = append(out.Copies, BetterCopy{b.kind, b.id, b.Title, b.season, ok && !r.Settled(), look})
		}
	}
	out.Left = time.Duration(out.Of-out.Looked) * max(s.cfg.Interval, betterEvery)
	slices.SortStableFunc(out.Copies, func(a, b BetterCopy) int {
		return cmp.Or(cmp.Compare(b.Score-b.HadScore, a.Score-a.HadScore), cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), cmp.Compare(a.Season, b.Season))
	})
	return out, nil
}

// lookForBetter has at most one search done for the list.
func (s *Supervisor) lookForBetter(ctx context.Context) error {
	if !s.cfg.BetterCopies || s.now().Sub(s.lookedForBetter) < betterEvery {
		return nil
	}
	all, err := s.allKept(ctx)
	if err != nil {
		return err
	}
	looks, err := s.store.Better(ctx)
	if err != nil {
		return err
	}
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return err
	}
	gone := map[string]bool{}
	for key := range looks {
		gone[key] = true
	}
	var due []betterOf
	for _, b := range all {
		delete(gone, b.key())
		_, swapping := swaps[s.swapKey(s.forTitle(ctx, b.kind, b.Details), b.kind, b.id)]
		if !swapping && !b.again(looks[b.key()]).After(s.now()) {
			due = append(due, b)
		}
	}
	for key := range gone {
		if err := s.store.DropBetter(ctx, key); err != nil {
			return err
		}
	}
	// Those that were never looked at come first.
	slices.SortStableFunc(due, func(a, b betterOf) int { return looks[a.key()].At.Compare(looks[b.key()].At) })
	for _, b := range due[:min(len(due), betterReads)] {
		look, searched, err := s.betterThan(forTheirs(s.forTitle(ctx, b.kind, b.Details), true), b)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			s.log.Warn("could not look for a better copy", "title", b.Title, "season", b.season, "err", err)
			look = store.Better{Failed: true}
		}
		look.At, look.Size = s.now(), b.size
		if err := s.store.SetBetter(ctx, b.key(), look); err != nil {
			return err
		}
		if searched {
			s.lookedForBetter = s.now()
			return nil
		}
	}
	return nil
}

// betterThan searches for a copy that is better than each file that it would replace, unless they're all as
// good as their profile asks for.
func (s *Supervisor) betterThan(ctx context.Context, b betterOf) (out store.Better, searched bool, err error) {
	p, _, err := s.picker(ctx, b.kind, b.id, ScopeSeason(b.season), 0)
	if errors.Is(err, ErrNothingToSwap) || errors.Is(err, ErrUnknownTitle) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	short := false
	for _, h := range p.have {
		if !p.first[h.ID] {
			continue
		}
		if h.download { // whatever arrives changes the size
			return out, false, nil
		}
		short = short || !b.goal.Met(h.weight, h.score)
	}
	if !short {
		return out, false, nil
	}
	if _, _, err := s.huntNow(ctx, &p); err != nil {
		return out, true, err
	}
	good, _ := p.choices()
	i := slices.IndexFunc(good, func(c Choice) bool { return p.enough(c) == 1 && p.improves(c) })
	if i < 0 {
		return out, true, nil
	}
	return p.better(good[i]), true, nil
}

// improves reports whether a choice has something better for everything that was asked for.
func (p picker) improves(c Choice) bool {
	replaced := map[int]bool{}
	for _, part := range c.Parts {
		for _, r := range part.Replaces {
			h, ok := p.of(r.ID)
			if !ok || h.download || arr.Rank(part.Release, arr.Release{Weight: h.weight, Score: h.score}) <= 0 {
				return false
			}
			replaced[r.ID] = true
		}
	}
	for id := range p.first {
		if !replaced[id] {
			return false
		}
	}
	return true
}

func (p picker) better(c Choice) store.Better {
	out := store.Better{Found: true, Title: c.Parts[0].Title, Parts: len(c.Parts), Quality: c.Parts[0].Quality.Quality.Name, NewSize: c.Size(), Score: c.Parts[0].Score}
	for _, part := range c.Parts {
		out.Score = min(out.Score, part.Score)
	}
	files := map[int]bool{}
	for _, r := range c.Replaces() {
		h, _ := p.of(r.ID)
		if out.Episodes == 0 {
			out.HadScore, out.HadQuality = h.score, h.quality.Quality.Name
		}
		out.Episodes++
		out.HadScore = min(out.HadScore, h.score)
		out.Guess = out.Guess || h.nameless
		if !files[h.file] {
			files[h.file] = true
			out.OldSize += h.size
		}
	}
	return out
}
