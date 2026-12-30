package supervisor

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/lang"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// What the user can swap a title to: which episodes it's about, and which releases have those. Releases
// are ranked as when a title is fetched.

// maxChoices is how many copies are offered of those that the rules like, and of the others.
const maxChoices = 12

// maxFresh is maxChoices for what a title waits for, where one can be of a single episode.
const maxFresh = 24

// Scope is what the user has replaced: "" for what the rules suggest, ScopeShow, or one of the others with a
// number. Films only have the first.
type Scope string

// ScopeShow is all of a show. ScopeSeason and ScopeEpisode are parts of it.
const ScopeShow Scope = "show"

const (
	scopeSeason  = "season/"  // and its number
	scopeSeasons = "seasons/" // and their numbers, with commas
	scopeEpisode = "episode/" // and its ID

	// The IDs of the choices that have several releases, and what those of the others start with.
	eachSeason    = "seasons"
	eachEpisode   = "episodes"
	mixed         = "mix"
	releasePrefix = "r-"
)

// ScopeSeason is one season.
func ScopeSeason(n int) Scope { return Scope(scopeSeason + strconv.Itoa(n)) }

// ScopeSeasons is several seasons.
func ScopeSeasons(all []int) Scope {
	var out []string
	for _, n := range all {
		out = append(out, strconv.Itoa(n))
	}
	return Scope(scopeSeasons + strings.Join(out, ","))
}

// Seasons returns the seasons of a scope that is several.
func (c Scope) Seasons() (out []int) {
	text, ok := strings.CutPrefix(string(c), scopeSeasons)
	if !ok {
		return nil
	}
	for one := range strings.SplitSeq(text, ",") {
		if n, err := strconv.Atoi(one); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// ScopeEpisode is one episode, by its ID.
func ScopeEpisode(id int) Scope { return Scope(scopeEpisode + strconv.Itoa(id)) }

func (c Scope) number(prefix string) (int, bool) {
	text, ok := strings.CutPrefix(string(c), prefix)
	n, err := strconv.Atoi(text)
	return n, ok && err == nil
}

// Held is an episode that the user has, or the film with zeroes. Size and Quality are of its file, if it has one.
type Held struct {
	ID, Season, Number int
	Download           bool
	Quality            string
	Size               int64
	From               string // the hash of the torrent, in lower case
}

// Copy is one release, and what it takes the place of.
type Copy struct {
	arr.Release
	ID       string
	Replaces []Held
	Has      []arr.Episode // every episode of a show in it
	// Speaks and Changes are only there when the user wants some languages.
	Speaks  lang.Tracks
	Changes []lang.Change
	why     []string
	season  int // that it was found in a search for, or 0
	episode int // likewise
}

// Against returns the rules that turn it down.
func (c Copy) Against() []string { return c.why }

// Choice is something that the user can swap to.
type Choice struct {
	ID      string
	Parts   []Copy
	Against []string       // the rules that turn it down
	Stays   []Held         // what it has too, but no better than the user's
	Missing []Held         // what it doesn't have of what was asked for
	Others  map[int][]Copy // what else there is for each part, by what Key says
}

// Each reports whether it's a pack for each season.
func (c Choice) Each() bool { return c.ID == eachSeason }

// Single reports whether it's one release.
func (c Choice) Single() bool { return strings.HasPrefix(c.ID, releasePrefix) }

// Episodes reports whether it's a release for each episode.
func (c Choice) Episodes() bool { return c.ID == eachEpisode }

// Key is what a part goes by in Others: its season, or the ID of its first episode.
func (c Choice) Key(part Copy) int {
	if c.Episodes() {
		return part.Replaces[0].ID
	}
	return part.Replaces[0].Season
}

// Replaces returns everything that it takes the place of, in order.
func (c Choice) Replaces() []Held {
	var out []Held
	for _, p := range c.Parts {
		out = append(out, p.Replaces...)
	}
	slices.SortFunc(out, func(a, b Held) int { return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Number, b.Number)) })
	return out
}

// Size returns how much it is to download.
func (c Choice) Size() (total int64) {
	for _, p := range c.Parts {
		total += p.Size
	}
	return total
}

func (h held) about() Held {
	return Held{h.ID, h.Season, h.Number, h.download, cmp.Or(h.called, h.quality.Quality.Name), h.size, strings.ToLower(h.from.Hash)}
}

// recorded matches the releases that were recorded off a screen or leaked, which nobody should end up with.
var recorded = regexp.MustCompile(`(?i)\b(cam|camrip|hdcam|hqcam|telesync|hdts|telecine|hdtc|workprint|pdvd|predvd(rip)?)\b`)

var recordedQualities = []string{"CAM", "TELESYNC", "TELECINE", "WORKPRINT"}

func isRecorded(r arr.Release) bool {
	return recorded.MatchString(strings.NewReplacer(".", " ", "_", " ").Replace(r.Title)) || slices.Contains(recordedQualities, strings.ToUpper(r.Quality.Quality.Name))
}

// picker makes choices for a title out of the releases that were found for it.
type picker struct {
	copies
	scope    Scope
	around   held
	first    map[int]bool // what is asked for, by episode
	releases []Copy
	min      int
	wanted   lang.Wanted  // set when the choices are for the user to see
	partly   bool         // whether a pack may be taken for fewer than half of its episodes
	fresh    bool         // it's for what the title waits for, and there is nothing to replace
	airing   map[int]bool // the seasons that still air, when fresh
}

// about returns the episodes that a scope is about, which is all of the user's own from the same torrent
// as the one it starts from when it isn't said. Those in one file go together.
func (o copies) about(scope Scope, around held) map[int]bool {
	in := map[int]bool{}
	for _, h := range o.have {
		season, one := scope.number(scopeSeason)
		id, single := scope.number(scopeEpisode)
		switch {
		case scope == ScopeShow,
			one && h.Season == season,
			slices.Contains(scope.Seasons(), h.Season),
			single && h.ID == id,
			scope == "" && (h.ID == around.ID || around.from.Hash != "" && strings.EqualFold(h.from.Hash, around.from.Hash)):
			in[h.ID] = true
		}
	}
	return o.together(in)
}

// together adds the episodes that share a file with one of those.
func (o copies) together(in map[int]bool) map[int]bool {
	out := maps.Clone(in)
	for _, h := range o.have {
		if h.file != 0 && slices.ContainsFunc(o.have, func(other held) bool { return in[other.ID] && other.file == h.file }) {
			out[h.ID] = true
		}
	}
	return out
}

// sameAs reports whether a release is the copy that the user has.
func (h held) sameAs(r arr.Release) bool {
	return r.Hash != "" && strings.EqualFold(r.Hash, h.from.Hash) || slices.ContainsFunc(h.names, func(n string) bool { return plain(n) == plain(r.Title) })
}

// takes returns what a release would replace, and what it has too that stays.
func (p picker) takes(r arr.Release) (replaces, stays []Held) {
	has := map[int]bool{0: p.kind == kindFilm}
	for _, e := range r.Episodes {
		has[e.ID] = true
	}
	in := map[int]bool{}
	for _, h := range p.have {
		if !has[h.ID] || h.sameAs(r) {
			continue
		}
		better := !h.download && arr.Rank(r, arr.Release{Weight: h.weight, Score: h.score}) > 0
		if in[h.ID] = p.first[h.ID] || p.scope == "" && better; !in[h.ID] {
			stays = append(stays, h.about())
		}
	}
	// A file with two episodes only goes when both are there.
	for _, h := range p.have {
		if in[h.ID] && !slices.ContainsFunc(p.have, func(other held) bool { return h.file != 0 && other.file == h.file && !in[other.ID] }) {
			replaces = append(replaces, h.about())
		}
	}
	return replaces, stays
}

func copyID(r arr.Release) string {
	sum := sha256.Sum256([]byte(strconv.Itoa(r.IndexerID) + "\n" + r.GUID))
	return releasePrefix + hex.EncodeToString(sum[:8])
}

// covers reports whether a copy has all of these.
func (c Copy) covers(episodes map[int]bool) bool {
	n := 0
	for _, h := range c.Replaces {
		if episodes[h.ID] {
			n++
		}
	}
	return n == len(episodes)
}

// ranked returns the copies that the rules like, best first, and then the others. left is what they're for.
func (p picker) ranked(from []Copy, left map[int]bool) (good, turnedDown []Copy) {
	order := func(all []Copy) []Copy {
		byID, releases := map[string]Copy{}, []arr.Release{}
		for _, c := range all {
			c.Approved = true
			byID[c.GUID+"\n"+strconv.Itoa(c.IndexerID)] = c
			releases = append(releases, c.Release)
		}
		if p.kind == kindShow {
			slices.SortStableFunc(releases, betterFirst) // they can be from several searches
		}
		releases = rank(releases, p.min)
		if p.kind == kindShow {
			releases = season{min: p.min}.packsFirst(releases, left)
		}
		out := make([]Copy, 0, len(releases))
		for _, r := range releases {
			out = append(out, byID[r.GUID+"\n"+strconv.Itoa(r.IndexerID)])
		}
		p.speak(out)
		return out
	}
	for _, c := range from {
		if len(c.why) == 0 {
			good = append(good, c)
		} else {
			turnedDown = append(turnedDown, c)
		}
	}
	return order(good), order(turnedDown)
}

// choices returns what the user can swap to, best first, and what the rules turn down.
func (p picker) choices() (good, turnedDown []Choice) {
	single := func(c Copy) Choice {
		if p.fresh {
			return Choice{ID: c.ID, Parts: []Copy{c}, Against: c.why, Missing: p.lacking(c)}
		}
		_, stays := p.takes(c.Release)
		return Choice{ID: c.ID, Parts: []Copy{c}, Against: c.why, Stays: stays}
	}
	var whole []Copy
	for _, c := range p.releases {
		if p.fresh || c.covers(p.first) {
			whole = append(whole, c)
		}
	}
	best, others := p.ranked(whole, p.first)
	for _, c := range best {
		good = append(good, single(c))
	}
	for _, c := range others {
		turnedDown = append(turnedDown, single(c))
	}
	if p.fresh && len(p.first) > 1 {
		if c, ok := p.apiece(); ok && len(c.Against) > 0 {
			turnedDown = append(turnedDown, c)
		} else if ok {
			good = append(good, c)
		}
	}
	if len(p.first) > 1 {
		if c, ok := p.several(slices.ContainsFunc(good, func(c Choice) bool { return len(c.Missing) == 0 })); ok && (!p.fresh || !c.Episodes()) {
			good = append(good, c)
			// It goes by its worst part, and after one release that is as good.
			slices.SortStableFunc(good, func(a, b Choice) int {
				return cmp.Or(cmp.Compare(p.enough(b), p.enough(a)), betterFirst(a.worst(), b.worst()))
			})
			prefer(good, p.min, func(c Choice) (arr.Release, []lang.Change) { return c.worst(), c.Changes() })
		}
	}
	most := maxChoices
	if p.fresh {
		most = maxFresh
		wholeFirst(good)
		wholeFirst(turnedDown)
	}
	return good[:min(len(good), most)], turnedDown[:min(len(turnedDown), most)]
}

// enough is 1 when everything in a choice has enough seeders.
func (p picker) enough(c Choice) int {
	if c.worst().Seeders < p.min {
		return 0
	}
	return 1
}

// beats reports whether a choice is better than something that it replaces, and worse than none of it. Anything
// beats a download, which the user only replaces when it's no good.
func (p picker) beats(c Choice) bool {
	if p.speaksBetter(c) {
		return true
	}
	better := false
	for _, part := range c.Parts {
		if lang.Has(part.Changes, lang.Loses) {
			return false
		}
		for _, r := range part.Replaces {
			h, ok := p.of(r.ID)
			if !ok || h.download {
				better = true
				continue
			}
			by := arr.Rank(part.Release, arr.Release{Weight: h.weight, Score: h.score})
			if by < 0 {
				return false
			}
			better = better || by > 0
		}
	}
	return better
}

func (c Choice) worst() arr.Release {
	out := c.Parts[0].Release
	for _, p := range c.Parts[1:] {
		if arr.Rank(p.Release, out) < 0 {
			out.Weight, out.Score = p.Weight, p.Score
		}
		out.Seeders = min(out.Seeders, p.Seeders)
	}
	return out
}

// several makes one choice out of several releases: a pack for each season, or else the best mix, or
// separate episodes. whole is whether one release has everything, in which case a mix is no use.
func (p picker) several(whole bool) (Choice, bool) {
	bySeason := map[int]map[int]bool{}
	for _, h := range p.have {
		if p.first[h.ID] {
			if bySeason[h.Season] == nil {
				bySeason[h.Season] = map[int]bool{}
			}
			bySeason[h.Season][h.ID] = true
		}
	}
	seasons := slices.Sorted(maps.Keys(bySeason))
	if len(seasons) > 1 {
		each := Choice{ID: eachSeason, Others: map[int][]Copy{}}
		for _, n := range seasons {
			packs, _ := p.ranked(p.packsOf(bySeason[n], true), bySeason[n])
			if len(packs) == 0 {
				break
			}
			each.Parts, each.Others[n] = append(each.Parts, packs[0]), packs[:min(len(packs), maxChoices)]
		}
		if len(each.Parts) == len(seasons) {
			return each, true
		}
	}
	if whole {
		return Choice{}, false
	}
	// Whatever takes the most seasons first, then whatever fills the gaps.
	mix := Choice{ID: mixed}
	left := maps.Clone(p.first)
	for len(left) > 0 {
		var best []Copy
		most := 0
		for _, r := range p.packsOf(left, false) {
			in, has := map[int]bool{}, map[int]bool{}
			for _, h := range r.Replaces {
				in[h.ID] = true
			}
			for _, n := range seasons {
				if len(bySeason[n]) > 0 && !slices.ContainsFunc(slices.Collect(maps.Keys(bySeason[n])), func(id int) bool { return left[id] && !in[id] }) &&
					slices.ContainsFunc(slices.Collect(maps.Keys(bySeason[n])), func(id int) bool { return left[id] }) {
					has[n] = true
				}
			}
			r.Replaces = slices.DeleteFunc(r.Replaces, func(h Held) bool { return !has[h.Season] })
			switch {
			case len(has) == 0 || len(r.why) > 0 || len(has) < most:
			case len(has) > most:
				most, best = len(has), []Copy{r}
			default:
				best = append(best, r)
			}
		}
		if len(best) == 0 {
			break
		}
		ranked, _ := p.ranked(best, left)
		mix.Parts = append(mix.Parts, ranked[0])
		for _, h := range ranked[0].Replaces {
			delete(left, h.ID)
		}
	}
	packs := len(mix.Parts)
	for _, h := range p.have {
		if !left[h.ID] {
			continue
		}
		var single []Copy
		for _, c := range p.releases {
			if !c.FullSeason && len(c.why) == 0 && slices.ContainsFunc(c.Replaces, func(r Held) bool { return r.ID == h.ID }) &&
				!slices.ContainsFunc(c.Replaces, func(r Held) bool { return !left[r.ID] }) {
				single = append(single, c)
			}
		}
		if ranked, _ := p.ranked(single, map[int]bool{h.ID: true}); len(ranked) > 0 {
			mix.Parts = append(mix.Parts, ranked[0])
			for _, r := range ranked[0].Replaces {
				delete(left, r.ID)
			}
			continue
		}
		mix.Missing = append(mix.Missing, h.about())
	}
	if packs == 0 {
		mix.ID = eachEpisode
	}
	return mix, len(mix.Parts) > 0
}

// packsOf returns the packs that have any of these episodes, and only for them. With all they have
// every one, and no other season of the user's: one that has more is a choice by itself.
func (p picker) packsOf(episodes map[int]bool, all bool) []Copy {
	var out []Copy
	for _, c := range p.releases {
		c.Replaces = slices.DeleteFunc(slices.Clone(c.Replaces), func(h Held) bool { return !episodes[h.ID] })
		if !c.FullSeason || len(c.Replaces) == 0 || all && (len(c.Replaces) != len(episodes) || p.seasonsIn(c.Release) != 1) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// seasonsIn is how many seasons of the user's a release has.
func (p picker) seasonsIn(r arr.Release) int {
	seasons := map[int]bool{}
	for _, h := range p.have {
		if slices.ContainsFunc(r.Episodes, func(e struct {
			ID int `json:"id"`
		},
		) bool {
			return e.ID == h.ID
		}) {
			seasons[h.Season] = true
		}
	}
	return len(seasons)
}

// found is a release and the search that it turned up in.
type found struct {
	arr.Release
	season, episode int
}

// offers keeps the releases that can take the place of something.
func (s *Supervisor) offers(ctx context.Context, p *picker, all []found) error {
	fakes, err := s.store.SwappedOut(ctx, s.fakeKey(ctx, p.kind, p.id))
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, f := range all {
		r, id := f.Release, copyID(f.Release)
		of := cmp.Or(r.Movie, r.Series)
		if seen[id] || of != 0 && of != p.id || r.UnknownMovie() || r.UnknownTitle() || isRecorded(r) ||
			slices.ContainsFunc(fakes, func(n string) bool { return plain(n) == plain(r.Title) }) {
			continue
		}
		seen[id] = true
		c := Copy{Release: r, ID: id, why: r.AgainstSwap(), season: f.season, episode: f.episode}
		if c.Replaces, _ = p.takes(r); len(c.Replaces) == 0 || r.FullSeason && !p.partly && 2*len(c.Replaces) < len(r.Episodes) {
			continue
		}
		wanted := map[int]bool{}
		for _, h := range c.Replaces {
			wanted[h.ID] = true
		}
		if lacks, err := s.lacksNoted(ctx, grabbed{kind: p.kind, id: p.id, name: r.Title, wanted: wanted}); err != nil {
			return err
		} else if !lacks {
			for _, e := range r.Episodes {
				if e, ok := p.episodes[e.ID]; ok {
					c.Has = append(c.Has, e)
				}
			}
			slices.SortFunc(c.Has, inOrder)
			p.releases = append(p.releases, c)
		}
	}
	return nil
}

// parts turns a choice into what is to be done.
func (o copies) parts(c Choice) []store.Part {
	var out []store.Part
	for _, one := range c.Parts {
		part := store.Part{Release: one.Release, Season: one.season, Episode: one.episode}
		for _, r := range one.Replaces {
			if h, ok := o.of(r.ID); ok {
				part.Moving = append(part.Moving, h.moving())
			}
		}
		out = append(out, part)
	}
	return out
}

// start returns the copy that a swap starts from: that of the episode it's opened from, or else of the one
// that the user is up to.
func (s *Supervisor) start(ctx context.Context, o copies, episode int) (h held, upTo bool, err error) {
	if len(o.have) == 0 {
		return held{}, false, ErrNothingToSwap
	}
	if h, ok := o.of(episode); ok {
		return h, false, nil
	}
	if episode != 0 {
		return held{}, false, ErrNothingToSwap
	}
	at, err := s.upTo(ctx, o.id)
	if err != nil || at.Season == 0 {
		return o.have[0], false, err
	}
	for _, h := range o.have {
		if !at.Past(h.Season, h.Number) {
			return h, true, nil
		}
	}
	return o.have[len(o.have)-1], true, nil
}
