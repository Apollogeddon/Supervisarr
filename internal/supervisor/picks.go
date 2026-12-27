package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// The best suggestions are fetched before anyone asks, to be played from a row in Plex. Such a pick has a
// tag of its own, so nothing else here takes it for one of the user's titles. It becomes one when it's
// played or put on the watchlist, and only one that never was is ever removed with its files.

const (
	// pickKept is how long a pick waits in Plex to be played.
	pickKept = 14 * 24 * time.Hour
	// pickAgain is when a title that came to nothing can be picked again.
	pickAgain = 60 * 24 * time.Hour
	// A pick is given up on when it can't be searched for in pickSearch, when its download is nowhere to be
	// seen after pickStart, or isn't done after pickDone.
	pickSearch = 6 * time.Hour
	pickStart  = time.Hour
	pickDone   = 48 * time.Hour
	// pickSure is how long a title has to be gone for that to be believed, and pickDoubt when to look again
	// after something spoke against removing it.
	pickSure  = time.Hour
	pickDoubt = 6 * time.Hour
	// pickMany is how many can go in one pickSure and still be the user's doing.
	pickMany = 2
	// pickTries is how many titles may be looked for in a day, for each that may be fetched.
	pickTries = 3
	// dropWithin is how long the torrents of a pick that is gone are tried to be removed.
	dropWithin = 7 * 24 * time.Hour
	// importSlack is how much later than its import a file may say that it was added.
	importSlack = 10 * time.Minute
)

// trial is what became of a search for a title that is only a suggestion.
type trial struct {
	searched bool
	trouble  bool // it says nothing about the title
	grabbed  int
}

type trialKey struct{}

// asTrial returns the context for what is done about a title that is only a suggestion.
func asTrial(ctx context.Context) (context.Context, *trial) {
	t := &trial{}
	return context.WithValue(ctx, trialKey{}, t), t
}

// trialOf returns nil for one of the user's titles.
func trialOf(ctx context.Context) *trial {
	t, _ := ctx.Value(trialKey{}).(*trial)
	return t
}

// picks returns the titles that are only suggestions so far, by the IDs that TMDB and TVDB have them under.
func (s *Supervisor) picks(ctx context.Context) (map[titleKey]store.Pick, error) {
	all, err := s.store.Picks(ctx)
	out := map[titleKey]store.Pick{}
	for _, p := range all {
		if p.Live() {
			out[titleKey{p.Kind, p.Known}] = p
		}
	}
	return out, err
}

// pickApp is the part of either app that picks need beyond what the user's titles do.
type pickApp interface {
	Shelved(ctx context.Context) ([]arr.Shelved, error)
	RemoveWithFiles(ctx context.Context, id int) error
	AddTag(ctx context.Context, id, tag int) error
	DropTag(ctx context.Context, id, tag int) error
	Rescan(ctx context.Context, id int) error
	Past(ctx context.Context, id int) (arr.Past, error)
	Files(ctx context.Context, id int) ([]arr.HeldFile, error)
}

func (s *Supervisor) pickApp(kind string) (pickApp, *arr.Client) {
	if kind == kindFilm {
		return s.radarr, &s.radarr.Client
	}
	return s.sonarr, &s.sonarr.Client
}

// removeKeeping removes a title from its app, with any files left where they are.
func (s *Supervisor) removeKeeping(ctx context.Context, kind string, id int) error {
	if kind == kindFilm {
		return s.radarr.RemoveMovie(ctx, id)
	}
	return s.sonarr.RemoveSeries(ctx, id)
}

// takeOver makes a pick one of the user's titles. The user's tag comes first, so that a title that got no
// further isn't taken for a mere suggestion.
func (s *Supervisor) takeOver(ctx context.Context, kind string, id int, title string, watched, picked int, why string) error {
	app, _ := s.pickApp(kind)
	return s.act(ctx, "take over", kind, title, why, func() error {
		if err := app.AddTag(ctx, id, watched); err != nil {
			return err
		}
		return app.DropTag(ctx, id, picked)
	})
}

// claimPicks makes the picks that are on the watchlist the user's, in lib too.
func (s *Supervisor) claimPicks(ctx context.Context, titles []title, lib *library) error {
	live, err := s.picks(ctx)
	if err != nil || len(live) == 0 && !s.cfg.ForYouRows.Enabled {
		return err
	}
	on := map[titleKey]bool{}
	for _, t := range titles {
		if t.id != 0 {
			on[titleKey{kindOf(t.Type), t.id}] = true
		}
	}
	s.pickLock.Lock()
	defer s.pickLock.Unlock()
	claim := func(kind string, id int, d arr.Details, tags []int, watched, picked int) ([]int, error) {
		key := titleKey{kind, appID(kind, d)}
		if !managed(tags, picked) || !on[key] {
			return tags, nil
		}
		ctx := s.forTitle(ctx, kind, d)
		if err := s.takeOver(ctx, kind, id, d.Title, watched, picked, "it's on your watchlist"); err != nil || s.dry(ctx) {
			return tags, err
		}
		tags = append(slices.DeleteFunc(slices.Clone(tags), func(t int) bool { return t == picked || t == watched }), watched)
		if p, ok := live[key]; ok {
			return tags, s.pickIsYours(ctx, p)
		}
		return tags, nil
	}
	var errs []error
	if s.radarr != nil {
		tag, err := s.radarr.Tag(ctx, s.cfg.ForYouRows.Tag)
		errs = append(errs, err)
		for i, m := range lib.movies {
			lib.movies[i].Tags, err = claim(kindFilm, m.ID, m.Details, m.Tags, lib.forMovies.Tag, tag)
			errs = append(errs, err)
		}
	}
	if s.sonarr != nil {
		tag, err := s.sonarr.Tag(ctx, s.cfg.ForYouRows.Tag)
		errs = append(errs, err)
		for i, sh := range lib.series {
			lib.series[i].Tags, err = claim(kindShow, sh.ID, sh.Details, sh.Tags, lib.forTV.Tag, tag)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Supervisor) pickIsYours(ctx context.Context, p store.Pick) error {
	p.Over, p.Yours, p.Why, p.Hashes = s.now(), true, "it's yours", nil
	return s.store.SavePick(ctx, p)
}

// wantPick puts a pick on the watchlist, for the next pass to take on. It reports whether the title is one.
func (s *Supervisor) wantPick(ctx context.Context, f Found, why string) (bool, error) {
	s.pickLock.Lock()
	defer s.pickLock.Unlock()
	picks, err := s.picks(ctx)
	p, ok := picks[titleKey{f.Kind, appID(f.Kind, f.Details)}]
	if err != nil || !ok {
		return false, err
	}
	return true, s.act(ctx, "request", f.Kind, f.Title, why, func() error { return s.plex.AddToWatchlist(ctx, p.ID) })
}

// keepPick has a pick kept for good. It reports whether the title is one.
func (s *Supervisor) keepPick(ctx context.Context, f Found, room bool) (bool, error) {
	s.pickLock.Lock()
	defer s.pickLock.Unlock()
	picks, err := s.picks(ctx)
	p, ok := picks[titleKey{f.Kind, appID(f.Kind, f.Details)}]
	if err != nil || !ok || p.App == 0 {
		return false, err
	}
	if !room {
		return true, ErrNowhereToKeep
	}
	_, client := s.pickApp(f.Kind)
	watched, err := client.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return true, err
	}
	picked, err := client.Tag(ctx, s.cfg.ForYouRows.Tag)
	if err != nil {
		return true, err
	}
	if watched == 0 || picked == 0 {
		return true, ErrUnknownTitle
	}
	if s.dry(ctx) {
		return true, s.takeOver(ctx, f.Kind, p.App, f.Title, watched, picked, "you asked to keep it")
	}
	// First, as a pass that finds the title without this would let go of it.
	if err := s.store.AddKeep(ctx, s.key(ctx, f.Kind, p.App), store.Keep{Kind: f.Kind, ID: p.App, At: s.now()}); err != nil {
		return true, err
	}
	if err := s.takeOver(ctx, f.Kind, p.App, f.Title, watched, picked, "you asked to keep it"); err != nil {
		return true, errors.Join(err, s.store.DropKeep(ctx, s.key(ctx, f.Kind, p.App)))
	}
	return true, s.pickIsYours(ctx, p)
}

// rows takes the picks one step further.
type rows struct {
	*Supervisor
	server   *plex.Client
	lib      *library // with only the picks, and their tag
	watched  map[string]int
	titles   map[string][]arr.Shelved // everything in each app that answered
	picks    []*store.Pick
	marks    map[feed.Key]store.Mark
	deadline time.Time
	searched bool // for a pick, which is once in a pass
}

// keepRows looks after the picks and the rows that show them.
func (s *Supervisor) keepRows(ctx context.Context, lib *library, deadline time.Time) error {
	if !s.cfg.ForYouRows.Enabled {
		return nil
	}
	r := &rows{Supervisor: s, server: plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token), deadline: deadline, titles: map[string][]arr.Shelved{}}
	r.watched = map[string]int{kindFilm: lib.forMovies.Tag, kindShow: lib.forTV.Tag}
	picks, err := s.store.Picks(ctx)
	if err != nil {
		return err
	}
	for _, p := range picks {
		if !p.Live() && len(p.Hashes) == 0 && s.now().Sub(p.Over) > pickAgain {
			if err := r.forget(ctx, p); err != nil {
				return err
			}
			continue
		}
		r.picks = append(r.picks, &p)
	}
	if r.marks, err = s.marked(ctx); err != nil {
		return err
	}
	r.readApps(ctx, lib)
	r.tidy(ctx)
	for _, p := range r.picks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if ctx := r.about(ctx, p); p.Live() && !s.dry(ctx) {
			r.warn(p, r.advance(ctx, p))
		}
	}
	if err := r.show(ctx); err != nil {
		s.log.Warn("could not see to the rows in Plex, trying again soon", "err", err)
	}
	r.dropLeft(ctx)
	return errors.Join(r.start(ctx), ctx.Err())
}

func (r *rows) forget(ctx context.Context, p store.Pick) error {
	if r.cfg.DryRun {
		return nil
	}
	return r.store.ForgetPick(ctx, p.Kind, p.ID)
}

// still reports whether a title is only a suggestion yet, which the user can change on the web page while a
// pass goes on. It needs pickLock.
func (r *rows) still(ctx context.Context, p *store.Pick) (bool, error) {
	picks, err := r.Supervisor.picks(ctx)
	_, ok := picks[titleKey{p.Kind, p.Known}]
	return ok, err
}

// about returns the context for what is done about a pick.
func (r *rows) about(ctx context.Context, p *store.Pick) context.Context {
	return r.forID(ctx, p.Kind, p.Known, p.Title)
}

func (r *rows) warn(p *store.Pick, err error) {
	if err != nil {
		r.log.Warn("could not go on with a suggestion, trying again soon", "title", p.Title, "err", err)
	}
}

func (r *rows) save(ctx context.Context, p *store.Pick) error {
	if r.dry(ctx) {
		return nil
	}
	return r.store.SavePick(ctx, *p)
}

func (r *rows) over(ctx context.Context, p *store.Pick, why string) error {
	p.Over, p.Why = r.now(), why
	return r.save(ctx, p)
}

// readApps reads what the apps have. Nothing happens to the picks of one that doesn't answer.
func (r *rows) readApps(ctx context.Context, lib *library) {
	r.lib = &library{forMovies: lib.forMovies, forTV: lib.forTV}
	for kind, at := range map[string]*place{kindFilm: &r.lib.forMovies, kindShow: &r.lib.forTV} {
		at.Tag = 0
		if !r.has(kind) {
			continue
		}
		app, client := r.pickApp(kind)
		titles, err := app.Shelved(ctx)
		if err == nil {
			at.Tag, err = client.Tag(ctx, r.cfg.ForYouRows.Tag)
		}
		if err == nil && at.Tag == 0 && !r.cfg.DryRun {
			at.Tag, err = client.CreateTag(serverWide(ctx), r.cfg.ForYouRows.Tag)
		}
		if err == nil && at.Tag != 0 && at.Tag == r.watched[kind] {
			err = errors.New("the tags of the watchlist and of the suggestions are the same")
		}
		if err != nil {
			r.log.Warn("leaving the suggestions of an app alone for now", "kind", kind, "err", err)
			at.Tag = 0
			continue
		}
		r.titles[kind] = titles
	}
	for _, m := range lib.movies {
		if t := r.titleOf(kindFilm, m.TMDB); t != nil && r.isPick(kindFilm, *t) {
			r.lib.movies = append(r.lib.movies, m)
		}
	}
	for _, sh := range lib.series {
		if t := r.titleOf(kindShow, sh.TVDB); t != nil && r.isPick(kindShow, *t) {
			r.lib.series = append(r.lib.series, sh)
		}
	}
}

func (r *rows) placeOf(kind string) place {
	if kind == kindFilm {
		return r.lib.forMovies
	}
	return r.lib.forTV
}

// isPick reports whether a title has the tag of the picks, and not that of the watchlist.
func (r *rows) isPick(kind string, t arr.Shelved) bool {
	return managed(t.Tags, r.placeOf(kind).Tag) && !managed(t.Tags, r.watched[kind])
}

// titleOf returns what an app has by TMDB's or TVDB's ID, or nil.
func (r *rows) titleOf(kind string, known int) *arr.Shelved {
	i := slices.IndexFunc(r.titles[kind], func(t arr.Shelved) bool { return known != 0 && appID(kind, t.Details) == known })
	if i < 0 {
		return nil
	}
	return &r.titles[kind][i]
}

// tidy looks after the downloads of the picks, as a pass does after those of the user's titles.
func (r *rows) tidy(ctx context.Context) {
	ctx, _ = asTrial(ctx)
	for _, do := range []func(context.Context, *library) error{r.checkQueued, r.chooseQueued, r.clearPacks} {
		if err := do(ctx, r.lib); err != nil {
			r.log.Warn("could not look after the suggestions on their way", "err", err)
		}
	}
}

// advance takes a pick on until its file is there.
func (r *rows) advance(ctx context.Context, p *store.Pick) error {
	if _, ok := r.titles[p.Kind]; !ok {
		return nil
	}
	t := r.titleOf(p.Kind, p.Known)
	if t == nil {
		return r.lost(ctx, p)
	}
	if !r.isPick(p.Kind, *t) || p.App != 0 && p.App != t.ID {
		// Somebody took it on in the app, or the last pass didn't get further than that.
		return r.pickIsYoursNow(ctx, p)
	}
	if !p.Lost.IsZero() || p.App == 0 || !p.Leaving.IsZero() {
		// One that was about to be removed and is still there gets asked about again.
		p.Lost, p.App, p.Leaving, p.Hashes = time.Time{}, t.ID, time.Time{}, nil
		if err := r.save(ctx, p); err != nil {
			return err
		}
	}
	if !p.Arrived.IsZero() {
		return nil
	}
	if p.Grabbed.IsZero() {
		return r.lookFor(ctx, p, t)
	}
	if t.HasFiles() {
		return nil
	}
	since := r.now().Sub(p.Grabbed)
	queued, err := r.downloads(ctx, p)
	if err != nil {
		return err
	}
	if len(queued) > 0 && since > pickDone || len(queued) == 0 && since > pickStart {
		// It may have arrived since the app was asked.
		app, _ := r.pickApp(p.Kind)
		if titles, err := app.Shelved(ctx); err != nil || slices.ContainsFunc(titles, func(t arr.Shelved) bool { return t.ID == p.App && t.HasFiles() }) {
			return err
		}
		return r.passOver(ctx, p, queued, "its download came to nothing")
	}
	return nil
}

func (r *rows) pickIsYoursNow(ctx context.Context, p *store.Pick) error {
	p.Yours, p.Hashes = true, nil
	return r.over(ctx, p, "it's yours")
}

// lost deals with a pick that its app doesn't have. The user may have removed it there.
func (r *rows) lost(ctx context.Context, p *store.Pick) error {
	switch {
	case !p.Leaving.IsZero():
		return r.over(ctx, p, "nobody played it")
	case len(r.titles[p.Kind]) == 0 && p.App != 0:
		return nil // it says that it has nothing at all
	case p.Lost.IsZero():
		p.Lost = r.now()
		return r.save(ctx, p)
	case r.now().Sub(p.Lost) < pickSure:
		return nil
	case p.App != 0:
		if err := r.markPick(ctx, p, store.Had); err != nil {
			return err
		}
		return r.over(ctx, p, "it was removed in its app")
	}
	return r.over(ctx, p, "its app didn't add it")
}

// markPick has a pick never suggested again, unless the user already said something about it.
func (r *rows) markPick(ctx context.Context, p *store.Pick, why store.Mark) error {
	key := feed.Key{Kind: p.Kind, ID: p.ID}
	if _, ok := r.marks[key]; ok {
		return nil
	}
	r.marks[key] = why
	return r.mark(ctx, feed.Title{Key: key, Name: p.Title, Year: p.Year}, why)
}

// downloads returns what is on its way for a pick.
func (r *rows) downloads(ctx context.Context, p *store.Pick) ([]arr.Download, error) {
	if p.Kind == kindFilm {
		queued, err := r.radarr.QueuedMovies(ctx)
		if d, ok := queued[p.App]; ok {
			return []arr.Download{d}, err
		}
		return nil, err
	}
	queued, err := r.sonarr.QueuedEpisodes(ctx)
	var out []arr.Download
	for _, d := range queued {
		if d.Series == p.App {
			out = append(out, d)
		}
	}
	return out, err
}

// lookFor searches for a pick, or gives up on it.
func (r *rows) lookFor(ctx context.Context, p *store.Pick, t *arr.Shelved) error {
	used, err := r.usedBefore(ctx, p, t)
	if err != nil {
		return err
	}
	if used {
		// They are the user's, and removing the title later must not take them along.
		return r.passOver(ctx, p, nil, "there are files of it already")
	}
	if r.now().Sub(p.At) > pickSearch {
		return r.passOver(ctx, p, nil, "it couldn't be searched for")
	}
	if r.searched || !r.now().Before(r.deadline) {
		return nil
	}
	ctx, try := asTrial(ctx)
	if p.Kind == kindFilm {
		err = r.lookForFilm(ctx, p)
	} else {
		err = r.lookForShow(ctx, p)
	}
	r.searched = r.searched || try.searched
	switch {
	case try.grabbed > 0:
		p.Grabbed = r.now()
		return errors.Join(err, r.save(context.WithoutCancel(ctx), p))
	case errors.Is(err, errNotOut):
		return r.passOver(ctx, p, nil, "it isn't out yet")
	case err != nil || !try.searched || try.trouble:
		return err
	}
	return r.passOver(ctx, p, nil, "no good copy of it turned up")
}

// usedBefore reports whether there was something in a title's folder before anything was fetched for it.
func (r *rows) usedBefore(ctx context.Context, p *store.Pick, t *arr.Shelved) (bool, error) {
	if t.HasFiles() || !t.In(p.Root) {
		return true, nil
	}
	_, client := r.pickApp(p.Kind)
	return client.InUse(ctx, p.Root, t.Path)
}

var errNotOut = errors.New("the film isn't out yet")

func (r *rows) lookForFilm(ctx context.Context, p *store.Pick) error {
	movies, err := r.radarr.Movies(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(movies, func(m arr.Movie) bool { return m.ID == p.App })
	if i < 0 {
		return nil
	}
	if !movies[i].IsAvailable {
		return errNotOut
	}
	queued, err := r.radarr.QueuedMovies(ctx)
	if err != nil || queued.Has(p.App) {
		return err
	}
	if r.delay, err = r.radarr.Delay(ctx, r.lib.forMovies.Tag); err != nil {
		return err
	}
	return r.fetchMovie(ctx, movies[i])
}

func (r *rows) lookForShow(ctx context.Context, p *store.Pick) error {
	shows, err := r.sonarr.Series(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == p.App })
	if i < 0 {
		return nil
	}
	queued, err := r.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return err
	}
	if r.delay, err = r.sonarr.Delay(ctx, r.lib.forTV.Tag); err != nil {
		return err
	}
	return r.fetchShow(ctx, shows[i], queued, r.deadline)
}

// passOver takes a pick without a file out of its app, to try the next one.
func (r *rows) passOver(ctx context.Context, p *store.Pick, queued []arr.Download, why string) error {
	r.pickLock.Lock()
	defer r.pickLock.Unlock()
	if still, err := r.still(ctx, p); err != nil || !still {
		return err
	}
	err := r.act(ctx, "pass over", p.Kind, p.Title, why, func() error {
		dropped := map[string]bool{}
		for _, d := range queued {
			// The episodes of a pack are one download.
			if d.Hash != "" && dropped[d.Hash] {
				continue
			}
			dropped[d.Hash] = true
			if err := r.drop(ctx, p.Kind, p.App, d); err != nil {
				return err
			}
		}
		return r.removeKeeping(ctx, p.Kind, p.App)
	})
	if err != nil {
		return err
	}
	return r.over(ctx, p, why)
}

// plexRow is one of the rows that Plex has, by the kind of its titles and as a pick has it.
type plexRow struct{ kind, row string }

var plexRows = []plexRow{{kindFilm, ""}, {kindShow, ""}, {kindFilm, store.RowOutNow}, {kindShow, store.RowOutNow}}

// leastNew is how many titles a row of new ones gets before the one for the user goes first.
const leastNew = 6

func (w plexRow) heading() string {
	return map[plexRow]string{
		{kindFilm, ""}: feed.FilmsForYou, {kindShow, ""}: feed.ShowsForYou, {kindFilm, store.RowOutNow}: feed.FilmsOutNow, {kindShow, store.RowOutNow}: feed.ShowsOutNow,
	}[w]
}

// size is how many titles a row has once it's full.
func (r *rows) size(w plexRow) int {
	c := r.cfg.ForYouRows
	return map[plexRow]int{
		{kindFilm, ""}: c.Films, {kindShow, ""}: c.Shows, {kindFilm, store.RowOutNow}: c.FilmsOutNow, {kindShow, store.RowOutNow}: c.ShowsOutNow,
	}[w]
}

// slots is how many more titles a row takes.
func (r *rows) slots(w plexRow) int {
	n := r.size(w)
	for _, p := range r.picks {
		if (plexRow{p.Kind, p.Row}) != w || !p.Live() || !p.Played.IsZero() || turnedDown(r.marks[feed.Key{Kind: p.Kind, ID: p.ID}]) {
			continue
		}
		// One that Plex never shows can't be looked after, and mustn't take a place for good.
		if p.Arrived.IsZero() && !p.Grabbed.IsZero() && r.now().Sub(p.Grabbed) > 2*pickDone {
			continue
		}
		n--
	}
	return n
}

// start picks the next title, or in a dry run says which ones it would.
func (r *rows) start(ctx context.Context) error {
	tries, got := 0, 0
	for _, p := range r.picks {
		if r.now().Sub(p.At) < 24*time.Hour {
			tries++
		}
		if r.now().Sub(p.Grabbed) < 24*time.Hour {
			got++
		}
		if p.Live() && p.Grabbed.IsZero() {
			return nil // one at a time
		}
	}
	perDay := r.cfg.ForYouRows.PerDay
	if !r.cfg.DryRun && (r.searched || got >= perDay || tries >= pickTries*perDay || !r.now().Before(r.deadline)) {
		return nil
	}
	saved, _, err := r.savedFeed(ctx)
	if err != nil {
		return err
	}
	// The emptiest row for its size goes first.
	order := slices.DeleteFunc(slices.Clone(plexRows), func(w plexRow) bool { return r.slots(w) <= 0 })
	empty := func(w plexRow) float64 { return float64(r.slots(w)) / float64(r.size(w)) }
	slices.SortStableFunc(order, func(a, b plexRow) int { return cmp.Compare(empty(b), empty(a)) })
	for _, w := range order {
		if _, ok := r.titles[w.kind]; !ok || r.placeOf(w.kind).full {
			continue
		}
		if ok, err := r.sameClients(ctx, w.kind); err != nil {
			return err
		} else if !ok {
			continue
		}
		if done, err := r.startOne(ctx, w, r.nextFor(w, saved)); err != nil || done {
			return err
		}
	}
	return nil
}

// nextFor returns the titles that can be picked for a row, the best first. The other row of the same kind of
// title gets its share of those that both could have.
func (r *rows) nextFor(w plexRow, saved savedFeed) []feed.Pick {
	you, lately := plexRow{w.kind, ""}, plexRow{w.kind, store.RowOutNow}
	open := func(w plexRow) []feed.Pick {
		return slices.DeleteFunc(slices.Clone(saved.forPlex(w.heading())), func(p feed.Pick) bool { return !r.open(p.Title) })
	}
	if r.slots(lately) <= 0 {
		return open(you)
	}
	size := r.size(lately)
	forYou, fresh := feed.Share(open(you), open(lately), r.slots(you), min(leastNew, size)-(size-r.slots(lately)))
	if w == lately {
		return fresh
	}
	return forYou
}

// sameClients reports whether picks go to the download client that the user's titles go to.
func (r *rows) sameClients(ctx context.Context, kind string) (bool, error) {
	_, client := r.pickApp(kind)
	picks, err := client.ClientsFor(ctx, r.placeOf(kind).Tag)
	if err != nil {
		return false, err
	}
	yours, err := client.ClientsFor(ctx, r.watched[kind])
	if err != nil || slices.Equal(picks, yours) {
		return err == nil, err
	}
	if r.placeOf(kind).Tag == 0 {
		return true, nil // a dry run, before there is a tag
	}
	app := "Radarr"
	if kind == kindShow {
		app = "Sonarr"
	}
	r.warnOnce(fmt.Sprintf("no suggestions are fetched for Plex, as %s would send them to another download client than your titles: give the client with the tag %s the tag %s too",
		app, r.cfg.Watchlist.Tag, r.cfg.ForYouRows.Tag))
	return false, nil
}

func (r *rows) startOne(ctx context.Context, w plexRow, from []feed.Pick) (done bool, err error) {
	left := r.slots(w)
	for _, c := range from {
		if left == 0 {
			return false, nil
		}
		if w.row != "" {
			c.Reason += ", for " + w.heading()
		}
		known, err := r.fresh(ctx, c.Title)
		if err != nil {
			return false, err
		}
		if known == 0 {
			continue
		}
		ctx := r.forID(ctx, w.kind, known, c.Name)
		if r.dry(ctx) {
			if err := r.act(ctx, "pick", w.kind, c.Name, c.Reason, nil); err != nil {
				return false, err
			}
			if r.cfg.DryRun {
				left--
			}
			continue
		}
		return true, r.begin(ctx, w, c, known)
	}
	return false, nil
}

// open reports whether a title is out, and neither answered nor picked lately.
func (r *rows) open(t feed.Title) bool {
	_, answered := r.marks[t.Key]
	return !answered && !t.Released.After(r.now()) &&
		!slices.ContainsFunc(r.picks, func(p *store.Pick) bool { return p.Kind == t.Kind && p.ID == t.ID })
}

// fresh returns TMDB's or TVDB's ID of a title that can be picked, and 0 for another.
func (r *rows) fresh(ctx context.Context, t feed.Title) (int, error) {
	if !r.open(t) {
		return 0, nil
	}
	known, tvdb, err := r.plexIDs(ctx, t.ID)
	if status := (*plex.StatusError)(nil); errors.As(err, &status) && status.Code == http.StatusNotFound {
		return 0, nil // it mustn't stand in the way of the rest
	}
	if t.Kind == kindShow {
		known = tvdb
	}
	if err != nil || known == 0 || r.titleOf(t.Kind, known) != nil {
		return 0, err
	}
	r.mu.Lock()
	wanted := r.watchlist[titleKey{t.Kind, known}]
	r.mu.Unlock()
	if wanted {
		return 0, nil // on its way as one of the user's
	}
	if t.Kind == kindFilm && r.now().Sub(t.Released) < inCinemas {
		if home, err := r.atHome(ctx, known); err != nil || !home {
			return 0, err
		}
	}
	return known, nil
}

// inCinemas is how long after its release a film may only be in cinemas.
const inCinemas = 365 * 24 * time.Hour

// atHome reports whether a film can be had outside cinemas, before it's added and searched for in vain. Plex
// only knows when it was released. Radarr is asked once a day about each.
func (s *Supervisor) atHome(ctx context.Context, tmdb int) (bool, error) {
	return cachedFor(ctx, s, fmt.Sprint("at home ", tmdb), 24*time.Hour, func() (bool, error) {
		d, err := s.radarr.LookUp(ctx, tmdb)
		var status *arr.StatusError
		if errors.As(err, &status) && status.Code >= 400 && status.Code < 500 && status.Code != http.StatusUnauthorized {
			return false, nil // it doesn't know the film
		}
		return d.AtHome(s.now()), err
	})
}

// begin adds a title to its app and searches for it.
func (r *rows) begin(ctx context.Context, w plexRow, c feed.Pick, known int) error {
	to := r.placeOf(c.Kind).Placement
	on, ok, err := r.choose(ctx, title{Item: plex.Item{RatingKey: c.ID, Title: c.Name, Type: plexTypeOf(c.Kind), Year: c.Year}, id: known})
	if err != nil {
		return err
	}
	if ok {
		to.Root = on.root
	}
	p := &store.Pick{Kind: c.Kind, Row: w.row, ID: c.ID, Title: c.Name, Year: c.Year, Known: known, Root: to.Root, At: r.now()}
	// First, so that it's known to be a pick whatever happens next.
	if err := r.save(ctx, p); err != nil {
		return err
	}
	r.picks = append(r.picks, p)
	err = r.act(ctx, "pick", c.Kind, c.Name, c.Reason, func() error {
		if c.Kind == kindFilm {
			return r.radarr.AddMovie(ctx, known, c.Name, c.Year, to)
		}
		return r.sonarr.AddSeries(ctx, known, to)
	})
	var status *arr.StatusError
	if errors.Is(err, arr.ErrNotFound) || errors.As(err, &status) && status.Code >= 400 && status.Code < 500 {
		return r.over(ctx, p, "its app didn't take it")
	}
	if err != nil {
		return err
	}
	app, _ := r.pickApp(c.Kind)
	titles, err := app.Shelved(ctx)
	if err != nil {
		return err
	}
	if r.titles[c.Kind] = titles; r.titleOf(c.Kind, known) == nil {
		return nil // the next pass has another look
	}
	return r.advance(ctx, p)
}

// hashesOf returns the torrents that the files of a pick came from.
func (r *rows) hashesOf(ctx context.Context, p *store.Pick) ([]string, error) {
	app, _ := r.pickApp(p.Kind)
	past, err := app.Past(ctx, p.App)
	if err != nil {
		return nil, err
	}
	ids := []int{0}
	if p.Kind == kindShow {
		episodes, err := r.sonarr.Episodes(ctx, p.App)
		if err != nil {
			return nil, err
		}
		ids = nil
		for _, e := range episodes {
			ids = append(ids, e.ID)
		}
	}
	var out []string
	for _, id := range ids {
		if hash := strings.ToLower(past.Origin(id).Hash); hash != "" && !slices.Contains(out, hash) {
			out = append(out, hash)
		}
	}
	return out, nil
}

// dropLeft removes the torrents of the picks that are gone, once nothing uses them.
func (r *rows) dropLeft(ctx context.Context) {
	for _, p := range r.picks {
		ctx := r.about(ctx, p)
		// Its app may take a moment to forget what it imported, which would look like it's in use.
		if p.Live() || len(p.Hashes) == 0 || r.dry(ctx) || r.now().Sub(p.Over) < pickSure {
			continue
		}
		if _, ok := r.titles[p.Kind]; !ok {
			continue
		}
		var left []string
		for _, hash := range p.Hashes {
			done, err := r.dropUnused(ctx, leftover{p.Kind, p.Title, hash, "the one that " + p.Title + " came from", r.key(ctx, p.Kind, p.App)}, func(ours time.Time) (bool, error) {
				again := r.titleOf(p.Kind, p.Known)
				if again == nil {
					return false, nil
				}
				return r.untraced(ctx, p.Kind, again.ID, ours)
			})
			if r.warn(p, err); !done || err != nil {
				left = append(left, hash)
			}
		}
		if len(left) == len(p.Hashes) && r.now().Sub(p.Over) < dropWithin {
			continue
		}
		if p.Hashes = left; r.now().Sub(p.Over) >= dropWithin {
			p.Hashes = nil // they stay, for the user to remove
		}
		r.warn(p, r.save(ctx, p))
	}
}
