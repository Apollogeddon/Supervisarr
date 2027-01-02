package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// A swap that the user asks for keeps the old copy until the new one is there and fine. supervisarr never
// deletes the old file itself: Radarr or Sonarr does when it's told to import the new one, as the last
// thing before it puts that in its place. All of it is in the database, so that a restart picks it up.

const (
	// importTries is how often an import may fail before the old copy stays.
	importTries = 3
	// grabTries is how often a release may fail to grab.
	grabTries = 3
	// tryAgain is the wait before another try of either, and how long an import whose start wasn't
	// noted is left to finish.
	tryAgain = 2 * time.Minute
	// missingFor is how long a download may be gone. A client that is starting has none for a while.
	missingFor = 15 * time.Minute
	// troubleFor is how long the app may have trouble with a copy that has arrived.
	troubleFor = 3 * time.Hour
	// leaveFor is how long an old torrent may stay in an app's queue before it's left there.
	leaveFor = 24 * time.Hour
	// tellFor is how long a swap that went wrong is shown.
	tellFor = 3 * 24 * time.Hour
	// importWait is how many seconds to wait for an import before looking at it later.
	importWait = 30
)

// youChose is why a release that the user picked is grabbed.
const youChose = "you chose it to replace what you have"

var (
	// ErrSwapping means that a title has a swap on its way already.
	ErrSwapping = errors.New("a swap is on its way already")
	// errSuperseded means that a swap isn't there any more, or is another.
	errSuperseded = errors.New("the swap was dropped")
)

// SwapEvery is how often to look at the swaps that are on their way.
const SwapEvery = 15 * time.Second

// swapsInPass has the swaps go on during a pass, which can be long. No sooner than between passes, as how often a step is
// tried stands for the time that an app gets.
func (s *Supervisor) swapsInPass(ctx context.Context) {
	if since := s.now().Sub(s.swapped); since < 0 || since >= SwapEvery {
		s.Swaps(ctx)
	}
}

// Swaps takes every swap on its way as far as it goes for now.
func (s *Supervisor) Swaps(ctx context.Context) {
	defer func() { s.swapped = s.now() }()
	defer s.keepOffs(ctx)
	swaps, err := s.store.Replacing(ctx)
	unreadable, err2 := s.store.Unreadable(ctx)
	if err := errors.Join(err, err2); err != nil {
		s.log.Error("could not read the swaps", "err", err)
		return
	}
	if len(unreadable) > 0 {
		s.warnOnce("a swap could not be read, so it's left out, and its torrents are kept. Another swap of the title takes its place", "swaps", slices.Sorted(maps.Keys(unreadable)))
	}
	s.streamLate(ctx, len(swaps) > 0)
	if len(swaps) == 0 {
		return
	}
	s.stepping.Lock()
	defer s.stepping.Unlock()
	for key, r := range swaps {
		if ctx.Err() != nil {
			return
		}
		if err := s.step(ctx, key); err != nil && !errors.Is(err, errSuperseded) && ctx.Err() == nil {
			s.warnEvery("could not go on with a swap, trying again soon", key, "title", r.Title, "err", err)
		}
	}
}

// swapKey is where the swap of a title is kept.
func (s *Supervisor) swapKey(ctx context.Context, kind string, id int) string {
	return s.key(ctx, kind, id)
}

// editSwap changes a swap, whatever else goes on with it. change reports whether to keep it.
func (s *Supervisor) editSwap(ctx context.Context, key string, change func(*store.Replacing) bool) error {
	s.swapLock.Lock()
	defer s.swapLock.Unlock()
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return err
	}
	r, ok := swaps[key]
	if !ok {
		return errSuperseded
	}
	if !change(&r) {
		return s.store.DropReplacing(ctx, key)
	}
	return s.store.SetReplacing(ctx, key, r)
}

// begin starts a swap, unless one is on its way.
func (s *Supervisor) begin(ctx context.Context, r store.Replacing) error {
	key := s.swapKey(ctx, r.Kind, r.ID)
	if off, err := s.turningOff(ctx, r.Kind, r.ID); err != nil || off && !r.Left {
		return cmp.Or(err, ErrSwapping)
	}
	s.swapLock.Lock()
	defer s.swapLock.Unlock()
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return err
	}
	if old, ok := swaps[key]; ok && !old.Looking {
		if !old.Settled() {
			return ErrSwapping
		}
		r.Leave = old.Leave
	}
	r.At = s.now().UTC().Round(0)
	return s.store.SetReplacing(ctx, key, r)
}

// StopSwap calls off what hasn't moved yet of a swap, and forgets one that is over.
func (s *Supervisor) StopSwap(ctx context.Context, kind string, id int) error {
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	return s.stopSwap(ctx, kind, id)
}

func (s *Supervisor) stopSwap(ctx context.Context, kind string, id int) error {
	key := s.swapKey(ctx, kind, id)
	err := s.editSwap(ctx, key, func(r *store.Replacing) bool {
		r.Stopped = true
		return !r.Looking && r.Ended.IsZero()
	})
	if errors.Is(err, errSuperseded) {
		return ErrNothingToSwap
	}
	// Right away if it can be. What goes on already sees it in between, and the next step otherwise.
	if err == nil && s.stepping.TryLock() {
		defer s.stepping.Unlock()
		if err := s.step(context.WithoutCancel(ctx), key); err != nil && !errors.Is(err, errSuperseded) {
			s.log.Warn("could not stop a swap yet, trying again soon", "err", err)
		}
	}
	return err
}

// failSwap has a swap give up on a download.
func (s *Supervisor) failSwap(ctx context.Context, kind string, id int, hash, why string) error {
	return s.editSwap(ctx, s.swapKey(ctx, kind, id), func(r *store.Replacing) bool {
		for i := range r.Parts {
			if p := &r.Parts[i]; !p.Ended && strings.EqualFold(p.Hash, hash) {
				p.Why = why
			}
		}
		return true
	})
}

// swappingNow returns the episodes that a swap has yet to finish with, or 0 for a film.
func (s *Supervisor) swappingNow(ctx context.Context, kind string, id int) (map[int]bool, error) {
	swaps, err := s.store.Replacing(ctx)
	out := map[int]bool{}
	for _, p := range swaps[s.swapKey(ctx, kind, id)].Parts {
		for _, u := range p.Moving {
			if !p.Ended {
				out[u.Episode] = true
			}
		}
	}
	return out, err
}

// mover takes one swap further.
type mover struct {
	*Supervisor
	key  string
	swap store.Replacing
}

func (s *Supervisor) step(ctx context.Context, key string) error {
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return err
	}
	r, ok := swaps[key]
	switch {
	case !ok || r.Looking:
		return nil
	case !r.Ended.IsZero():
		if s.now().Sub(r.Ended) > tellFor {
			return s.editSwap(ctx, key, func(*store.Replacing) bool { return false })
		}
		return nil
	}
	ctx = forTheirs(s.forID(ctx, r.Kind, r.Known, r.Title), r.Theirs)
	if s.dry(ctx) || key != s.swapKey(ctx, r.Kind, r.ID) {
		return nil // it goes on when the title is live again
	}
	m := &mover{s, key, r}
	var errs []error
	for i := range m.swap.Parts {
		p := &m.swap.Parts[i]
		if p.Ended {
			continue
		}
		if err := m.part(ctx, p); errors.Is(err, ErrUnknownTitle) {
			return m.abandon(ctx)
		} else if err != nil {
			errs = append(errs, err)
		}
		if err := m.save(ctx); err != nil {
			return err
		}
	}
	err = m.finish(ctx)
	if errors.Is(err, ErrUnknownTitle) {
		return m.abandon(ctx)
	}
	return errors.Join(append(errs, err)...)
}

// save keeps how far it is, and learns whether the user called it off.
func (m *mover) save(ctx context.Context) error {
	at := m.swap.At
	superseded := false
	// A restart must find what was just done.
	err := m.editSwap(context.WithoutCancel(ctx), m.key, func(now *store.Replacing) bool {
		if superseded = !now.At.Equal(at); superseded {
			return true
		}
		m.swap.Stopped = m.swap.Stopped || now.Stopped
		*now = m.swap
		return true
	})
	if superseded {
		return errSuperseded
	}
	return err
}

// app returns the one that has the title, or nil if it isn't configured any more.
func (m *mover) app() *arr.Client {
	switch {
	case m.swap.Kind == kindFilm && m.radarr != nil:
		return &m.radarr.Client
	case m.swap.Kind == kindShow && m.sonarr != nil:
		return &m.sonarr.Client
	}
	return nil
}

// copiesOf reads what there is of the title, as long as the same app or supervisarr still looks after it.
func (m *mover) copiesOf(ctx context.Context, kind string, id int) (copies, error) {
	o, err := m.Supervisor.copiesOf(ctx, kind, id)
	if err == nil && o.theirs != m.swap.Theirs {
		return o, ErrUnknownTitle
	}
	return o, err
}

func (m *mover) name(u store.Moving) string {
	if m.swap.Kind == kindFilm {
		return m.swap.Title
	}
	return episodeName(m.swap.Title, arr.Episode{Season: u.Season, Number: u.Number})
}

func (m *mover) searchKey(ctx context.Context, u store.Moving) string {
	if m.swap.Kind == kindFilm {
		return m.Supervisor.key(ctx, kindFilm, m.swap.ID)
	}
	return m.Supervisor.key(ctx, "episode", u.Episode)
}

// grabbed is the new download as the checks of files take it.
func (m *mover) grabbed(p *store.Part) grabbed {
	d := grabbed{kind: m.swap.Kind, id: m.swap.ID, title: m.swap.Title, hash: p.Hash, name: p.Release.Title, wanted: map[int]bool{}}
	for _, u := range p.Moving {
		if u.Episode != 0 {
			d.wanted[u.Episode] = true
		}
	}
	return d
}

func (m *mover) part(ctx context.Context, p *store.Part) error {
	o, err := m.copiesOf(ctx, m.swap.Kind, m.swap.ID)
	if err != nil {
		return err
	}
	if p.Hash == "" && !p.Grabbed.IsZero() {
		// The answer to its grab was lost, or the indexer didn't say its hash. Before the look below, as the
		// app may have imported it by now.
		p.Hash = m.grabbedAs(p, o)
		m.streamGrabbed(ctx, m.swap.Kind, m.swap.ID, p.Hash, 1)
	}
	if o, err = m.onceKnown(ctx, o, func(o copies) bool {
		return slices.ContainsFunc(p.Moving, func(u store.Moving) bool { return replacedOtherwise(p, u, o) })
	}); err != nil {
		return err
	}
	for i := range p.Moving {
		if err := m.look(ctx, p, &p.Moving[i], o); err != nil {
			return err
		}
	}
	switch over := !slices.ContainsFunc(p.Moving, func(u store.Moving) bool { return !u.Over() }); {
	case p.Importing():
		return nil
	case over:
		return m.end(ctx, p, o)
	case m.swap.Stopped:
		return m.giveUp(ctx, p, o, store.Gone)
	case p.Why != "":
		return m.giveUp(ctx, p, o, store.Kept)
	case p.Grabbed.IsZero():
		return m.get(ctx, p)
	case p.Hash == "":
		m.confirm(p)
		return nil
	}
	if err := m.dropLate(ctx, p, o); err != nil {
		return err
	}
	if err := m.arrive(ctx, p); err != nil {
		return err
	}
	// So that what is over is tidied up at once.
	if !p.Importing() && (p.Why != "" || !slices.ContainsFunc(p.Moving, func(u store.Moving) bool { return !u.Over() })) {
		if o, err = m.copiesOf(ctx, m.swap.Kind, m.swap.ID); err != nil {
			return err
		}
		if p.Why != "" {
			return m.giveUp(ctx, p, o, store.Kept)
		}
		return m.end(ctx, p, o)
	}
	return nil
}

// onceKnown reads the copies again while any was replaced otherwise: an app that imports one by itself has a file for a
// moment before it says what that is from.
func (m *mover) onceKnown(ctx context.Context, o copies, otherwise func(copies) bool) (copies, error) {
	for try := 0; try < 10 && otherwise(o); try++ {
		err := m.sleep(ctx, time.Second)
		if err == nil {
			o, err = m.copiesOf(ctx, m.swap.Kind, m.swap.ID)
		}
		if err != nil {
			return o, err
		}
	}
	return o, nil
}

// replacedOtherwise reports whether an episode or film has another file than before, and not from the swap.
func replacedOtherwise(p *store.Part, u store.Moving, o copies) bool {
	h, _ := o.of(u.Episode)
	waits := u.Over() || u.State == store.Importing || u.State == store.Restoring || p.Hash == ""
	return !waits && h.file != 0 && u.File != 0 && h.file != u.File && !strings.EqualFold(h.from.Hash, p.Hash)
}

// look sees what the app has now of an episode or film.
func (m *mover) look(ctx context.Context, p *store.Part, u *store.Moving, o copies) error {
	h, _ := o.of(u.Episode)
	switch {
	case u.Over():
		return nil
	case u.State == store.Importing || u.State == store.Restoring:
		return m.outcome(ctx, p, u)
	case h.file != 0 && h.file != u.File && p.Hash != "" && strings.EqualFold(h.from.Hash, p.Hash):
		return m.moved(ctx, u) // the app took it by itself, as it's better
	case h.file == u.File:
		return nil
	case h.file == 0 && m.swap.Left: // the app has noticed that it isn't in the title's folder any more
		u.File = 0
	case h.file != 0 && u.File == 0: // the old one got here first
		u.File, u.Old, u.Hash, u.Path, u.Quality, u.Languages = h.file, h.names, h.from.Hash, h.from.Path, h.quality, h.languages
	case h.file != 0:
		u.State, u.Why = store.Gone, "it was replaced some other way"
	case m.went(u):
		u.File, u.Went = 0, true // along with the other episodes in the same file
		return m.wantAgain(ctx, []store.Moving{*u})
	default:
		u.State, u.Why = store.Gone, "you deleted it"
	}
	return nil
}

// went reports whether the old file of an episode is gone for the sake of another episode in it.
func (m *mover) went(u *store.Moving) bool {
	if m.swap.Left {
		return false
	}
	return u.Went || m.shared(u, store.Moved, store.Importing, store.Restoring, store.Lost) || u.File != 0 && slices.ContainsFunc(m.swap.Parts, func(p store.Part) bool {
		return slices.ContainsFunc(p.Moving, func(other store.Moving) bool {
			return other.Episode != u.Episode && other.File == u.File && other.Took
		})
	})
}

// shared reports whether another episode of the same old file is in one of those states.
func (m *mover) shared(u *store.Moving, states ...string) bool {
	return u.File != 0 && slices.ContainsFunc(m.swap.Parts, func(p store.Part) bool {
		return slices.ContainsFunc(p.Moving, func(other store.Moving) bool {
			return other.Episode != u.Episode && other.File == u.File && slices.Contains(states, other.State)
		})
	})
}

func (m *mover) moved(ctx context.Context, u *store.Moving) error {
	if m.swap.Never {
		for _, name := range u.Old {
			if err := m.store.SwapOut(ctx, m.swapKey(ctx, m.swap.Kind, m.swap.ID), name, m.now()); err != nil {
				return err
			}
		}
	}
	if m.swap.Theirs {
		if err := m.leaveAlone(ctx, *u); err != nil {
			return err
		}
	}
	u.State = store.Moved
	m.leave(u.Hash)
	return nil
}

// leave has a torrent go once nothing uses it.
func (m *mover) leave(hash string) {
	if slices.ContainsFunc(m.swap.Stay, func(h string) bool { return strings.EqualFold(h, hash) }) {
		return
	}
	if hash != "" && !slices.ContainsFunc(m.swap.Leave, func(h string) bool { return strings.EqualFold(h, hash) }) {
		m.swap.Leave = append(m.swap.Leave, hash)
	}
}

// get grabs the release of a part.
func (m *mover) get(ctx context.Context, p *store.Part) error {
	if m.now().Sub(p.Tried) < tryAgain || !m.swap.Theirs && m.noRoom(m.swap.Kind) {
		return nil
	}
	p.Grabbed = m.now()
	if err := m.save(ctx); err != nil || m.swap.Stopped {
		p.Grabbed = time.Time{}
		return err
	}
	// The apps pick the download client by the tags that a title had when they searched, which was before it became a
	// stream, and they only remember what they found for half an hour.
	again := m.swap.Left
	var err error
	if !again {
		err = m.send(ctx, p)
		var status *arr.StatusError
		again = errors.As(err, &status) && status.Code == http.StatusNotFound
	}
	searched := true
	if again {
		if err = m.findAgain(ctx, p); err != nil {
			searched = false
		} else if p.Why == "" {
			err = m.send(ctx, p)
		}
	}
	switch {
	case errors.Is(err, errPaused):
		p.Grabbed, p.Tried = time.Time{}, m.now() // which isn't a failure of the release
		return nil
	case errors.Is(err, errTurnedDown):
		p.Hash = p.Release.Hash
		p.Why = "it had the wrong files"
	case err != nil && searched && mayHaveGrabbed(err):
		m.log.Warn("no answer to a grab, looking for its download", "title", m.swap.Title, "err", err)
	case err != nil:
		p.Grabbed, p.Tried = time.Time{}, m.now()
		if p.Tries++; p.Tries >= grabTries {
			p.Why = "it could not be sent to your client"
		}
	default:
		p.Hash = p.Release.Hash
	}
	return nil
}

func (m *mover) send(ctx context.Context, p *store.Part) error {
	r := p.Release
	t := store.Target{Kind: m.swap.Kind, ID: m.swap.ID, Title: m.swap.Title, Season: p.Season}
	if m.swap.Kind == kindShow {
		r.Wanted = nil
		for _, u := range p.Moving {
			if !u.Over() {
				r.Wanted = append(r.Wanted, u.Episode)
			}
		}
	}
	return m.grab(ctx, m.app(), t, r, youChose)
}

// errPaused means that the indexer that a release is on can't be asked for it now.
var errPaused = errors.New("its indexer is paused")

// findAgain searches for a release that the app has forgotten.
func (m *mover) findAgain(ctx context.Context, p *store.Part) error {
	// Without a name it could be any of them.
	paused := func(off []string) bool {
		return slices.Contains(off, p.Release.Indexer) || p.Release.Indexer == "" && len(off) > 0
	}
	if off, err := m.lately(ctx, m.swap.Kind); err == nil && paused(off) {
		return errPaused
	}
	found, without, err := m.searchWith(ctx, m.swap.Kind, arr.Delay{}, func() ([]arr.Release, error) { return m.searchFor(ctx, m.swap.Kind, m.swap.ID, p.Season, p.Episode) })
	if err != nil {
		return err
	}
	i := slices.IndexFunc(found, func(r arr.Release) bool { return r.GUID == p.Release.GUID && r.IndexerID == p.Release.IndexerID })
	if i < 0 && paused(without) {
		return errPaused
	}
	if i < 0 {
		p.Why = "your indexers don't have it any more"
		return nil
	}
	p.Release = found[i]
	return nil
}

// searchFor asks the indexers for a film, a season, or an episode.
func (s *Supervisor) searchFor(ctx context.Context, kind string, id, season, episode int) ([]arr.Release, error) {
	if kind == kindFilm {
		m, err := s.radarr.Movie(ctx, id)
		if err != nil {
			return nil, err
		}
		return s.searchMovie(ctx, id, m.Profile)
	}
	show, err := s.sonarr.One(ctx, id)
	if err != nil {
		return nil, err
	}
	if episode != 0 {
		return s.searchEpisode(ctx, episode, show.Profile)
	}
	found, err := s.searchSeason(ctx, id, season, show.Profile)
	if err != nil {
		return nil, err
	}
	return s.readAgain(ctx, id, found), nil
}

func (s *Supervisor) searchMovie(ctx context.Context, id, profile int) ([]arr.Release, error) {
	found, err := s.radarr.SearchMovie(ctx, id)
	return weighed(ctx, &s.radarr.Client, profile, found, err)
}

func (s *Supervisor) searchSeason(ctx context.Context, id, season, profile int) ([]arr.Release, error) {
	found, err := s.sonarr.SearchSeason(ctx, id, season)
	found, err = s.rightSeason(ctx, found, err)
	return weighed(ctx, &s.sonarr.Client, profile, found, err)
}

func (s *Supervisor) searchEpisode(ctx context.Context, id, profile int) ([]arr.Release, error) {
	found, err := s.sonarr.SearchEpisode(ctx, id)
	found, err = s.rightSeason(ctx, found, err)
	return weighed(ctx, &s.sonarr.Client, profile, found, err)
}

// weighed rates the quality of what a search found by the profile of the title that it was for.
func weighed(ctx context.Context, app *arr.Client, profile int, found []arr.Release, err error) ([]arr.Release, error) {
	if err != nil || len(found) == 0 {
		return found, err
	}
	profiles, err := app.Profiles(ctx)
	if err != nil {
		return nil, err
	}
	profiles.Weigh(found, profile)
	return found, nil
}

// mayHaveGrabbed reports whether an app could have grabbed a release all the same, as its answer was lost.
func mayHaveGrabbed(err error) bool {
	var status *arr.StatusError
	if errors.As(err, &status) {
		return status.Code == http.StatusBadGateway || status.Code == http.StatusGatewayTimeout // from a proxy
	}
	var sent *url.Error
	var op *net.OpError
	return errors.As(err, &sent) && (!errors.As(err, &op) || op.Op != "dial")
}

// grabbedAs returns the ID of the download that the app has a grab on record as, or "".
func (m *mover) grabbedAs(p *store.Part, o copies) string {
	return o.past.GrabbedAs(p.Release.Title, p.Grabbed.Add(-10*time.Minute))
}

// confirm grabs a release again once there has been no sign of its download for a while.
func (m *mover) confirm(p *store.Part) {
	if m.now().Sub(p.Grabbed) < tryAgain {
		return
	}
	p.Grabbed, p.Tried = time.Time{}, p.Grabbed // so the next try doesn't wait any longer
	if p.Tries++; p.Tries >= grabTries {
		p.Why = "it could not be sent to your client"
	}
}

// dropLate drops the old copies that are still on their way, now that something takes their place. One
// with episodes that aren't part of the swap goes on.
func (m *mover) dropLate(ctx context.Context, p *store.Part, o copies) error {
	taken := map[int]bool{}
	for _, part := range m.swap.Parts {
		for _, u := range part.Moving {
			if part.Hash != "" && !u.Over() || u.State == store.Moved {
				taken[u.Episode] = true
			}
		}
	}
	for i := range p.Moving {
		u := &p.Moving[i]
		if u.Over() || u.File != 0 || u.Hash == "" || strings.EqualFold(u.Hash, p.Hash) {
			continue
		}
		old := grabbed{kind: m.swap.Kind, id: m.swap.ID, title: m.swap.Title, hash: u.Hash}
		q, ok, err := m.queuedAs(ctx, old)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if m.swap.Kind == kindShow {
			_, episodes, err := m.sonarr.Downloading(ctx, u.Hash)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(episodes, func(e int) bool { return !taken[e] && o.past.GrabbedFor(e, u.Hash) }) {
				continue
			}
		}
		if err := m.wantAgain(ctx, p.Moving); err != nil {
			return err
		}
		if err := m.drop(ctx, m.swap.Kind, m.swap.ID, q); err != nil {
			return err
		}
		m.leave(u.Hash)
	}
	return nil
}

// wantAgain notes that what goes now isn't the user's doing.
func (m *mover) wantAgain(ctx context.Context, units []store.Moving) error {
	for _, u := range units {
		if u.Over() {
			continue
		}
		if err := m.store.WantAgain(ctx, m.searchKey(ctx, u), m.now().Add(afterSwap)); err != nil {
			return err
		}
	}
	return nil
}

// giveUp ends what hasn't moved yet of a part. The old copies stay.
func (m *mover) giveUp(ctx context.Context, p *store.Part, o copies, state string) error {
	var keys []string
	var without []store.Moving
	for i := range p.Moving {
		u := &p.Moving[i]
		if u.Over() {
			continue
		}
		u.State = state
		if h, _ := o.of(u.Episode); h.file == 0 {
			keys = append(keys, m.searchKey(ctx, *u)) // there's nothing to keep, so it's looked for as before
			without = append(without, *u)
		}
	}
	if err := m.store.ForgetSearches(ctx, keys...); err != nil {
		return err
	}
	if m.swap.Theirs {
		if err := m.findAgainByApp(ctx, without); err != nil {
			return err
		}
	}
	return m.end(ctx, p, o)
}

// end tidies up after a part.
func (m *mover) end(ctx context.Context, p *store.Part, o copies) error {
	moved, lost := 0, 0
	for i := range p.Moving {
		u := &p.Moving[i]
		// Its old copy can't stay when that went with another episode's.
		if h, _ := o.of(u.Episode); h.file == 0 && !u.Took && (u.State == store.Kept || u.State == store.Gone) && m.went(u) {
			if err := m.lost(ctx, u, "its old file also had an episode that did get a new copy"); err != nil {
				return err
			}
		}
		switch u.State {
		case store.Moved:
			moved++
		case store.Lost:
			lost++
		}
	}
	var err error
	if moved > 0 {
		err = m.clearMoved(ctx, p)
	} else {
		err = m.dropNew(ctx, p, o)
	}
	if err != nil {
		return err
	}
	p.Ended = true
	what := m.swap.Title
	if len(p.Moving) == 1 {
		what = m.name(p.Moving[0])
	}
	of := ""
	if len(p.Moving) > 1 {
		of = fmt.Sprintf(", for %d of %d episodes", moved, len(p.Moving))
	}
	why := p.Why
	for _, u := range p.Moving {
		if why == "" && u.State != store.Moved {
			why = u.Why
		}
	}
	did, stopped, failed := acts(m.swap)
	switch {
	case lost > 0:
		_ = m.act(ctx, "lose", m.swap.Kind, what, "there is no copy of it any more, so it's looked for again: "+p.Release.Title, nil)
	case moved > 0:
		_ = m.act(ctx, did, m.swap.Kind, what, "you have "+p.Release.Title+" now"+of, nil)
	case m.swap.Stopped:
		_ = m.act(ctx, stopped, m.swap.Kind, what, "you stopped getting "+p.Release.Title, nil)
	default:
		_ = m.act(ctx, failed, m.swap.Kind, what, strings.TrimSuffix(why+": ", ": ")+": "+p.Release.Title, nil)
	}
	return nil
}

// clearMoved has the app stop waiting for a download that all there was to take came from.
func (m *mover) clearMoved(ctx context.Context, p *store.Part) error {
	q, ok, err := m.queuedAs(ctx, m.grabbed(p))
	if err != nil {
		return err
	}
	if ok {
		if p.Path == "" {
			p.Path = q.Path
		}
		if err := m.app().ClearDownload(ctx, q.QueueID); err != nil {
			return err
		}
	}
	if m.swap.Kind == kindShow && p.Path != "" && p.Release.FullSeason && !m.swap.Theirs {
		return m.store.KeepPack(ctx, m.swapKey(ctx, kindShow, m.swap.ID), store.Pack{Hash: p.Hash, Name: p.Release.Title, Path: p.Path})
	}
	return nil
}

// dropNew removes a new download that nothing came from, unless the client had it before or something
// else uses it.
func (m *mover) dropNew(ctx context.Context, p *store.Part, o copies) error {
	if p.Grabbed.IsZero() {
		return nil
	}
	d := m.grabbed(p)
	if d.hash == "" {
		// The app may still be at it, with nothing on record yet.
		if d.hash = cmp.Or(m.grabbedAs(p, o), p.Release.Hash); d.hash == "" {
			return nil
		}
	}
	q, ok, err := m.queuedAs(ctx, d)
	if err == nil && !ok && m.now().Sub(p.Grabbed) < tryAgain {
		if ok, err = m.waitQueued(ctx, d); ok && err == nil { // the app is slow to list a new one
			q, ok, err = m.queuedAs(ctx, d)
		}
	}
	switch {
	case err != nil:
		return err
	case ok:
		return m.drop(ctx, m.swap.Kind, m.swap.ID, q)
	}
	m.useLock.Lock()
	defer m.useLock.Unlock()
	if stays, err := m.mustStay(ctx, m.swap.Kind, m.swap.ID, d.hash); err != nil || stays {
		return err
	}
	ours, err := m.store.LastSearch(ctx, newKey(d.hash))
	if err != nil || ours.IsZero() {
		return err
	}
	return m.torrents.Delete(ctx, d.hash)
}

// abandon drops a swap of a title that supervisarr doesn't manage any more. The old torrents stay, and so
// does a new one that something was, or may have been, imported from: the app has forgotten that by now.
func (m *mover) abandon(ctx context.Context) error {
	for i := range m.swap.Parts {
		p := &m.swap.Parts[i]
		moved := slices.ContainsFunc(p.Moving, func(u store.Moving) bool { return u.State == store.Moved })
		if !p.Ended && !p.Importing() && !moved && m.app() != nil {
			if err := m.dropNew(ctx, p, copies{}); err != nil {
				m.log.Warn("could not drop the download of a swap", "title", m.swap.Title, "err", err)
			}
		}
	}
	return m.editSwap(ctx, m.key, func(*store.Replacing) bool { return false })
}

// finish removes the old torrents that nothing uses any more, and the swap once all of it is done.
func (m *mover) finish(ctx context.Context) error {
	if len(m.swap.Leave) > 0 {
		if _, err := m.copiesOf(ctx, m.swap.Kind, m.swap.ID); err != nil {
			return err
		}
	}
	var later []string
	for _, hash := range m.swap.Leave {
		if m.waitsFor(hash) {
			later = append(later, hash)
			continue
		}
		done, err := m.dropOld(ctx, hash)
		if errors.Is(err, ErrUnknownTitle) {
			return err
		}
		if err != nil {
			m.log.Warn("could not remove an old download yet", "title", m.swap.Title, "err", err)
		}
		if !done {
			later = append(later, hash)
		}
	}
	m.swap.Leave = later
	if slices.ContainsFunc(m.swap.Parts, func(p store.Part) bool { return !p.Ended }) {
		return m.save(ctx)
	}
	if m.swap.Waited.IsZero() {
		m.swap.Waited = m.now()
	}
	if len(later) > 0 && m.now().Sub(m.swap.Waited) < leaveFor {
		return m.save(ctx)
	}
	if m.swap.Troubled() || m.swap.Left {
		m.swap.Ended = m.now()
		return m.save(ctx)
	}
	return m.editSwap(ctx, m.key, func(*store.Replacing) bool { return false })
}

// waitsFor reports whether an episode that is still to move has its old copy from a torrent.
func (m *mover) waitsFor(hash string) bool {
	return slices.ContainsFunc(m.swap.Parts, func(p store.Part) bool {
		return !p.Ended && slices.ContainsFunc(p.Moving, func(u store.Moving) bool { return !u.Over() && strings.EqualFold(u.Hash, hash) })
	})
}

// anyWaitsFor reports whether a swap of any title waits for a torrent, or has yet to move something that may
// have to be put back from it.
func (m *mover) anyWaitsFor(ctx context.Context, hash string) (bool, error) {
	swaps, err := m.store.Replacing(ctx)
	if err != nil || waitedFor(swaps)[strings.ToLower(hash)] {
		return true, err
	}
	for _, r := range swaps {
		if other := (&mover{swap: r}); !r.Looking && other.waitsFor(hash) {
			return true, nil
		}
	}
	return false, nil
}

// dropOld removes a torrent that a swap took everything from, if supervisarr brought it and nothing else
// uses it. It reports whether that is settled, either way.
func (m *mover) dropOld(ctx context.Context, hash string) (done bool, err error) {
	old := leftover{kind: m.swap.Kind, title: m.swap.Title, hash: hash, name: hash, key: m.swapKey(ctx, m.swap.Kind, m.swap.ID)}
	for _, p := range m.swap.Parts {
		for _, u := range p.Moving {
			if strings.EqualFold(u.Hash, hash) && len(u.Old) > 0 {
				old.name = u.Old[0]
			}
		}
	}
	if m.swap.Theirs {
		if old.past, err = m.pastOf(ctx, m.swap.Kind, m.swap.ID); err != nil {
			return false, err
		}
	}
	return m.dropUnused(ctx, old, func(ours time.Time) (bool, error) {
		if maybe, err := m.untraced(ctx, m.swap.Kind, m.swap.ID, ours); err != nil || maybe {
			return maybe, err
		}
		// Only then is it sure that the app hadn't forgotten yet what it said nothing of.
		_, err := m.copiesOf(ctx, m.swap.Kind, m.swap.ID)
		return false, err
	})
}

// leftover is a torrent that a title no longer needs.
type leftover struct {
	kind, title string
	hash, name  string
	past        arr.Past  // of the title, if its app looks after it
	key         string    // what the packs of the title are kept under
	brought     time.Time // when it was added, for a title whose app has forgotten it
}

// dropUnused removes a torrent if supervisarr brought it and nothing uses it. mayUse has the last word on
// whether the title still does, given when the torrent was grabbed. It reports whether that is settled,
// either way.
func (s *Supervisor) dropUnused(ctx context.Context, old leftover, mayUse func(ours time.Time) (bool, error)) (done bool, err error) {
	if s.torrents == nil {
		return true, nil
	}
	if !s.useLock.TryLock() {
		return false, nil // something starts to use it, maybe
	}
	defer s.useLock.Unlock()
	hash := old.hash
	ours, err := s.broughtAt(ctx, old.past, hash)
	if err == nil && ours.IsZero() && isTheirs(ctx) {
		var had time.Time
		if had, err = s.store.LastSearch(ctx, hadKey(hash)); had.IsZero() {
			ours = old.brought
		}
	}
	if err != nil || ours.IsZero() {
		return err == nil, err
	}
	if waits, err := (&mover{Supervisor: s}).anyWaitsFor(ctx, hash); err != nil || waits {
		return false, err
	}
	if maybe, err := s.inUnreadable(ctx, hash); err != nil || maybe {
		return false, err
	}
	if now, err := s.taking(ctx, hash); err != nil || now {
		return false, err
	}
	if s.radarr != nil {
		if _, ok, err := s.radarr.Downloading(ctx, hash); err != nil || ok {
			return false, err
		}
	}
	if s.sonarr != nil {
		if _, episodes, err := s.sonarr.Downloading(ctx, hash); err != nil || len(episodes) > 0 {
			return false, err
		}
	}
	if used, err := s.playsFrom(ctx, hash); err != nil || used {
		return err == nil, err
	}
	if maybe, err := mayUse(ours); err != nil || maybe {
		return err == nil, err
	}
	if elsewhere, err := s.store.PackElsewhere(ctx, hash, old.key); err != nil || elsewhere {
		return err == nil, err
	}
	if _, err := s.torrents.Files(ctx, hash); errors.Is(err, qbit.ErrNotFound) {
		return true, s.store.ForgetPack(ctx, hash)
	} else if err != nil {
		return false, err
	}
	err = s.act(ctx, "remove old", old.kind, old.title, "nothing uses it any more: "+old.name, func() error {
		return errors.Join(s.torrents.Delete(ctx, hash), s.store.ForgetPack(ctx, hash))
	})
	return err == nil, err
}

// playsFrom reports whether the file that any film or episode has now came from a torrent.
func (s *Supervisor) playsFrom(ctx context.Context, hash string) (bool, error) {
	if s.radarr != nil {
		imports, err := s.radarr.ImportsFrom(ctx, hash)
		if err != nil {
			return true, err
		}
		for _, i := range imports {
			if file, from, err := s.fileOf(ctx, kindFilm, i.Movie, 0); err != nil || file != 0 && strings.EqualFold(from.Hash, hash) {
				return true, err
			}
		}
	}
	if s.sonarr == nil {
		return false, nil
	}
	imports, err := s.sonarr.ImportsFrom(ctx, hash)
	if err != nil {
		return true, err
	}
	shows := map[int]bool{}
	for _, i := range imports {
		shows[i.Series] = true
	}
	for show := range shows {
		past, err := s.sonarr.Past(ctx, show)
		if err != nil {
			return true, err
		}
		episodes, err := s.sonarr.Episodes(ctx, show)
		if err != nil {
			return true, err
		}
		for _, e := range episodes {
			if e.HasFile && strings.EqualFold(past.Origin(e.ID).Hash, hash) {
				return true, nil
			}
		}
	}
	return false, nil
}

// fileOf returns the file that a film or episode has now, or 0, and where it came from.
func (s *Supervisor) fileOf(ctx context.Context, kind string, id, episode int) (int, arr.Origin, error) {
	file, past, err := s.fileAndPast(ctx, kind, id, episode)
	return file, past.Origin(episode), err
}

func (s *Supervisor) fileAndPast(ctx context.Context, kind string, id, episode int) (int, arr.Past, error) {
	file := 0
	var past arr.Past
	var err error
	if kind == kindFilm {
		m, err := s.movie(ctx, id)
		if err != nil && !errors.Is(err, ErrUnknownTitle) {
			return 0, arr.Past{}, err
		}
		if m.HasFile {
			file = m.File.ID
		}
		past, err = s.radarr.Past(ctx, id)
		return file, past, err
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		return 0, arr.Past{}, err
	}
	for _, e := range episodes {
		if e.ID == episode && e.HasFile {
			file = e.FileID
		}
	}
	past, err = s.sonarr.Past(ctx, id)
	return file, past, err
}
