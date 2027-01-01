package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// A list of the downloads and the streams that there is a better copy of. It only looks: a swap is for
// the user to start. The searches are few, as indexers can block an address that asks too much.

const (
	// betterEvery is the least time between two searches for the list.
	betterEvery = 5 * time.Minute
	// betterAgain is when something is searched for again that hasn't changed.
	betterAgain = 30 * 24 * time.Hour
	// betterBack is the least wait before one is searched for again that an indexer was off for. Some go on and
	// off all day.
	betterBack = 24 * time.Hour
	// manyFails is as good as a day's wait.
	manyFails = 5
	// betterReads is how many are read in one pass to find one that needs a search.
	betterReads = 10
)

// BetterCopy is a season, or a film with season 0, that there is a better copy of.
type BetterCopy struct {
	Kind     string
	ID       int
	Title    string
	Season   int  // the first of a pack for several, which has Seasons
	Whole    bool // that is all of the show
	Stream   bool // it takes no space
	Swapping bool // it's being swapped already
	store.Better
}

// BetterCopies is what the looks have found so far.
type BetterCopies struct {
	Looked, Of int           // seasons and films
	Failed     int           // of those looked at
	Partly     int           // of those looked at, while an indexer was off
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
	goal    arr.Goal
	rules   string // that the app compares by
	managed bool   // it's from the watchlist
	stream  bool   // it takes no space
	profile int
	sizes   map[int]int64 // of every season of a show that can be on the list
}

func (b betterOf) key() string { return fmt.Sprintf("%s/%d/%d", b.kind, b.id, b.season) }

// holds reports whether a look still says something: neither the files nor the rules changed since.
func (b betterOf) holds(last store.Better) bool { return last.Size == b.size && last.Rules == b.rules }

// stillHas reports whether the seasons that a pack was found for are as they were.
func (b betterOf) stillHas(pack store.Better) bool {
	var size int64
	for _, n := range pack.Seasons {
		if b.sizes[n] == 0 {
			return false
		}
		size += b.sizes[n]
	}
	return size == pack.Size
}

// again is when it's due for another look, with the indexers that are off now.
func (b betterOf) again(last store.Better, off []string) time.Time {
	switch {
	case !b.holds(last):
		return time.Time{}
	case last.Failed:
		// An app that restarts is back soon. After that, each try waits four times as long, for a day at most.
		wait := retryFailed
		for range last.Fails - 1 {
			wait = min(4*wait, betterBack)
		}
		return last.At.Add(wait)
	case slices.ContainsFunc(last.Without, func(name string) bool { return !slices.Contains(off, name) }):
		return last.At.Add(betterBack)
	}
	return last.At.Add(betterAgain)
}

// BetterCopiesOn reports whether there is a list.
func (s *Supervisor) BetterCopiesOn() bool { return s.cfg.BetterCopies }

// comparable returns everything that can be on the list. What was watched already isn't.
func (s *Supervisor) comparable(ctx context.Context) (out []betterOf, err error) {
	if s.radarr != nil {
		tag, err := s.radarr.Tag(ctx, s.cfg.Watchlist.Tag)
		if err != nil {
			return nil, fmt.Errorf("radarr: %w", err)
		}
		movies, err := s.radarr.Movies(ctx)
		if err != nil {
			return nil, fmt.Errorf("radarr: %w", err)
		}
		profiles, err := s.radarr.Profiles(ctx)
		if err != nil {
			return nil, fmt.Errorf("radarr: %w", err)
		}
		goals := profiles.Goals()
		for _, m := range movies {
			if m.HasFile {
				out = append(out, betterOf{kindFilm, m.ID, 0, m.Size, m.Details, goals[m.Profile], s.betterRules(profiles, m.Profile), managed(m.Tags, tag), s.isStream(m.Tags, tag), m.Profile, nil})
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
		profiles, err := s.sonarr.Profiles(ctx)
		if err != nil {
			return nil, fmt.Errorf("sonarr: %w", err)
		}
		goals := profiles.Goals()
		for _, sh := range shows {
			first, ours, rules := 1, managed(sh.Tags, tag), s.betterRules(profiles, sh.Profile)
			if ours {
				at, err := s.upTo(s.forTitle(ctx, kindShow, sh.Details), sh.ID)
				if err != nil {
					return nil, err
				}
				first = max(first, at.Season)
			}
			sizes := map[int]int64{}
			for _, n := range sh.Seasons {
				if n.Number >= first && n.Statistics.Files > 0 {
					out = append(out, betterOf{kindShow, sh.ID, n.Number, n.Statistics.Size, sh.Details, goals[sh.Profile], rules, ours, s.isStream(sh.Tags, tag), sh.Profile, sizes})
					sizes[n.Number] = n.Statistics.Size
				}
			}
		}
	}
	return out, nil
}

// isStream reports whether a title is streamed.
func (s *Supervisor) isStream(tags []int, tag int) bool {
	return managed(tags, tag) && s.cfg.Watchlist.Mode == config.Stream
}

// BetterCopies returns the list, with what gains the most first.
func (s *Supervisor) BetterCopies(ctx context.Context) (BetterCopies, error) {
	all, err := s.comparable(ctx)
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
	found, wide := map[int]map[int]store.Better{}, map[int][]BetterCopy{}
	for _, b := range all {
		look, ok := looks[b.key()]
		if !ok || !b.holds(look) {
			continue
		}
		out.Looked++
		if look.Failed {
			out.Failed++
		}
		if len(look.Without) > 0 {
			out.Partly++
		}
		if !look.Found && look.Wide == nil {
			continue
		}
		r, ok := swaps[s.swapKey(s.forTitle(ctx, b.kind, b.Details), b.kind, b.id)]
		one := BetterCopy{Kind: b.kind, ID: b.id, Title: b.Title, Season: b.season, Stream: b.stream, Swapping: ok && !r.Settled(), Better: look}
		if look.Found {
			out.Copies = append(out.Copies, one)
			if b.kind == kindShow {
				if found[b.id] == nil {
					found[b.id] = map[int]store.Better{}
				}
				found[b.id][b.season] = look
			}
		}
		if look.Wide != nil && b.stillHas(*look.Wide) {
			one.Better, one.Whole = *look.Wide, len(look.Wide.Seasons) == len(b.sizes)
			wide[b.id] = append(wide[b.id], one)
		}
	}
	for id, packs := range wide {
		slices.SortStableFunc(packs, func(a, b BetterCopy) int {
			return rankOf(beatsLook(a.Better, b.Better)) - rankOf(beatsLook(b.Better, a.Better))
		})
		taken := map[int]bool{}
		for _, pack := range packs {
			// Separate seasons win when one of them is better, as the pack would take its place.
			if slices.ContainsFunc(pack.Seasons, func(n int) bool {
				own, ok := found[id][n]
				return taken[n] || ok && !own.Speaks && beatsLook(own, store.Better{Weight: pack.Weight, Score: pack.Score, Speaks: pack.Speaks})
			}) {
				continue
			}
			for _, n := range pack.Seasons {
				taken[n] = true
			}
			out.Copies = slices.DeleteFunc(out.Copies, func(c BetterCopy) bool {
				return c.Kind == kindShow && c.ID == id && c.Seasons == nil && taken[c.Season] && (pack.Speaks || !c.Speaks)
			})
			out.Copies = append(out.Copies, pack)
		}
	}
	out.Left = time.Duration(out.Of-out.Looked) * max(s.cfg.Interval, betterEvery)
	slices.SortStableFunc(out.Copies, func(a, b BetterCopy) int {
		return cmp.Or(cmp.Compare(b.Gain, a.Gain), cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), cmp.Compare(a.Season, b.Season))
	})
	return out, nil
}

// lookForBetter has at most one search done for the list.
func (s *Supervisor) lookForBetter(ctx context.Context) error {
	if !s.cfg.BetterCopies || s.now().Sub(s.lookedForBetter) < betterEvery {
		return nil
	}
	all, err := s.comparable(ctx)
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
	off := map[string][]string{}
	for kind, app := range s.apps() {
		if off[kind], err = app.Off(ctx); err != nil {
			return err
		}
	}
	gone := map[string]bool{}
	for key := range looks {
		gone[key] = true
	}
	var due []betterOf
	for _, b := range all {
		delete(gone, b.key())
		_, swapping := swaps[s.swapKey(s.forTitle(ctx, b.kind, b.Details), b.kind, b.id)]
		if !swapping && !b.again(looks[b.key()], off[b.kind]).After(s.now()) {
			due = append(due, b)
		}
	}
	for key := range gone {
		if err := s.store.DropBetter(ctx, key); err != nil {
			return err
		}
	}
	// Those that were never looked at come first, and downloads before streams, which had the best there was.
	slices.SortStableFunc(due, func(a, b betterOf) int {
		return cmp.Or(looks[a.key()].At.Compare(looks[b.key()].At), rankOf(!a.managed)-rankOf(!b.managed))
	})
	for _, b := range due[:min(len(due), betterReads)] {
		look, got, searched, err := s.betterThan(forTheirs(s.forTitle(ctx, b.kind, b.Details), !b.managed), b, looks[b.key()])
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			s.log.Warn("could not look for a better copy", "title", b.Title, "season", b.season, "err", err)
			look = store.Better{Failed: true, Fails: 1}
			if last := looks[b.key()]; last.Failed && b.holds(last) {
				look.Fails = min(max(last.Fails, 1)+1, manyFails)
			}
			if errors.Is(err, arr.ErrTooSlow) {
				look.Fails = manyFails
			}
		}
		if look.At.IsZero() {
			look.At = s.now()
		}
		look.Size, look.Rules = b.size, b.rules
		if searched {
			look.Without = off[b.kind]
			// The search itself can have an indexer switched off.
			if now, err := s.apps()[b.kind].Off(ctx); err == nil {
				look.Without = slices.Compact(slices.Sorted(slices.Values(slices.Concat(look.Without, now))))
			}
		}
		if err := s.store.SetBetter(ctx, b.key(), look); err != nil {
			return err
		}
		if got != nil {
			if err := s.keepResults(ctx, b, look, got); err != nil {
				s.log.Warn("could not keep what a search found", "title", b.Title, "season", b.season, "err", err)
			}
		}
		if searched {
			s.lookedForBetter = s.now()
			return nil
		}
	}
	return nil
}

// apps returns the apps that are set up, by the kind of title that they have.
func (s *Supervisor) apps() map[string]*arr.Client {
	out := map[string]*arr.Client{}
	if s.radarr != nil {
		out[kindFilm] = &s.radarr.Client
	}
	if s.sonarr != nil {
		out[kindShow] = &s.sonarr.Client
	}
	return out
}

// betterHow changes when copies are compared in another way, so that the looks from before are done again.
const betterHow = "3"

// betterRules is what a copy is compared by: the profile, and the languages that are wanted.
func (s *Supervisor) betterRules(p arr.Profiles, id int) string {
	return fmt.Sprint(betterHow, " ", p.Rules(id), " ", s.cfg.Languages, " ", s.cfg.BetterCopiesGain)
}

// betterThan searches for a copy that is better than each file that it would replace, unless they're all as
// good as their profile asks for. It returns what it found too, unless it went by an earlier search.
func (s *Supervisor) betterThan(ctx context.Context, b betterOf, last store.Better) (out store.Better, got []found, searched bool, err error) {
	p, _, err := s.picker(ctx, b.kind, b.id, ScopeSeason(b.season), 0)
	if errors.Is(err, ErrNothingToSwap) || errors.Is(err, ErrUnknownTitle) {
		return out, nil, false, nil
	}
	if err != nil {
		return out, nil, false, err
	}
	p.wanted = s.cfg.Languages.Of(p.Language.Name)
	rating := p.ratedNow(b.season)
	defer func() { out.Rated = rating }()
	short := false
	for _, h := range p.have {
		if !p.first[h.ID] {
			continue
		}
		if h.download { // whatever arrives changes the size
			return out, nil, false, nil
		}
		short = short || !b.goal.Met(h.weight, h.score) || p.short(h)
	}
	if !short {
		return out, nil, false, nil
	}
	all, before, err := s.results(ctx, b, last)
	if err != nil {
		return out, nil, false, err
	}
	if before == nil {
		searched = true
		if all, err = s.huntAll(ctx, p); err != nil {
			return out, nil, true, err
		}
		got = all
	} else {
		defer func() { out.At, out.Without = before.At, before.Without }()
	}
	wide := p
	if err := s.offers(ctx, &p, all); err != nil {
		return out, nil, searched, err
	}
	out = s.pick(p, b, func(c Choice) bool {
		return !slices.ContainsFunc(c.Parts, func(r Copy) bool { return p.reaches(r.Release, b) })
	})
	tried := map[Scope]bool{}
	for _, f := range all {
		seasons := p.seasonsOf(f.Release, b)
		wide.scope = ScopeSeasons(seasons)
		if len(seasons) < 2 || tried[wide.scope] {
			continue
		}
		tried[wide.scope] = true
		wide.first, wide.releases = wide.about(wide.scope, wide.around), nil
		if err := s.offers(ctx, &wide, all); err != nil {
			return out, nil, searched, err
		}
		found := s.pick(wide, b, Choice.Single)
		if !found.Found || out.Wide != nil && !beatsLook(found, *out.Wide) {
			continue
		}
		found.Seasons = seasons
		for _, n := range seasons {
			found.Size += b.sizes[n]
		}
		out.Wide = &found
	}
	return out, got, searched, nil
}

// seasonsOf returns the seasons in a release that can be on the list too.
func (p picker) seasonsOf(r arr.Release, b betterOf) []int {
	in := map[int]bool{}
	for _, e := range r.Episodes {
		if n := p.episodes[e.ID].Season; b.sizes[n] > 0 {
			in[n] = true
		}
	}
	return slices.Sorted(maps.Keys(in))
}

// reaches reports whether a release is more than what is asked for: it has another season of the user's, or for a
// download any other, as all of it takes space.
func (p picker) reaches(r arr.Release, b betterOf) bool {
	return len(p.seasonsOf(r, b)) > 1 || !b.stream && slices.ContainsFunc(r.Episodes, func(e struct {
		ID int `json:"id"`
	},
	) bool {
		n := p.episodes[e.ID].Season
		return n > 0 && n != b.season
	})
}

// pick returns the first choice that is worth listing.
func (s *Supervisor) pick(p picker, b betterOf, fits func(Choice) bool) store.Better {
	good, _ := p.choices()
	for _, c := range good {
		if p.enough(c) < 1 || !fits(c) || p.same(c) {
			continue
		}
		out := p.better(c)
		if p.improves(c) && s.worth(p, c, out, b.stream) {
			return out
		}
		if out.Speaks = p.speaksBetter(c); out.Speaks {
			return out
		}
	}
	return store.Better{}
}

// worth reports whether a copy gains enough. One of a better quality always does.
func (s *Supervisor) worth(p picker, c Choice, b store.Better, stream bool) bool {
	sharper, least := 0, s.cfg.BetterCopiesGain
	for _, part := range c.Parts {
		for _, r := range part.Replaces {
			if h, ok := p.of(r.ID); ok && part.Weight/100 > h.weight/100 {
				sharper++
			}
		}
	}
	if !stream && b.OldSize > 0 && b.NewSize >= 2*b.OldSize {
		least *= 2
	}
	return 2*sharper > b.Episodes || b.Gain >= least
}

// same reports whether a choice looks like what the user has already, of which the app lost the name: it's by the same
// group and just as big.
func (p picker) same(c Choice) bool {
	files := map[int]bool{}
	var size int64
	for _, part := range c.Parts {
		words := strings.FieldsFunc(strings.ToLower(part.Title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		for _, r := range part.Replaces {
			h, ok := p.of(r.ID)
			if !ok || h.named || h.group == "" || !slices.Contains(words, strings.ToLower(h.group)) {
				return false
			}
			if !files[h.file] {
				files[h.file] = true
				size += h.size
			}
		}
	}
	off := c.Size() - size
	return max(off, -off)*20 <= size // the indexers round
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
	out := store.Better{Found: true, Title: c.Parts[0].Title, Parts: len(c.Parts), Quality: c.Parts[0].Quality.Quality.Name, NewSize: c.Size(), Score: c.Parts[0].Score, Weight: c.worst().Weight, Languages: c.Changes()}
	for _, part := range c.Parts {
		out.Score = min(out.Score, part.Score)
		for _, r := range part.Replaces {
			h, _ := p.of(r.ID)
			out.Gain += part.Score - h.score
			out.Guess = out.Guess || h.nameless || h.unrated && part.Score > h.score
		}
	}
	files := map[int]bool{}
	for _, r := range c.Replaces() {
		h, _ := p.of(r.ID)
		if out.Episodes == 0 {
			out.HadScore, out.HadQuality = h.score, h.called
		}
		out.Episodes++
		out.HadScore = min(out.HadScore, h.score)
		if !files[h.file] {
			files[h.file] = true
			out.OldSize += h.size
		}
	}
	out.Gain = int(math.Round(float64(out.Gain) / float64(max(out.Episodes, 1))))
	return out
}

// beatsLook reports whether what one look found is better than what another did.
func beatsLook(a, b store.Better) bool {
	if a.Speaks != b.Speaks {
		return b.Speaks
	}
	return cmp.Or(arr.Rank(arr.Release{Weight: a.Weight, Score: a.Score}, arr.Release{Weight: b.Weight, Score: b.Score}), len(a.Seasons)-len(b.Seasons)) > 0
}
