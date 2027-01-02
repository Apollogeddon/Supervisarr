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
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Turning Keep off makes a stream of a title that was downloaded. Radarr and Sonarr only know the files in a
// title's own folder, so they're pointed at the folder for streams, get those there, and are pointed back just to
// delete the files on disk. Those stay where they are until then, so whatever goes wrong before, pointing back is
// all that it takes to undo it. Every step is saved before the next, and does nothing when it was done already.

const (
	// rescans is how often an app is asked again what is in a folder before its answer counts.
	rescans = 3
	// offTries is how often anything else may go wrong before it's given up on.
	offTries = 5
	// undoTries is as long as an app gets to notice that the files on disk are there again.
	undoTries = 120
	// seenWithin is how long a title may take to show up on the watchlist that it was added to.
	seenWithin = 24 * time.Hour
	// trashFor is how long Plex gets to notice that files are gone, and trashEvery how often it's asked.
	trashFor, trashEvery = 24 * time.Hour, 10 * time.Minute
)

// Why turning Keep off is refused.
var (
	// ErrNoStreams means that supervisarr doesn't stream anything.
	ErrNoStreams = errors.New("titles aren't streamed")
	// ErrStillComing means that something is on its way for a title.
	ErrStillComing = errors.New("something is still downloading for the title")
	// ErrSpecials means that a show has specials on disk, which no stream is looked for of.
	ErrSpecials = errors.New("the show has specials")
	// ErrTurning means that a title can't be removed yet, as its files are in two places.
	ErrTurning = errors.New("the title is becoming a stream")
	// ErrTooLate means that it can't be stopped any more.
	ErrTooLate = errors.New("it's nearly a stream")
)

// Why it didn't work, and what to do about that.
const (
	whyNoStream   = "There's no good stream of it right now. Try again another day."
	whyNotOnPlex  = "Plex doesn't know this title, so it can't go on your watchlist."
	whyComing     = "Something started downloading for it. Try again once that is here."
	whySwapping   = "It's being swapped for another copy. Try again once that is done."
	whySpecials   = "It has specials, which can't be streamed. Remove those to stream the rest."
	whySameFolder = "Streams and downloads share a folder here. Set up a folder for each to change this."
	whySearch     = "The search didn't work. Check your indexers, then try again."
	whyWatchlist  = "Plex didn't take it for your watchlist. Try again later."
	whyMove       = "It couldn't be moved to your streams. The log has the details."
	whyChanged    = "It was changed elsewhere meanwhile. Check where it is now."
	whyEmpty      = "There is nothing on disk to replace."
	whyRemains    = "It's a stream again, but some of its old files are still on disk. The log has the details."
)

// offApp is the part of it that Radarr and Sonarr do in their own ways.
type offApp interface {
	keeper
	MoveIn(ctx context.Context, id int, p arr.Placement) error
	RescanNow(ctx context.Context, id int) (int, error)
	Files(ctx context.Context, id int) ([]arr.HeldFile, error)
	DeleteFile(ctx context.Context, file int) error
	Relabel(ctx context.Context, labels map[int]arr.Label) error
	Unmonitor(ctx context.Context, ids []int) error
	GoOn(ctx context.Context, id int) error
}

// offTitle is a title as its app has it.
type offTitle struct {
	arr.Details
	path               string
	profile            int
	monitored, managed bool
	files              bool
}

func (s *Supervisor) offApp(kind string) offApp {
	if kind == kindFilm {
		return s.radarr
	}
	return s.sonarr
}

func (s *Supervisor) offTitle(ctx context.Context, kind string, id int) (offTitle, error) {
	if s.client(kind) == nil {
		return offTitle{}, ErrUnknownTitle
	}
	tag, err := s.client(kind).Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return offTitle{}, err
	}
	if kind == kindFilm {
		movies, err := s.radarr.Movies(ctx)
		for _, m := range movies {
			if m.ID == id {
				return offTitle{m.Details, m.Path, m.Profile, m.Monitored, managed(m.Tags, tag), m.HasFile}, err
			}
		}
		return offTitle{}, cmp.Or(err, ErrUnknownTitle)
	}
	shows, err := s.sonarr.Series(ctx)
	for _, sh := range shows {
		if sh.ID == id {
			return offTitle{sh.Details, sh.Path, sh.Profile, sh.Monitored, managed(sh.Tags, tag), sh.Statistics.Files > 0}, err
		}
	}
	return offTitle{}, cmp.Or(err, ErrUnknownTitle)
}

// offKey is where turning Keep off for a title is kept.
func (s *Supervisor) offKey(ctx context.Context, kind string, id int) string {
	return s.key(ctx, kind, id)
}

// turningOff reports whether a title is between being kept and being a stream.
func (s *Supervisor) turningOff(ctx context.Context, kind string, id int) (bool, error) {
	offs, err := s.store.KeepOffs(ctx)
	k, ok := offs[s.offKey(ctx, kind, id)]
	return ok && underway(k), err
}

func underway(k store.KeepOff) bool { return k.Ended.IsZero() && k.Stage != store.OffTidying }

// KeepOff has a title that is kept streamed again, which goes on in the background. One that nothing was
// downloaded of yet just stays the stream that it was.
func (s *Supervisor) KeepOff(ctx context.Context, kind string, id int) error {
	if s.cfg.Watchlist.Mode != config.Stream {
		return ErrNoStreams
	}
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	s.offLock.Lock()
	defer s.offLock.Unlock()
	t, err := s.offTitle(ctx, kind, id)
	if err != nil {
		return err
	}
	if going, err := s.beingRemoved(ctx, kind, id); err != nil || going {
		return cmp.Or(err, ErrUnknownTitle)
	}
	key := s.offKey(ctx, kind, id)
	offs, err := s.store.KeepOffs(ctx)
	if err != nil {
		return err
	}
	if k, ok := offs[key]; ok && underway(k) {
		if k.Stopped || k.Stage == store.OffUndoing {
			return ErrSwapping
		}
		return nil // it's at it already
	}
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return err
	}
	_, pending := keeps[key]
	const why = "you turned Keep off"
	if t.managed {
		if !pending {
			return ErrUnknownTitle
		}
		// The next pass would have moved it.
		return s.act(ctx, "stream again", kind, t.Title, why, func() error { return s.store.DropKeep(ctx, key) })
	}
	if saving, err := s.savingNow(ctx, kind, id); err != nil || saving {
		return cmp.Or(err, ErrStillComing) // its app is taking the files
	}
	k := store.KeepOff{Kind: kind, ID: id, Title: t.Title, Known: appID(kind, t.Details), At: s.now().UTC().Round(0), Since: s.now(), Stage: store.OffCancel}
	if !s.keeping(ctx, keeps, kind, id, t.files) {
		k.Stage = store.OffLooking
		if err := s.offBlocked(ctx, kind, id); err != nil {
			return err
		}
	}
	if s.dry(ctx) {
		return s.act(ctx, "stream again", kind, t.Title, why, nil)
	}
	return s.store.SetKeepOff(ctx, key, k)
}

// keepAfterAll stops turning Keep off for a title, and reports whether that was going on.
func (s *Supervisor) keepAfterAll(ctx context.Context, kind string, id int) (bool, error) {
	s.offLock.Lock()
	defer s.offLock.Unlock()
	key := s.offKey(ctx, kind, id)
	offs, err := s.store.KeepOffs(ctx)
	k, ok := offs[key]
	if err == nil && ok && k.Stage == store.OffTidying {
		// Its app may get the very download that was still to be removed.
		return false, s.store.DropKeepOff(ctx, key)
	}
	if err != nil || !ok || !underway(k) {
		return false, err
	}
	switch k.Stage {
	case store.OffClearing, store.OffReturning, store.OffCancel:
		return true, ErrTooLate
	}
	k.Stopped = true
	return true, s.store.SetKeepOff(ctx, key, k)
}

// offBlocked returns what is in the way of making a stream of a title, if anything.
func (s *Supervisor) offBlocked(ctx context.Context, kind string, id int) error {
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return err
	}
	if r, ok := swaps[s.swapKey(ctx, kind, id)]; ok && !r.Looking && !r.Settled() {
		return ErrSwapping
	}
	coming, err := s.queuedFor(ctx, kind, id)
	if err != nil {
		return err
	}
	if len(coming) > 0 {
		return ErrStillComing
	}
	if kind != kindShow {
		return nil
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if slices.ContainsFunc(episodes, func(e arr.Episode) bool { return e.Season == 0 && e.HasFile }) {
		return ErrSpecials
	}
	return err
}

// queuedFor returns the downloads in an app's queue for a title, once each.
func (s *Supervisor) queuedFor(ctx context.Context, kind string, id int) ([]arr.Download, error) {
	if kind == kindFilm {
		queued, err := s.radarr.QueuedMovies(ctx)
		if d, ok := queued[id]; ok {
			return []arr.Download{d}, err
		}
		return nil, err
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	var out []arr.Download
	for _, d := range queued {
		if d.Series == id && !slices.ContainsFunc(out, func(o arr.Download) bool { return d.Hash != "" && o.Hash == d.Hash }) {
			out = append(out, d)
		}
	}
	return out, err
}

// seeKeepOffs returns the titles that aren't to be removed for not being on the watchlist, as that may have been
// read before they went on it. onIt is whether one was there now.
func (s *Supervisor) seeKeepOffs(ctx context.Context, onIt func(kind string, known int) bool) (map[titleKey]bool, error) {
	s.offLock.Lock()
	defer s.offLock.Unlock()
	offs, err := s.store.KeepOffs(ctx)
	out := map[titleKey]bool{}
	for key, k := range offs {
		out[titleKey{k.Kind, k.ID}] = k.Ended.IsZero() && !k.Seen
		if k.Stage == store.OffTidying && !k.Seen && onIt(k.Kind, k.Known) {
			k.Seen = true
			if err := s.store.SetKeepOff(ctx, key, k); err != nil {
				return nil, err
			}
		}
	}
	return out, err
}

// Off is how turning Keep off goes for a title.
type Off struct {
	Step    int // of OffSteps, from 1, or 0 when it isn't at one
	Cancel  bool
	Undoing bool   // everything goes back to how it was
	Why     string // why it's over, and what to do
	Known   bool   // whether Percent is
	Percent int    // of the step
}

// The steps of turning Keep off.
const (
	OffFinding = iota + 1
	OffStreaming
	OffFreeing
)

// offState returns how turning Keep off goes, or nil when there's nothing to say about it.
func (s *Supervisor) offState(ctx context.Context, kind string, id int) (*Off, error) {
	offs, err := s.store.KeepOffs(ctx)
	k, ok := offs[s.offKey(ctx, kind, id)]
	switch {
	case err != nil || !ok:
		return nil, err
	case !k.Ended.IsZero() || k.Stage == store.OffTidying:
		if k.Why == "" {
			return nil, nil
		}
		return &Off{Why: k.Why}, nil
	case k.Stopped || k.Stage == store.OffUndoing:
		return &Off{Undoing: true}, nil
	}
	switch k.Stage {
	case store.OffCancel:
		return &Off{Cancel: true}, nil
	case store.OffLooking:
		return &Off{Step: OffFinding, Known: k.Searches > 1, Percent: 100 * k.Searched / max(k.Searches, 1)}, nil
	case store.OffClearing, store.OffReturning:
		return &Off{Step: OffFreeing}, nil
	}
	out := &Off{Step: OffStreaming}
	swaps, err := s.store.Replacing(ctx)
	size, left := 0.0, 0.0
	for _, p := range swaps[s.swapKey(ctx, kind, id)].Parts {
		size, left = size+p.Size, left+p.Left
	}
	if size > 0 && k.Stage == store.OffGetting {
		out.Known, out.Percent = true, min(int(100*(1-left/size)), 100)
	}
	return out, err
}

// streamHunt is what was found so far for a title that Keep was turned off for.
type streamHunt struct {
	at   time.Time // when that was, as the user can do so again
	done map[piece]bool
	all  []found
	// without is the indexers that it went without.
	without []string
}

// turner takes one title further from being kept to being a stream.
type turner struct {
	*Supervisor
	app    offApp
	client *arr.Client
	key    string
	k      store.KeepOff
	t      offTitle
}

// keepOffs takes every title that Keep was turned off for as far as it goes for now.
func (s *Supervisor) keepOffs(ctx context.Context) {
	offs, err := s.store.KeepOffs(ctx)
	if err != nil {
		s.log.Error("could not read which titles are to be streamed again", "err", err)
		return
	}
	for key, k := range offs {
		if k.Sweeping && s.client(k.Kind) != nil && !s.cfg.DryRun {
			// It stopped halfway. The setting goes back whatever comes of the title, which may not be live any more.
			ctx := serverWide(ctx)
			o := &turner{s, s.offApp(k.Kind), s.client(k.Kind), key, k, offTitle{}}
			if err := o.sweep(ctx, false); err != nil {
				s.log.Warn("could not put back whether empty folders are deleted, trying again soon", "title", k.Title, "err", err)
				continue
			}
			k = o.k
		}
		ctx := s.forID(ctx, k.Kind, k.Known, k.Title)
		if ctx.Err() != nil || s.dry(ctx) || key != s.offKey(ctx, k.Kind, k.ID) || s.client(k.Kind) == nil {
			continue // it goes on when the title is live again
		}
		if err := s.findLibraries(serverWide(ctx)); err != nil {
			s.log.Warn("could not find the libraries to stream a title again, trying again soon", "err", err)
			return
		}
		o := &turner{s, s.offApp(k.Kind), s.client(k.Kind), key, k, offTitle{}}
		if err := o.step(ctx); err != nil && !errors.Is(err, errSuperseded) && ctx.Err() == nil {
			s.log.Warn("could not go on with streaming a title again, trying again soon", "title", k.Title, "stage", o.k.Stage, "err", err)
		}
	}
}

// save keeps how far it is, and learns whether the user turned Keep on again.
func (o *turner) save(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx) // a restart must find what was just done
	o.offLock.Lock()
	defer o.offLock.Unlock()
	offs, err := o.store.KeepOffs(ctx)
	if err != nil {
		return err
	}
	now, ok := offs[o.key]
	if !ok || !now.At.Equal(o.k.At) {
		return errSuperseded
	}
	o.k.Stopped = o.k.Stopped || now.Stopped
	return o.store.SetKeepOff(ctx, o.key, o.k)
}

func (o *turner) forget(ctx context.Context) error {
	delete(o.streams, o.key)
	o.offLock.Lock()
	defer o.offLock.Unlock()
	return o.store.DropKeepOff(context.WithoutCancel(ctx), o.key)
}

// to begins a stage.
func (o *turner) to(ctx context.Context, stage string) error {
	o.k.Stage, o.k.Since, o.k.Tries, o.k.Tried, o.k.Command = stage, o.now(), 0, time.Time{}, 0
	return o.save(ctx)
}

// undo has everything put back.
func (o *turner) undo(ctx context.Context, why string) error {
	o.k.Why = why
	return o.to(ctx, store.OffUndoing)
}

// failed counts a try that went wrong, and reports whether that was the last.
func (o *turner) failed(ctx context.Context, tries int, err error) (over bool, _ error) {
	o.k.Tries++
	o.k.Tried = o.now()
	o.log.Warn("a step of streaming a title again went wrong", "title", o.k.Title, "stage", o.k.Stage, "try", o.k.Tries, "err", err)
	return o.k.Tries >= tries, o.save(ctx)
}

func (o *turner) read(ctx context.Context) (err error) {
	o.t, err = o.offTitle(ctx, o.k.Kind, o.k.ID)
	return err
}

func (o *turner) step(ctx context.Context) error {
	if !o.k.Ended.IsZero() {
		if err := o.tidy(ctx, &o.k.Drop, false); err != nil {
			return err
		}
		if o.now().Sub(o.k.Ended) > tellFor || o.k.Why == "" && len(o.k.Drop) == 0 {
			return o.forget(ctx)
		}
		return o.save(ctx)
	}
	for {
		stage := o.k.Stage
		if err := o.read(ctx); errors.Is(err, ErrUnknownTitle) {
			o.log.Info("a title that was to be streamed again is gone", "title", o.k.Title)
			return o.forget(ctx)
		} else if err != nil {
			return err
		}
		if o.k.Stopped && slices.Contains([]string{store.OffLooking, store.OffAdding, store.OffLeaving, store.OffGetting}, stage) {
			if err := o.undo(ctx, ""); err != nil {
				return err
			}
			continue
		}
		var err error
		switch stage {
		case store.OffLooking:
			err = o.looking(ctx)
		case store.OffAdding:
			err = o.adding(ctx, store.OffLeaving)
		case store.OffLeaving:
			err = o.leaving(ctx)
		case store.OffGetting:
			err = o.getting(ctx)
		case store.OffClearing:
			err = o.clearing(ctx)
		case store.OffReturning:
			err = o.returning(ctx)
		case store.OffTidying:
			return o.tidying(ctx)
		case store.OffUndoing:
			return o.undoing(ctx)
		case store.OffCancel:
			err = o.cancel(ctx)
		}
		if err != nil || o.k.Stage == stage {
			return err
		}
	}
}

// looking finds a stream of everything that is on disk. Nothing has changed yet.
func (o *turner) looking(ctx context.Context) error {
	if o.t.managed {
		return o.forget(ctx)
	}
	if !o.t.files {
		return o.undo(ctx, whyEmpty)
	}
	if o.now().Sub(o.k.Tried) < tryAgain {
		return nil
	}
	if stop, err := o.blocked(ctx); err != nil || stop {
		return err
	}
	if o.k.Plex == "" {
		key, err := o.onPlex(ctx, Found{Kind: o.k.Kind, Details: o.t.Details})
		if errors.Is(err, ErrNotOnPlex) {
			return o.undo(ctx, whyNotOnPlex)
		} else if err != nil {
			return o.orUndo(ctx, err, whyWatchlist)
		}
		o.k.Plex = key
		if err := o.save(ctx); err != nil {
			return err
		}
	}
	theirs := forTheirs(ctx, true)
	p, _, err := o.picker(theirs, o.k.Kind, o.k.ID, ScopeShow, 0)
	if errors.Is(err, ErrNothingToSwap) {
		return o.undo(ctx, whyEmpty)
	} else if err != nil {
		return err
	}
	h := o.streams[o.key]
	if h == nil || !h.at.Equal(o.k.At) {
		h = &streamHunt{at: o.k.At, done: map[piece]bool{}}
		o.streams[o.key] = h
	}
	pieces := p.pieces()
	for i, one := range pieces {
		if h.done[one] {
			continue
		}
		got, off, err := o.huntFor(theirs, o.k.Kind, o.k.ID, one)
		if err != nil {
			return o.orUndo(ctx, err, whySearch)
		}
		h.without = union(h.without, off)
		for _, r := range got {
			h.all = append(h.all, found{r, one.season, one.episode})
		}
		h.done[one] = true
		o.k.Searched, o.k.Searches = i+1, len(pieces)
		if err := o.save(ctx); err != nil || i+1 < len(pieces) {
			return err // one at a time, so that the swaps go on in between
		}
	}
	all, err := o.asStreams(ctx, h.all)
	if err != nil {
		return err
	}
	if err := o.offers(theirs, &p, all); err != nil {
		return err
	}
	good, turnedDown := p.choices()
	i := slices.IndexFunc(good, func(c Choice) bool {
		return len(c.Missing) == 0 && p.enough(c) == 1 && !slices.ContainsFunc(c.Parts, func(p Copy) bool { return p.Protocol == "usenet" })
	})
	delete(o.streams, o.key)
	if i < 0 {
		why, closest := p.noStream(len(all), good, turnedDown)
		if len(h.without) > 0 {
			why = whySearch // what it went without may have one
		}
		o.log.Info("no stream will do", "title", o.k.Title, "found", len(all), "closest", closest.Title, "against", closest.why)
		return o.undo(ctx, why)
	}
	o.k.Parts = p.parts(good[i])
	for i := range o.k.Parts {
		for j, u := range o.k.Parts[i].Moving {
			// To the swap there is no old copy: that isn't in the folder for streams.
			o.k.Parts[i].Moving[j] = store.Moving{Episode: u.Episode, Season: u.Season, Number: u.Number}
		}
	}
	return o.to(ctx, store.OffAdding)
}

// orUndo has something tried again later, and undoes it all once that has gone wrong too often.
func (o *turner) orUndo(ctx context.Context, err error, why string) error {
	if over, err := o.failed(ctx, offTries, err); err != nil || !over {
		return err
	}
	return o.undo(ctx, why)
}

// blocked ends it when something came in the way of it since the user asked, and reports whether it did.
func (o *turner) blocked(ctx context.Context) (bool, error) {
	err := o.offBlocked(ctx, o.k.Kind, o.k.ID)
	for is, why := range map[error]string{ErrStillComing: whyComing, ErrSwapping: whySwapping, ErrSpecials: whySpecials} {
		if errors.Is(err, is) {
			return true, o.undo(ctx, why)
		}
	}
	return false, err
}

// asStreams judges releases by the profile for streams, as they were searched for with that for what is kept.
func (o *turner) asStreams(ctx context.Context, all []found) ([]found, error) {
	to, err := o.placeFor(ctx)
	if err != nil || to.Profile == o.t.profile {
		return all, err
	}
	profiles, err := o.client.Profiles(ctx)
	if err != nil {
		return nil, err
	}
	allowed, weights := profiles.Allowed(to.Profile), profiles.Weights(to.Profile)
	const unwanted = "not wanted in profile"
	out := make([]found, 0, len(all))
	for _, f := range all {
		f.Rejections = slices.DeleteFunc(slices.Clone(f.Rejections), func(why string) bool { return strings.Contains(why, unwanted) })
		if !allowed[f.Quality.Quality.ID] {
			f.Rejections = append(f.Rejections, f.Quality.Quality.Name+" is "+unwanted)
		}
		f.Weight = weights.Of(f.Quality)
		out = append(out, f)
	}
	return out, nil
}

// placeFor returns where a title goes as a stream.
func (o *turner) placeFor(ctx context.Context) (arr.Placement, error) {
	cfg, of := o.cfg.Radarr, config.Movies
	if o.k.Kind == kindShow {
		cfg, of = o.cfg.Sonarr, config.Shows
	}
	p, err := o.place(ctx, o.client, cfg, o.shelves[of])
	if err != nil {
		return arr.Placement{}, err
	}
	on, ok, err := o.choose(ctx, title{plex.Item{Title: o.k.Title, Type: plexTypeOf(o.k.Kind)}, o.k.Known})
	if ok {
		p.Root = on.root
	}
	return p.Placement, err
}

// adding puts the title on the watchlist, which it leaves supervisarr's hands for not being on.
func (o *turner) adding(ctx context.Context, next string) error {
	if o.now().Sub(o.k.Tried) < tryAgain {
		return nil
	}
	err := func() error {
		if on, err := o.onWatchlist(ctx); err != nil || on {
			return err
		}
		if o.k.Plex == "" {
			var err error
			if o.k.Plex, err = o.onPlex(ctx, Found{Kind: o.k.Kind, Details: o.t.Details}); err != nil {
				return err
			}
		}
		o.k.Added = true
		if err := o.save(ctx); err != nil {
			return err
		}
		return o.plex.AddToWatchlist(ctx, o.k.Plex)
	}()
	switch {
	case errors.Is(err, errSuperseded):
		return err
	case errors.Is(err, ErrNotOnPlex):
		return o.undo(ctx, whyNotOnPlex)
	case err != nil:
		return o.orUndo(ctx, err, whyWatchlist)
	}
	if next == "" {
		return nil
	}
	return o.to(ctx, next)
}

func (o *turner) onWatchlist(ctx context.Context) (bool, error) {
	items, err := o.plex.Watchlist(ctx)
	if err != nil {
		return false, err
	}
	for _, t := range o.resolve(ctx, items) {
		if t.Type == plexTypeOf(o.k.Kind) && (t.id != 0 && t.id == o.k.Known || t.RatingKey == o.k.Plex) {
			return true, nil
		}
	}
	return false, nil
}

// under reports whether a path is within a root folder.
func under(root, path string) bool {
	in, ok := strings.CutPrefix(path, strings.TrimRight(root, `/\`))
	return ok && root != "" && in != "" && strings.ContainsRune(`/\`, rune(in[0]))
}

// rootOf returns the root folder that a path is in.
func (o *turner) rootOf(ctx context.Context, path string) (string, error) {
	roots, err := o.client.RootFolders(ctx)
	best := ""
	for _, r := range roots {
		if under(r.Path, path) && len(r.Path) > len(best) {
			best = r.Path
		}
	}
	if err == nil && best == "" {
		err = fmt.Errorf("%s is in none of the root folders", path)
	}
	return best, err
}

// noteOld saves how the title is now, and reports whether what was found still covers all of it.
func (o *turner) noteOld(ctx context.Context) (bool, error) {
	have, err := o.copiesOf(ctx, o.k.Kind, o.k.ID)
	if err != nil {
		return false, err
	}
	for _, h := range have.have {
		if !slices.ContainsFunc(o.k.Parts, func(p store.Part) bool {
			return slices.ContainsFunc(p.Moving, func(u store.Moving) bool { return u.Episode == h.ID })
		}) {
			o.k.Parts = nil
			return false, o.to(ctx, store.OffLooking)
		}
		if hash := h.from.Hash; hash != "" && !holds(o.k.Old, hash) {
			o.k.Old = append(o.k.Old, hash)
		}
	}
	files, err := o.app.Files(ctx, o.k.ID)
	if err != nil {
		return false, err
	}
	o.k.Files = nil
	for _, f := range files {
		if f.Path == "" {
			return false, errors.New("its app doesn't say where a file is")
		}
		dropped := ""
		if i := slices.IndexFunc(have.have, func(h held) bool { return h.file == f.ID }); i >= 0 {
			dropped = have.have[i].from.Path
		}
		o.k.Files = append(o.k.Files, store.LeftFile{Path: f.Path, Size: f.Size, Label: f.Label(dropped)})
	}
	to, err := o.placeFor(ctx)
	if err != nil {
		return false, err
	}
	root, err := o.rootOf(ctx, o.t.path)
	if err != nil {
		return false, err
	}
	if (arr.RootFolder{Path: root}).At(to.Root) {
		return false, o.undo(ctx, whySameFolder)
	}
	// An older swap may still have torrents to clear away.
	swaps, err := o.store.Replacing(ctx)
	if err != nil {
		return false, err
	}
	for _, hash := range swaps[o.key].Leave {
		if !holds(o.k.Old, hash) {
			o.k.Old = append(o.k.Old, hash)
		}
	}
	o.k.Root, o.k.Folder, o.k.Profile, o.k.Monitored = root, o.t.path, o.t.profile, o.t.monitored
	o.k.StreamRoot, o.k.StreamProfile = to.Root, to.Profile
	if err := o.save(ctx); err != nil {
		return false, err
	}
	return true, o.store.DropReplacing(ctx, o.key)
}

func holds(hashes []string, hash string) bool {
	return slices.ContainsFunc(hashes, func(h string) bool { return strings.EqualFold(h, hash) })
}

// pointAt has the app look for the title's files in a root folder, and keeps the title supervisarr's.
func (o *turner) pointAt(ctx context.Context, root string) error {
	to, err := o.placeFor(ctx) // for its tag
	if err != nil {
		return err
	}
	if err := o.app.MoveIn(ctx, o.k.ID, arr.Placement{Root: root, Profile: o.k.StreamProfile, Tag: to.Tag}); err != nil {
		return err
	}
	return o.read(ctx)
}

// rescanned has the app look at the title's folder, and reports whether it has. Each time counts as a try.
func (o *turner) rescanned(ctx context.Context) (bool, error) {
	if o.k.Command == 0 {
		id, err := o.app.RescanNow(ctx, o.k.ID)
		if err != nil {
			return false, err
		}
		o.k.Command = id
		if err := o.save(ctx); err != nil {
			return false, err
		}
	}
	for try := 0; ; try++ {
		busy, err := o.client.Busy(ctx, o.k.Command)
		if err != nil {
			return false, err
		}
		if !busy {
			break
		}
		if try == importWait {
			return false, nil
		}
		if err := o.sleep(ctx, time.Second); err != nil {
			return false, err
		}
	}
	o.k.Command = 0
	o.k.Tries++
	if err := o.save(ctx); err != nil {
		return false, err
	}
	return true, o.read(ctx)
}

// onDisk returns the files that the app has now that are those of before, by where they are in the list.
func (o *turner) onDisk(ctx context.Context) (map[int]arr.HeldFile, error) {
	files, err := o.app.Files(ctx, o.k.ID)
	out := map[int]arr.HeldFile{}
	for i, old := range o.k.Files {
		for _, f := range files {
			if f.Path == old.Path && f.Size == old.Size {
				out[i] = f
			}
		}
	}
	return out, err
}

// leaving points the app at the folder for streams and begins to get those.
func (o *turner) leaving(ctx context.Context) error {
	if o.k.StreamRoot == "" {
		if stop, err := o.blocked(ctx); err != nil || stop {
			return err
		}
		if ok, err := o.noteOld(ctx); err != nil || !ok {
			return err
		}
	}
	if o.k.StreamFolder == "" {
		// Before the move, or the app could get something of its own in between.
		if o.t.monitored {
			if err := o.app.Unmonitor(ctx, []int{o.k.ID}); err != nil {
				return o.orUndo(ctx, err, whyMove)
			}
		}
		if err := o.pointAt(ctx, o.k.StreamRoot); err != nil {
			return o.orUndo(ctx, err, whyMove)
		}
		if ok := under(o.k.StreamRoot, o.t.path); !ok || !o.t.managed {
			return o.orUndo(ctx, fmt.Errorf("it's in %s after the move to %s", o.t.path, o.k.StreamRoot), whyMove)
		}
		o.k.StreamFolder, o.k.Tries = o.t.path, 0
		if err := o.save(ctx); err != nil {
			return err
		}
	}
	if o.t.path != o.k.StreamFolder {
		return o.leaveIt(ctx)
	}
	if done, err := o.rescanned(ctx); err != nil || !done {
		return err
	}
	// It never notices while the folder for streams is empty, as it takes the disk to be missing. That doesn't matter
	// to the import: it only looks for the old file in the new folder.
	if still, err := o.onDisk(ctx); err != nil || len(still) > 0 && o.k.Tries < rescans {
		return err
	}
	for _, p := range o.k.Parts {
		for _, u := range p.Moving {
			if err := o.wantAgain(ctx, u.Episode); err != nil {
				return err
			}
		}
	}
	err := o.begin(ctx, store.Replacing{Kind: o.k.Kind, ID: o.k.ID, Title: o.k.Title, Known: o.k.Known, Parts: o.k.Parts, Left: true, Stay: o.k.Old})
	if errors.Is(err, ErrSwapping) { // it began before a restart
		swaps, err := o.store.Replacing(ctx)
		if err != nil || !swaps[o.key].Left {
			return cmp.Or(err, ErrSwapping)
		}
	} else if err != nil {
		return err
	}
	return o.to(ctx, store.OffGetting)
}

// wantAgain notes that an episode, or the film with 0, isn't gone by the user's doing.
func (o *turner) wantAgain(ctx context.Context, episode int) error {
	key := o.Supervisor.key(ctx, "episode", episode)
	if o.k.Kind == kindFilm {
		key = o.Supervisor.key(ctx, kindFilm, o.k.ID)
	}
	return o.store.WantAgain(ctx, key, o.now().Add(afterSwap))
}

// leaveIt ends it for a title that somebody moved meanwhile. The files on disk stay.
func (o *turner) leaveIt(ctx context.Context) error {
	if err := o.stopSwap(ctx, o.k.Kind, o.k.ID); err != nil && !errors.Is(err, ErrNothingToSwap) {
		return err
	}
	o.k.Ended, o.k.Why = o.now(), whyChanged
	o.log.Warn("not streaming a title again: it was moved meanwhile", "title", o.k.Title, "folder", o.t.path)
	return o.save(ctx)
}

// getting waits for the swap to have the streams in place.
func (o *turner) getting(ctx context.Context) error {
	if o.t.path != o.k.StreamFolder || !o.t.managed {
		return o.leaveIt(ctx)
	}
	swaps, err := o.store.Replacing(ctx)
	if err != nil {
		return err
	}
	r, ok := swaps[o.key]
	if !ok || !r.Left {
		return o.undo(ctx, streamFailed(""))
	}
	if r.Ended.IsZero() {
		return nil
	}
	for _, p := range r.Parts {
		for _, u := range p.Moving {
			if u.State != store.Moved {
				return o.undo(ctx, streamFailed(cmp.Or(p.Why, u.Why)))
			}
		}
	}
	streams, err := o.inPlace(ctx, r)
	if err != nil {
		return err
	}
	if streams == nil {
		return o.orUndo(ctx, errors.New("its app doesn't have every stream"), streamFailed(""))
	}
	o.k.Streams = streams
	return o.to(ctx, store.OffClearing)
}

func streamFailed(why string) string {
	if why == "" {
		return "The stream didn't work. Try again."
	}
	return "The stream didn't work: " + why + ". Try again."
}

// inPlace returns the streams that the app has for everything in a swap, or nil when it lacks any.
func (o *turner) inPlace(ctx context.Context, r store.Replacing) ([]store.Moving, error) {
	now, err := o.copiesOf(ctx, o.k.Kind, o.k.ID)
	if err != nil {
		return nil, err
	}
	files, err := o.app.Files(ctx, o.k.ID)
	if err != nil {
		return nil, err
	}
	var out []store.Moving
	for _, p := range r.Parts {
		for _, u := range p.Moving {
			h, ok := now.of(u.Episode)
			if !ok || h.file == 0 || h.from.Hash == "" || !strings.EqualFold(h.from.Hash, p.Hash) || holds(o.k.Old, h.from.Hash) {
				return nil, nil
			}
			stream := h.moving()
			if i := slices.IndexFunc(files, func(f arr.HeldFile) bool { return f.ID == h.file }); i >= 0 {
				stream.Label = files[i].Label(h.from.Path)
			}
			out = append(out, stream)
		}
	}
	return out, nil
}

// relabel gives files back what the app knew of them. Pointing it elsewhere had it forget them, and it then guesses
// from their short names. Without it they are only described wrongly, so it doesn't stop anything.
func (o *turner) relabel(ctx context.Context, files []arr.HeldFile, labelOf func(arr.HeldFile) arr.Label) {
	labels := map[int]arr.Label{}
	for _, f := range files {
		if l := labelOf(f); l.Lost(f) {
			labels[f.ID] = l
		}
	}
	if len(labels) == 0 {
		return
	}
	if err := o.app.Relabel(ctx, labels); err != nil {
		o.log.Warn("could not say again which release the files of a title are from", "title", o.k.Title, "err", err)
	}
}

// relabelStreams does so for the streams.
func (o *turner) relabelStreams(ctx context.Context) error {
	now, err := o.copiesOf(ctx, o.k.Kind, o.k.ID)
	if err != nil {
		return err
	}
	files, err := o.app.Files(ctx, o.k.ID)
	if err != nil {
		return err
	}
	o.relabel(ctx, files, func(f arr.HeldFile) arr.Label {
		for _, u := range o.k.Streams {
			if h, ok := now.of(u.Episode); ok && h.file == f.ID {
				return u.Label
			}
		}
		return arr.Label{}
	})
	return nil
}

// sweep has the app delete the folders that it empties, or not again. Its setting is for every title, so it's
// only changed for as long as it takes.
func (o *turner) sweep(ctx context.Context, on bool) error {
	if on == o.k.Sweeping {
		return nil
	}
	if on {
		if already, err := o.client.SweepsFolders(ctx); err != nil || already {
			return err
		}
		o.k.Sweeping = true
		if err := o.save(ctx); err != nil {
			return err
		}
		return o.client.SweepFolders(ctx, true)
	}
	if err := o.client.SweepFolders(context.WithoutCancel(ctx), false); err != nil {
		return err
	}
	o.k.Sweeping = false
	return o.save(ctx)
}

// lacking returns the streams that the app doesn't have, or that the torrent client doesn't.
func (o *turner) lacking(ctx context.Context) ([]store.Moving, error) {
	now, err := o.copiesOf(ctx, o.k.Kind, o.k.ID)
	if err != nil {
		return nil, err
	}
	var out []store.Moving
	there := map[string]bool{}
	for _, u := range o.k.Streams {
		h, ok := now.of(u.Episode)
		if ok = ok && h.file != 0; ok && o.torrents != nil {
			if _, asked := there[u.Hash]; !asked {
				_, err := o.torrents.Files(ctx, u.Hash)
				if err != nil && !errors.Is(err, qbit.ErrNotFound) {
					return nil, err
				}
				there[u.Hash] = err == nil
			}
			ok = there[u.Hash]
		}
		if !ok {
			out = append(out, u)
		}
	}
	return out, nil
}

// clearing deletes the files on disk, now that the streams are in place. The app is pointed at those for it.
func (o *turner) clearing(ctx context.Context) error {
	if err := o.store.DropReplacing(ctx, o.key); err != nil {
		return err
	}
	begun := slices.ContainsFunc(o.k.Files, func(f store.LeftFile) bool { return f.Going })
	switch o.t.path {
	case o.k.StreamFolder:
		if !begun {
			// Or everything would hang on what the app said a while ago.
			lacks, err := o.lacking(ctx)
			if err != nil {
				return err
			}
			if len(lacks) > 0 {
				return o.orUndo(ctx, errors.New("a stream isn't there any more"), streamFailed(""))
			}
		}
		if err := o.pointAt(ctx, o.k.Root); err != nil {
			return err
		}
		if o.t.path != o.k.Folder {
			o.log.Warn("could not remove the old files of a title: its app doesn't look in their folder", "title", o.k.Title, "folder", o.k.Folder, "looks_in", o.t.path)
			o.k.Remains = true
			return o.to(ctx, store.OffReturning)
		}
	case o.k.Folder:
	default:
		return o.leaveIt(ctx)
	}
	if done, err := o.rescanned(ctx); err != nil || !done {
		return err
	}
	if o.t.path != o.k.Folder {
		return o.leaveIt(ctx)
	}
	files, err := o.onDisk(ctx)
	if err != nil {
		return err
	}
	if len(files) > 0 {
		if err := o.sweep(ctx, true); err != nil {
			o.log.Warn("the empty folder of a title will stay", "title", o.k.Title, "folder", o.k.Folder, "err", err)
		}
	}
	for i, f := range files {
		o.k.Files[i].Going = true
		if err := o.save(ctx); err != nil {
			return err
		}
		if err := o.app.DeleteFile(ctx, f.ID); err != nil {
			o.log.Warn("could not delete an old file", "title", o.k.Title, "file", f.Path, "err", err)
		}
	}
	if err := o.sweep(ctx, false); err != nil {
		return err
	}
	if files, err = o.onDisk(ctx); err != nil {
		return err
	}
	if len(files) > 0 || slices.ContainsFunc(o.k.Files, func(f store.LeftFile) bool { return !f.Going }) {
		if o.k.Tries < 2*rescans {
			return nil
		}
		o.log.Warn("some old files could not be removed", "title", o.k.Title, "folder", o.k.Folder)
		o.k.Remains = true
	}
	return o.to(ctx, store.OffReturning)
}

// returning points the app at the streams again.
func (o *turner) returning(ctx context.Context) error {
	if o.t.path != o.k.StreamFolder {
		if err := o.pointAt(ctx, o.k.StreamRoot); err != nil {
			return err
		}
		if o.t.path != o.k.StreamFolder {
			return fmt.Errorf("it's in %s, and its streams in %s", o.t.path, o.k.StreamFolder)
		}
	}
	if done, err := o.rescanned(ctx); err != nil || !done {
		return err
	}
	lacks, err := o.lacking(ctx)
	if err != nil {
		return err
	}
	if len(lacks) > 0 && o.k.Tries < rescans {
		return nil
	}
	if len(lacks) > 0 && o.k.Tries < 2*rescans {
		// The app couldn't tell what they are from their names alone.
		return o.importAgain(ctx, lacks)
	}
	if err := o.relabelStreams(ctx); err != nil {
		return err
	}
	for _, u := range lacks {
		if err := o.findAgain(ctx, u); err != nil {
			return err
		}
	}
	if o.k.Remains {
		o.k.Why = whyRemains
	}
	return o.streaming(ctx)
}

// importAgain imports streams from their torrents, as the first time.
func (o *turner) importAgain(ctx context.Context, streams []store.Moving) error {
	done := map[string]bool{}
	for _, u := range streams {
		if u.Path == "" || done[u.Path] {
			continue
		}
		done[u.Path] = true
		take := arr.TakeParsed(u.Path, u.Hash, arr.Parsed{Quality: u.Quality, Languages: u.Languages})
		take.Movie = o.k.ID
		if o.k.Kind == kindShow {
			take.Movie, take.Series, take.Season = 0, o.k.ID, u.Season
			for _, other := range streams {
				if other.Path == u.Path {
					take.Episodes = append(take.Episodes, other.Episode)
				}
			}
		}
		if _, err := o.client.Check(ctx, take); err != nil {
			o.log.Warn("could not read a stream", "title", o.k.Title, "err", err)
			continue
		}
		command, err := o.client.Replace(ctx, take)
		if err != nil {
			return err
		}
		m := &mover{Supervisor: o.Supervisor, swap: store.Replacing{Kind: o.k.Kind}}
		if err := m.waitFor(ctx, command); err != nil {
			return err
		}
	}
	return nil
}

// findAgain has a stream that went missing looked for as any other.
func (o *turner) findAgain(ctx context.Context, u store.Moving) error {
	o.log.Warn("a stream went missing, so it's looked for again", "title", o.k.Title, "season", u.Season, "episode", u.Number)
	if err := o.wantAgain(ctx, u.Episode); err != nil {
		return err
	}
	if o.k.Kind == kindFilm {
		return o.store.ForgetSearches(ctx, o.Supervisor.key(ctx, kindFilm, o.k.ID))
	}
	if err := o.store.ForgetSearches(ctx, o.Supervisor.key(ctx, "episode", u.Episode)); err != nil {
		return err
	}
	return o.store.Ask(ctx, o.key, u.Episode, o.now().Add(afterSwap))
}

// streaming ends it: the title is one of supervisarr's again.
func (o *turner) streaming(ctx context.Context) error {
	if o.k.Kind == kindShow && len(o.k.Streams) > 0 {
		episodes, err := o.sonarr.Episodes(ctx, o.k.ID)
		if err != nil {
			return err
		}
		var gaps []int
		for _, e := range episodes {
			if e.Season != 0 && !e.HasFile && o.isOut(e) && !slices.ContainsFunc(o.k.Streams, func(u store.Moving) bool { return u.Episode == e.ID }) {
				gaps = append(gaps, e.ID)
			}
		}
		if err := o.store.AddGaps(ctx, o.key, gaps, o.now()); err != nil {
			return err
		}
	}
	if err := o.store.DropFollow(ctx, o.key); err != nil {
		return err
	}
	why := "you turned Keep off, and it's a stream now"
	if len(o.k.Files) > 0 && !o.k.Remains {
		why += "; the copy on disk is gone"
		o.k.Trash = o.cfg.Plex.URL != ""
	}
	if err := o.act(ctx, "stream again", o.k.Kind, o.k.Title, why, nil); err != nil {
		return err
	}
	return o.to(ctx, store.OffTidying)
}

// tidying removes the old torrents, and waits for the title to be seen on the watchlist.
func (o *turner) tidying(ctx context.Context) error {
	if err := o.tidy(ctx, &o.k.Old, true); err != nil {
		return err
	}
	age := o.now().Sub(o.k.Since)
	if o.k.Trash && o.now().Sub(o.k.Tried) >= trashEvery {
		done, err := o.forgetFiles(serverWide(ctx))
		if err != nil {
			o.log.Warn("could not have Plex forget the old files of a title yet", "title", o.k.Title, "err", err)
		}
		o.k.Trash, o.k.Tried = !done && age < trashFor, o.now()
	}
	if len(o.k.Old) == 0 && !o.k.Trash && (o.k.Seen || age > seenWithin) && (o.k.Why == "" || age > tellFor) {
		return o.forget(ctx)
	}
	return o.save(ctx)
}

// forgetFiles has Plex no longer list the files that were on disk, and reports whether that is over. It can only forget
// everything that it misses in a library at once, so it's left alone when that is more than this title: a disk may just
// be away.
func (o *turner) forgetFiles(ctx context.Context) (bool, error) {
	server := plex.New(o.cfg.Plex.URL, o.cfg.Plex.Token)
	libraries, err := server.Libraries(ctx)
	if err != nil {
		return false, err
	}
	done := true
	for _, l := range libraries {
		if l.Type != plexTypeOf(o.k.Kind) || !l.Shows(o.k.Root) {
			continue
		}
		there, gone, err := server.Files(ctx, l)
		if err != nil {
			return false, err
		}
		ours := 0
		for _, file := range gone {
			if under(o.k.Folder, file) {
				ours++
			}
		}
		switch {
		case slices.ContainsFunc(there, func(file string) bool { return under(o.k.Folder, file) }): // it hasn't noticed yet
			done = false
			if !o.k.Scanned {
				if err := server.Scan(ctx, l, o.k.Folder); err != nil {
					return false, err
				}
				o.k.Scanned = true
			}
		case ours == 0: // it forgot them by itself
		case ours < len(gone):
			o.log.Info("Plex goes on listing the old files of a title, as it misses files of others too. Empty the library's trash in Plex once those can go", "title", o.k.Title, "library", l.Title, "others", len(gone)-ours)
		default:
			if err := server.EmptyTrash(ctx, l); err != nil {
				return false, err
			}
			o.log.Info("Plex no longer lists the old files of a title", "title", o.k.Title, "library", l.Title)
		}
	}
	return done, nil
}

// tidy removes the torrents that nothing uses any more, and leaves those that may yet in hashes.
func (o *turner) tidy(ctx context.Context, hashes *[]string, theirs bool) error {
	if len(*hashes) == 0 {
		return nil
	}
	since := o.k.Ended
	if since.IsZero() {
		since = o.k.Since
	}
	if o.now().Sub(since) > leaveFor {
		*hashes = nil
		return nil
	}
	ctx = forTheirs(ctx, theirs)
	past, err := o.pastOf(ctx, o.k.Kind, o.k.ID)
	if err != nil {
		return err
	}
	var later []string
	for _, hash := range *hashes {
		name := hash
		if names := past.Names(0, hash); len(names) > 0 {
			name = names[0]
		}
		done, err := o.dropUnused(ctx, leftover{kind: o.k.Kind, title: o.k.Title, hash: hash, name: name, past: past, key: o.key}, func(ours time.Time) (bool, error) {
			return o.untraced(ctx, o.k.Kind, o.k.ID, ours)
		})
		if err != nil {
			o.log.Warn("could not remove an old download yet", "title", o.k.Title, "err", err)
		}
		if !done {
			later = append(later, hash)
		}
	}
	*hashes = later
	return nil
}

// undoing puts everything back to how it was. The files on disk never went anywhere.
func (o *turner) undoing(ctx context.Context) error {
	swaps, err := o.store.Replacing(ctx)
	if err != nil {
		return err
	}
	if r, ok := swaps[o.key]; ok && r.Left {
		if !r.Settled() {
			if err := o.stopSwap(ctx, o.k.Kind, o.k.ID); err != nil && !errors.Is(err, ErrNothingToSwap) {
				return err
			}
			return nil // the next step sees whether that is done
		}
		for _, p := range r.Parts {
			if p.Hash != "" && !holds(o.k.Drop, p.Hash) && !holds(o.k.Old, p.Hash) {
				o.k.Drop = append(o.k.Drop, p.Hash)
			}
		}
		if err := o.save(ctx); err != nil {
			return err
		}
		if err := o.store.DropReplacing(ctx, o.key); err != nil {
			return err
		}
	}
	if o.k.StreamRoot != "" {
		if back, err := o.pointBack(ctx); err != nil || !back {
			return err
		}
	}
	if o.k.Added {
		if err := o.plex.RemoveFromWatchlist(ctx, o.k.Plex); err != nil {
			if over, err := o.failed(ctx, undoTries+offTries, err); err != nil || !over {
				return err
			}
		}
	}
	if o.k.Why != "" {
		if err := o.act(ctx, "not stream again", o.k.Kind, o.k.Title, o.k.Why, nil); err != nil {
			return err
		}
	}
	o.k.Ended = o.now()
	delete(o.streams, o.key)
	return o.save(ctx)
}

// pointBack has the app look after the files on disk again, and reports whether it does.
func (o *turner) pointBack(ctx context.Context) (bool, error) {
	if o.t.path != o.k.Folder || o.t.managed {
		if ok := under(o.k.StreamRoot, o.t.path); !ok && o.t.path != o.k.Folder {
			return false, o.leaveIt(ctx)
		} else if ok {
			if err := o.dropStreams(ctx); err != nil {
				return false, err
			}
			// Before the move back: the app has those down as the latest source of the files on disk too.
			if err := o.tidy(ctx, &o.k.Drop, false); err != nil {
				return false, err
			}
		}
		to, err := o.placeFor(ctx) // for its tag
		if err != nil {
			return false, err
		}
		if err := o.app.Move(ctx, o.k.ID, arr.Placement{Root: o.k.Root, Profile: o.k.Profile, Tag: to.Tag}, false); err != nil {
			return false, err
		}
		if err := o.read(ctx); err != nil {
			return false, err
		}
		if o.t.path != o.k.Folder {
			return false, fmt.Errorf("it's in %s, and was in %s", o.t.path, o.k.Folder)
		}
	}
	if done, err := o.rescanned(ctx); err != nil || !done {
		return false, err
	}
	there, err := o.onDisk(ctx)
	if err != nil || len(there) < len(o.k.Files) && o.k.Tries < undoTries {
		return false, err // or its app would fetch what it doesn't see
	}
	var files []arr.HeldFile
	labels := map[int]arr.Label{}
	for i, f := range there {
		files, labels[f.ID] = append(files, f), o.k.Files[i].Label
	}
	o.relabel(ctx, files, func(f arr.HeldFile) arr.Label { return labels[f.ID] })
	if o.k.Monitored {
		return true, o.app.GoOn(ctx, o.k.ID)
	}
	return true, nil
}

// dropStreams removes the streams that did get in place, which the title would leave behind.
func (o *turner) dropStreams(ctx context.Context) error {
	now, err := o.copiesOf(ctx, o.k.Kind, o.k.ID)
	if err != nil {
		return err
	}
	old, err := o.onDisk(ctx)
	if err != nil {
		return err
	}
	gone := map[int]bool{}
	for _, f := range old {
		gone[f.ID] = true // never those
	}
	for _, h := range now.have {
		if h.file == 0 || gone[h.file] || !holds(o.k.Drop, h.from.Hash) {
			continue
		}
		gone[h.file] = true
		if err := o.app.DeleteFile(ctx, h.file); err != nil {
			return err
		}
	}
	return nil
}

// cancel takes a title back that nothing was downloaded of for good yet, along with the streams it has.
func (o *turner) cancel(ctx context.Context) error {
	keeps, err := o.store.Keeps(ctx)
	if err != nil {
		return err
	}
	if _, pending := keeps[o.key]; !pending && o.t.files && !o.t.managed {
		return o.to(ctx, store.OffLooking) // it has arrived since
	}
	if !o.t.managed {
		if err := o.adding(ctx, ""); err != nil || o.k.Stage != store.OffCancel || !o.k.Tried.IsZero() && o.now().Sub(o.k.Tried) < tryAgain {
			return err
		}
		coming, err := o.queuedFor(ctx, o.k.Kind, o.k.ID)
		if err != nil {
			return err
		}
		for _, d := range coming {
			if err := o.drop(forTheirs(ctx, true), o.k.Kind, o.k.ID, d); err != nil {
				return err
			}
		}
		to, err := o.placeFor(ctx)
		if err != nil {
			return err
		}
		if err := o.app.Unmonitor(ctx, []int{o.k.ID}); err != nil {
			return err
		}
		o.k.StreamProfile = to.Profile
		if err := o.pointAt(ctx, to.Root); err != nil {
			return err
		}
		if !o.t.managed {
			return errors.New("its app didn't take the tag")
		}
		o.k.Tries = 0
	}
	if done, err := o.rescanned(ctx); err != nil || !done {
		return err
	}
	if !o.t.files && o.k.Tries < rescans {
		return nil
	}
	if err := o.store.DropKeep(ctx, o.key); err != nil {
		return err
	}
	return o.streaming(ctx)
}
