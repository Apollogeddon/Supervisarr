package supervisor

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// The searches for a swap run in the background, as each waits its turn after the one before. What they
// find is kept for a while, so closing the dialog and opening it again doesn't start them over.

const (
	// foundFor is less than the half hour that the apps remember what they found for.
	foundFor = 25 * time.Minute
	// failedFor is how long a search that went wrong isn't tried again.
	failedFor = 2 * time.Minute
	// searchTakes is about how long a search takes on top of the gap between two.
	searchTakes = 10 * time.Second
)

var (
	// ErrOldChoice means that the copy that was picked isn't on offer any more.
	ErrOldChoice = errors.New("the copy isn't on offer any more")
	// ErrNotSearched means that nothing was searched for yet.
	ErrNotSearched = errors.New("nothing was searched for yet")
)

// piece is one search: for a season, or an episode by its ID, or a film with zeroes.
// theirs is whether the title is one that its app looks after.
type piece struct {
	season, episode int
	theirs          bool
}

type haul struct {
	releases []arr.Release
	at       time.Time
	err      error
	// kind is what the search was for, and without the indexers that it went without.
	kind    string
	without []string
}

// missed reports whether a new search would ask indexers that this one went without.
func (s *Supervisor) missed(ctx context.Context, h haul) bool {
	return len(h.without) > 0 && s.now().Sub(h.at) >= pausedFor && s.back(ctx, h.kind, h.without)
}

func (h haul) old(now time.Time) bool {
	return now.Sub(h.at) > foundFor || h.err != nil && now.Sub(h.at) > failedFor
}

// hunt is the searches for one title. s.mu guards it.
type hunt struct {
	got     map[piece]haul
	todo    []piece
	running bool
}

// pieces returns the searches that a scope takes.
func (p picker) pieces() []piece {
	if p.kind == kindFilm {
		return []piece{{theirs: p.theirs}}
	}
	var out []piece
	if p.fresh {
		return p.freshPieces()
	}
	files, seasons := map[int]bool{}, map[int]bool{}
	for _, h := range p.have {
		if p.first[h.ID] {
			files[h.file], seasons[h.Season] = true, true
		}
	}
	if len(files) == 1 && len(p.first) < 3 {
		for _, h := range p.have {
			if p.first[h.ID] {
				out = append(out, piece{h.Season, h.ID, p.theirs})
			}
		}
		if !p.partly {
			return out
		}
	}
	for _, h := range p.have {
		if seasons[h.Season] {
			delete(seasons, h.Season)
			out = append(out, piece{season: h.Season, theirs: p.theirs})
		}
	}
	return out
}

// look has the pieces that aren't there yet searched for.
func (s *Supervisor) look(ctx context.Context, kind string, id int, pieces []piece) {
	key := titleKey{kind, id}
	missed := s.missedOf(ctx, key)
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.hunts[key]
	if h == nil {
		h = &hunt{got: map[piece]haul{}}
		s.hunts[key] = h
	}
	for _, p := range pieces {
		if got, ok := h.got[p]; (!ok || got.old(s.now()) || missed[p]) && !slices.Contains(h.todo, p) {
			delete(h.got, p)
			h.todo = append(h.todo, p)
		}
	}
	if len(h.todo) > 0 && !h.running {
		h.running = true
		go s.hunt(context.WithoutCancel(ctx), key, h)
	}
	for other, old := range s.hunts {
		if other != key && !old.running && !slices.ContainsFunc(values(old.got), func(g haul) bool { return !g.old(s.now()) }) {
			delete(s.hunts, other)
		}
	}
}

// missedOf returns the searches of a title that are worth doing again, as an indexer is back.
func (s *Supervisor) missedOf(ctx context.Context, key titleKey) map[piece]bool {
	s.mu.Lock()
	var got map[piece]haul
	if h := s.hunts[key]; h != nil {
		got = maps.Clone(h.got)
	}
	s.mu.Unlock()
	out := map[piece]bool{}
	for p, h := range got {
		out[p] = s.missed(ctx, h)
	}
	return out
}

func values(m map[piece]haul) []haul {
	out := make([]haul, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func (s *Supervisor) hunt(ctx context.Context, key titleKey, h *hunt) {
	for {
		s.mu.Lock()
		if len(h.todo) == 0 {
			h.running = false
			s.mu.Unlock()
			return
		}
		p := h.todo[0]
		s.mu.Unlock()
		found, without, err := s.huntFor(ctx, key.kind, key.id, p)
		if err != nil {
			s.log.Error("could not search for another copy", "kind", key.kind, "id", key.id, "err", err)
		}
		s.mu.Lock()
		h.got[p], h.todo = haul{found, s.now(), err, key.kind, without}, h.todo[1:]
		s.mu.Unlock()
	}
}

func (s *Supervisor) huntFor(ctx context.Context, kind string, id int, p piece) (found []arr.Release, without []string, err error) {
	var app *arr.Client
	if kind == kindFilm {
		app = &s.radarr.Client
	} else {
		app = &s.sonarr.Client
	}
	tag := 0
	if !p.theirs {
		if tag, err = app.Tag(ctx, s.cfg.Watchlist.Tag); err != nil {
			return nil, nil, err
		}
	}
	delay, err := app.Delay(ctx, tag)
	if err != nil {
		return nil, nil, err
	}
	found, without, err = s.searchWith(ctx, kind, delay, func() ([]arr.Release, error) { return s.searchFor(ctx, kind, id, p.season, p.episode) })
	if err != nil {
		return nil, nil, err
	}
	found, err = s.withoutSwapped(ctx, kind, id, found)
	return found, without, err
}

// Offered is what a title can be swapped to.
type Offered struct {
	TitleStatus
	DryRun bool
	// Current is the copy that it starts from, and Names what that was called.
	Current Held
	Names   []string
	UpTo    bool // whether that is the episode that the user is up to, rather than one they picked
	Scope   Scope
	Around  int // the episode that it was opened from, or 0
	Have    []Held
	About   []Held // what is to be replaced at least

	Searching  bool
	Done, Of   int           // searches
	Left       time.Duration // about how long the rest take
	Err        error         // of a search
	Paused     *Paused       // what the searches went without, or nil
	Choices    []Choice      // best first
	TurnedDown []Choice
	Beats      bool            // whether the first choice is better than what the user has
	Fresh      bool            // there is nothing yet, and it's for what the title waits for
	Ours       map[string]bool // the torrents that supervisarr brought, which it can remove
}

// Old returns how many torrents a choice replaces something of, and whether they go once it's done.
func (o Offered) Old(c Choice) (torrents int, goes bool) {
	from, replaced := map[string]bool{}, map[int]bool{}
	for _, h := range c.Replaces() {
		from[h.From], replaced[h.ID] = true, true
	}
	goes = true
	for hash := range from {
		goes = goes && o.Ours[hash]
	}
	for _, h := range o.Have {
		goes = goes && (!from[h.From] || replaced[h.ID])
	}
	return len(from), goes
}

func (s *Supervisor) picker(ctx context.Context, kind string, id int, scope Scope, episode int) (p picker, upTo bool, err error) {
	o, err := s.copiesOf(ctx, kind, id)
	if err != nil {
		return p, false, err
	}
	around, upTo, err := s.start(ctx, o, episode)
	if err != nil {
		return p, false, err
	}
	if kind == kindFilm {
		scope = ""
	}
	p = picker{copies: o, scope: scope, around: around, first: o.about(scope, around), min: s.cfg.Releases.MinSeeders, partly: s.worthIt(0, 1)}
	if scope == "" && episode == 0 && kind == kindShow && around.from.Hash == "" {
		// Nobody knows what came together, and one episode is seldom what the user means by the title.
		p.first = o.about(ScopeSeason(around.Season), around)
	}
	if len(p.first) == 0 {
		return p, false, ErrNothingToSwap
	}
	return p, upTo, nil
}

// OfferSwap looks for other copies of a title. The searches go on by themselves, and it returns what there is
// so far.
func (s *Supervisor) OfferSwap(ctx context.Context, kind string, id int, scope Scope, episode int) (Offered, error) {
	out := Offered{DryRun: s.cfg.DryRun, Scope: scope, Around: episode}
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return out, err
	}
	p, upTo, err := s.picker(ctx, kind, id, scope, episode)
	if err != nil {
		return out, err
	}
	out.TitleStatus = TitleStatus{Kind: kind, ID: id, Title: p.Title}
	out.Current, out.Names, out.UpTo = p.around.about(), p.around.names, upTo
	ctx = forTheirs(ctx, p.theirs)
	there := s.inTheirClient(ctx)
	out.Ours = map[string]bool{}
	for _, h := range p.have {
		out.Have = append(out.Have, h.about())
		if p.first[h.ID] {
			out.About = append(out.About, h.about())
		}
		hash := strings.ToLower(h.from.Hash)
		if _, known := out.Ours[hash]; !known && hash != "" && s.torrents != nil {
			ours, err := s.broughtAt(ctx, p.past, hash)
			if err != nil {
				return out, err
			}
			out.Ours[hash] = !ours.IsZero() && there(hash)
		}
	}
	return out, s.offer(ctx, &p, &out)
}

// offer has other copies searched for, and adds what there is so far.
func (s *Supervisor) offer(ctx context.Context, p *picker, out *Offered) error {
	pieces := p.pieces()
	s.look(ctx, p.kind, p.id, pieces)
	all, left, without, err := s.hauled(p.kind, p.id, pieces)
	out.Of, out.Done, out.Searching, out.Err = len(pieces), len(pieces)-left, left > 0, err
	out.Left = time.Duration(left) * (s.cfg.Releases.SearchGap + searchTakes)
	if left == 0 && len(without) > 0 {
		paused := s.PausedStill(ctx, p.kind, without)
		if paused.Back {
			// The search is too recent to do again, or it would be under way.
			paused.Back, paused.Until = false, s.now().Add(pausedFor)
		}
		out.Paused = &paused
	}
	if err := s.offers(ctx, p, all); err != nil {
		return err
	}
	p.wanted = s.cfg.Languages.Of(p.Language.Name)
	out.Choices, out.TurnedDown = p.choices()
	out.Beats = len(out.Choices) > 0 && p.beats(out.Choices[0])
	return nil
}

// hauled returns what the searches found so far, and how many are still to end.
func (s *Supervisor) hauled(kind string, id int, pieces []piece) (all []found, left int, without []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.hunts[titleKey{kind, id}]
	if h == nil {
		return nil, len(pieces), nil, nil
	}
	for _, p := range pieces {
		got, ok := h.got[p]
		if !ok {
			left++
			continue
		}
		err = errors.Join(err, got.err)
		without = union(without, got.without)
		for _, r := range got.releases {
			// The apps may still hold these against it.
			r.Rejections = slices.Clone(r.Rejections)
			all = append(all, found{r, p.season, p.episode})
		}
	}
	return all, left, without, err
}

// Picked is what the user chose to swap to. All of it is checked against what was found.
type Picked struct {
	Scope   Scope
	Episode int            // that the dialog was opened from, or 0
	Choice  string         // its ID
	Seasons map[int]string // the copy to have for a part instead of the best, by the part's key
	Never   bool
}

// Swap has a copy that was found take the place of what a title has.
func (s *Supervisor) Swap(ctx context.Context, kind string, id int, pick Picked) error {
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	p, _, err := s.picker(ctx, kind, id, pick.Scope, pick.Episode)
	if err != nil {
		return err
	}
	c, err := s.chosen(ctx, &p, pick)
	if err != nil {
		return err
	}
	return s.startSwap(ctx, p, c, pick.Never)
}

// chosen returns what the user picked, out of what was found.
func (s *Supervisor) chosen(ctx context.Context, p *picker, pick Picked) (Choice, error) {
	all, left, _, _ := s.hauled(p.kind, p.id, p.pieces())
	if left == len(p.pieces()) {
		return Choice{}, ErrNotSearched
	}
	if err := s.offers(ctx, p, all); err != nil {
		return Choice{}, err
	}
	p.wanted = s.cfg.Languages.Of(p.Language.Name) // as on the page, where only the best are
	good, turnedDown := p.choices()
	good = append(good, turnedDown...)
	i := slices.IndexFunc(good, func(c Choice) bool { return c.ID == pick.Choice })
	if i < 0 {
		return Choice{}, ErrOldChoice
	}
	c := good[i]
	for n, id := range pick.Seasons {
		if len(c.Others) == 0 || id == "" {
			continue
		}
		j := slices.IndexFunc(c.Others[n], func(o Copy) bool { return o.ID == id })
		if j < 0 {
			return Choice{}, ErrOldChoice
		}
		for k := range c.Parts {
			if c.Key(c.Parts[k]) == n {
				c.Parts[k] = c.Others[n][j]
			}
		}
	}
	return c, nil
}

// startSwap notes a swap, for the next step to begin with.
func (s *Supervisor) startSwap(ctx context.Context, p picker, c Choice, never bool) error {
	r := store.Replacing{Kind: p.kind, ID: p.id, Title: p.Title, Known: appID(p.kind, p.Details), Never: never, Parts: p.parts(c), Theirs: p.theirs, Fresh: p.fresh}
	if p.theirs {
		if ok, err := s.fits(ctx, p.kind, p.folder, c.Size()); err != nil || !ok {
			return cmp.Or(err, ErrNoRoom)
		}
	}
	if s.dry(ctx) {
		moved, _, _ := acts(r)
		return s.act(ctx, moved, p.kind, p.Title, "you chose "+c.Parts[0].Title, nil)
	}
	return s.begin(ctx, r)
}

// KeepLooking has other copies searched for at the usual times, and swaps once there is one that the rules like.
func (s *Supervisor) KeepLooking(ctx context.Context, kind string, id int, pick Picked) error {
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	p, _, err := s.picker(ctx, kind, id, pick.Scope, pick.Episode)
	if err != nil {
		return err
	}
	return s.keepLooking(ctx, store.Replacing{
		Kind: kind, ID: id, Title: p.Title, Known: appID(kind, p.Details), Never: pick.Never, Scope: string(pick.Scope), Around: p.around.ID,
	})
}

func (s *Supervisor) keepLooking(ctx context.Context, r store.Replacing) error {
	if s.dry(ctx) {
		return s.act(ctx, "look for swap", r.Kind, r.Title, "you asked to", nil)
	}
	// It was just searched for.
	if err := s.store.SetSearched(ctx, s.key(ctx, "swap/"+r.Kind, r.ID), s.now()); err != nil {
		return err
	}
	r.Looking = true
	return s.begin(ctx, r)
}

// lookForSwaps searches for one of the titles that another copy is wanted of.
func (s *Supervisor) lookForSwaps(ctx context.Context) error {
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return err
	}
	for key, r := range swaps {
		ctx := s.forID(ctx, r.Kind, r.Known, r.Title)
		if !r.Looking || s.dry(ctx) || key != s.swapKey(ctx, r.Kind, r.ID) {
			continue
		}
		searched := s.key(ctx, "swap/"+r.Kind, r.ID)
		if due, err := s.due(ctx, searched, nil); err != nil {
			return err
		} else if !due {
			continue
		}
		if err := s.store.SetSearched(ctx, searched, s.now()); err != nil {
			return err
		}
		if err := s.lookForSwap(ctx, key, r); err != nil {
			s.log.Error("could not look for another copy", "title", r.Title, "err", err)
			if !errors.Is(err, arr.ErrTooSlow) {
				s.retrySoon(ctx, searched, nil)
			}
		}
		return nil
	}
	return nil
}

func (s *Supervisor) lookForSwap(ctx context.Context, key string, r store.Replacing) error {
	if r.Fix != "" {
		return s.lookForFix(ctx, key, r)
	}
	p, _, err := s.picker(ctx, r.Kind, r.ID, Scope(r.Scope), r.Around)
	if errors.Is(err, ErrNothingToSwap) || errors.Is(err, ErrUnknownTitle) {
		return s.editSwap(ctx, key, func(*store.Replacing) bool { return false })
	}
	if err != nil {
		return err
	}
	c, ok, without, err := s.huntNow(ctx, &p)
	if err != nil {
		return err
	}
	if !ok {
		s.noteWithout(s.key(ctx, "swap/"+r.Kind, r.ID), r.Kind, without)
		return s.act(ctx, "wait to swap", r.Kind, r.Title, "no other copy that your rules like", nil)
	}
	err = s.startSwap(ctx, p, c, r.Never)
	if errors.Is(err, ErrNoRoom) {
		return s.act(ctx, "wait to swap", r.Kind, r.Title, "not enough free space for "+c.Parts[0].Title, nil)
	}
	return err
}

// huntNow searches for everything that a picker is after, and returns the best that the rules like and that has
// all of it.
func (s *Supervisor) huntNow(ctx context.Context, p *picker) (c Choice, ok bool, without []string, err error) {
	all, without, err := s.huntAll(ctx, *p)
	if err != nil {
		return c, false, nil, err
	}
	if err := s.offers(ctx, p, all); err != nil {
		return c, false, nil, err
	}
	good, _ := p.choices()
	i := slices.IndexFunc(good, func(c Choice) bool { return len(c.Missing) == 0 })
	if i < 0 {
		return c, false, without, nil
	}
	return good[i], true, without, nil
}

// huntAll does every search that a picker takes, and returns what they found.
func (s *Supervisor) huntAll(ctx context.Context, p picker) (all []found, without []string, err error) {
	for _, one := range p.pieces() {
		got, off, err := s.huntFor(ctx, p.kind, p.id, one)
		if err != nil {
			return nil, nil, err
		}
		without = union(without, off)
		for _, x := range got {
			all = append(all, found{x, one.season, one.episode})
		}
	}
	return all, without, nil
}

// SwapState is how a swap is going.
type SwapState struct {
	Fresh    bool // there was no copy before
	Looking  bool // nothing was found to swap to yet
	Next     time.Time
	Over     bool        // nothing more happens, and something went wrong
	Stopping bool        // the user called it off
	Release  arr.Release // of the first part
	Rows     []SwapRow   // by season and number
}

// SwapRow is an episode, or a film, in a swap.
type SwapRow struct {
	Held
	State string // one of the store's
	Why   string
	Going bool // its download is on its way
	Known bool // whether Percent is
	// Percent is how far that is.
	Percent int
	Queued  bool // the download client has it wait
	Had     bool // whether there is an old copy
}

// swapState returns how the swap of a title is going, or nil without one.
func (s *Supervisor) swapState(ctx context.Context, kind string, id int) (*SwapState, error) {
	swaps, err := s.store.Replacing(ctx)
	r, ok := swaps[s.swapKey(ctx, kind, id)]
	if err != nil || !ok || r.Left || r.Settled() && !r.Troubled() {
		return nil, err
	}
	out := &SwapState{Fresh: r.Fresh, Looking: r.Looking, Over: r.Settled(), Stopping: r.Stopped}
	if r.Looking {
		out.Next, err = s.next(ctx, s.key(ctx, "swap/"+kind, id), nil)
		return out, err
	}
	for i, p := range r.Parts {
		if i == 0 {
			out.Release = p.Release
		}
		for _, u := range p.Moving {
			row := SwapRow{Held: Held{ID: u.Episode, Season: u.Season, Number: u.Number}, State: u.State, Why: u.Why, Going: p.Hash != "", Had: u.File != 0}
			if row.Why == "" {
				row.Why = p.Why
			}
			if p.Size > 0 {
				row.Known, row.Percent = true, min(int(100*(1-p.Left/p.Size)), 100)
				row.Queued = p.Queued
			}
			out.Rows = append(out.Rows, row)
		}
	}
	slices.SortStableFunc(out.Rows, func(a, b SwapRow) int {
		return inOrder(arr.Episode{Season: a.Season, Number: a.Number}, arr.Episode{Season: b.Season, Number: b.Number})
	})
	return out, nil
}
