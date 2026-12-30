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
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Removing a title for good is the one thing that deletes files because the user said so. Radarr or Sonarr
// does the deleting. What was asked is saved first and each step can be done again, so that a pass finishes
// what a failure or a restart cut short.

// Why a title isn't removed, or not all of it yet.
var (
	ErrNoPlex        = errors.New("couldn't take the title off the Plex watchlist, so nothing was deleted")
	ErrSharedFolder  = errors.New("the title's folder has more in it than the title")
	ErrRemovingLater = errors.New("the title is off the watchlist, and the rest is removed later")
	// errRemoved stops a pass that was under way from fetching anything more for it.
	errRemoved = errors.New("the title was removed")
)

const (
	// plexLag is how long Plex may go on listing what was taken off the watchlist.
	plexLag = 2 * time.Minute
	// tidyFor is how long the torrents of a title that is gone may be in use before they're left alone.
	tidyFor = 24 * time.Hour
	// maxOwn is more downloads than a title ever has on their way.
	maxOwn = 1000
)

// Remove takes a title off the watchlist and out of Radarr or Sonarr, and deletes its files and the downloads
// that nothing else uses. It can be added again.
func (s *Supervisor) Remove(ctx context.Context, kind string, id int) error {
	if s.client(kind) == nil || id <= 0 {
		return ErrUnknownTitle
	}
	s.removing.Lock()
	defer s.removing.Unlock()
	t, err := s.subject(ctx, kind, id)
	if errors.Is(err, ErrUnknownTitle) {
		// Pressed twice, or it went wrong only after that.
		if all, err := s.store.Removals(ctx); err != nil || !all[fmt.Sprintf("%s/%d", kind, id)].Gone.IsZero() {
			return err
		}
	}
	if err != nil {
		return err
	}
	if ctx, err = s.picked(ctx, kind, t.Details); err != nil {
		return err
	}
	if err := s.ownFolder(ctx, kind, id); err != nil {
		return err
	}
	if s.dry(ctx) {
		if err := s.act(ctx, "delete", kind, t.Title, "you asked to; its files too", nil); err != nil {
			return err
		}
		return ErrDryRun
	}
	key := s.key(ctx, kind, id)
	r := store.Removal{Kind: kind, ID: id, Known: appID(kind, t.Details), Title: t.Title, Theirs: !t.managed}
	if err := s.noteRemoval(ctx, key, r); err != nil {
		return err
	}
	// Whoever asked may leave the page meanwhile.
	ctx = context.WithoutCancel(ctx)
	err = s.finishRemoval(ctx, key, &r)
	switch {
	case errors.Is(err, ErrNoPlex), errors.Is(err, ErrSharedFolder):
		return errors.Join(err, s.store.DropRemoval(ctx, key))
	case err != nil && r.Gone.IsZero():
		if !errors.Is(err, ErrRemovingLater) {
			s.log.Error("could not remove all of a title, trying again later", "title", t.Title, "err", err)
			err = errors.Join(ErrRemovingLater, err)
		}
		return err
	case err != nil:
		s.log.Warn("could not remove the downloads of a title yet, trying again later", "title", t.Title, "err", err)
	}
	return nil
}

// noteRemoval saves a removal once no grab is halfway. Later ones see it.
func (s *Supervisor) noteRemoval(ctx context.Context, key string, r store.Removal) error {
	s.offLock.Lock()
	defer s.offLock.Unlock()
	// Its app only knows one of the folders that its files are in, and would leave the rest behind.
	if turning, err := s.turningOff(ctx, r.Kind, r.ID); err != nil || turning {
		return cmp.Or(err, ErrTurning)
	}
	s.useLock.Lock()
	defer s.useLock.Unlock()
	return s.store.SetRemoval(ctx, key, r)
}

// beingRemoved reports whether a title is on its way out, or gone already.
func (s *Supervisor) beingRemoved(ctx context.Context, kind string, id int) (bool, error) {
	all, err := s.store.Removals(ctx)
	_, ok := all[s.key(ctx, kind, id)]
	return ok, err
}

// finishRemoval does what is left to do of a removal, and saves how far it came.
func (s *Supervisor) finishRemoval(ctx context.Context, key string, r *store.Removal) error {
	ctx = forTheirs(ctx, r.Theirs)
	if r.Off.IsZero() {
		if err := s.unlist(ctx, r); err != nil {
			return fmt.Errorf("%w: %w", ErrNoPlex, err)
		}
		r.Off = s.now()
		if err := s.store.SetRemoval(ctx, key, *r); err != nil {
			return err
		}
	}
	if r.Gone.IsZero() {
		if err := s.erase(ctx, key, r); err != nil {
			return err
		}
		if err := s.store.ForgetKnown(ctx, store.TitleKey{Kind: r.Kind, ID: r.Known}); err != nil {
			return err
		}
		r.Gone = s.now()
		if err := s.store.SetRemoval(ctx, key, *r); err != nil {
			return err
		}
	}
	return s.tidy(ctx, key, r)
}

// unlist takes a title that is removed for good off the watchlist, and sees to it that For You doesn't suggest it.
func (s *Supervisor) unlist(ctx context.Context, r *store.Removal) error {
	d := arr.Details{Title: r.Title}
	if r.Kind == kindFilm {
		d.TMDB = r.Known
	} else {
		d.TVDB = r.Known
	}
	keys, err := s.offWatchlist(ctx, r.Kind, d, "you removed the title")
	if err != nil || !s.ForYouOn() {
		return err
	}
	if len(keys) == 0 {
		key, err := s.onPlex(ctx, Found{Kind: r.Kind, Details: d})
		if err != nil {
			s.log.Warn("could not find a removed title on Plex, so For You may suggest it", "title", r.Title, "err", err)
			return nil
		}
		keys = []string{key}
	}
	var had []store.Marked
	for _, key := range keys {
		had = append(had, store.Marked{Kind: r.Kind, ID: key, Title: r.Title, Mark: store.Had, At: s.now()})
	}
	return s.store.Remember(ctx, had)
}

// offWatchlist takes a title off the Plex watchlist, and returns Plex's keys for it: none when it wasn't on it.
func (s *Supervisor) offWatchlist(ctx context.Context, kind string, d arr.Details, why string) ([]string, error) {
	items, err := s.listed(ctx, kind, d)
	var keys []string
	for _, item := range items {
		if err := s.act(ctx, "unlist", kind, d.Title, why, func() error { return s.plex.RemoveFromWatchlist(ctx, item.RatingKey) }); err != nil {
			return nil, err
		}
		keys = append(keys, item.RatingKey)
	}
	if err == nil && !s.dry(ctx) {
		s.relist(kind, d, false)
	}
	return keys, err
}

// listed returns what the watchlist has for a title. It's an error when it can't be sure.
func (s *Supervisor) listed(ctx context.Context, kind string, d arr.Details) ([]plex.Item, error) {
	items, err := s.plex.Watchlist(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the watchlist: %w", err)
	}
	var out []plex.Item
	for _, item := range items {
		if item.Type != plexTypeOf(kind) {
			continue
		}
		tmdb, tvdb, err := s.plexIDs(ctx, item.RatingKey)
		if err != nil {
			return nil, fmt.Errorf("read IDs from Plex: %w", err)
		}
		switch id := appID(kind, arr.Details{TMDB: tmdb, TVDB: tvdb}); {
		case id == 0 && strings.EqualFold(item.Title, d.Title):
			return nil, fmt.Errorf("can't tell whether %q on the watchlist is this title", item.Title)
		case id != 0 && id == appID(kind, d):
			out = append(out, item)
		}
	}
	return out, nil
}

// Unrequest takes a title off the Plex watchlist, by its TMDB ID for a film and its TVDB ID for a show. Its
// files stay. It's fine when it isn't on it.
func (s *Supervisor) Unrequest(ctx context.Context, kind string, known int) error {
	if s.client(kind) == nil || known <= 0 {
		return ErrUnknownTitle
	}
	if s.cfg.DryRun {
		return ErrDryRun
	}
	d := arr.Details{TMDB: known}
	if kind == kindShow {
		d = arr.Details{TVDB: known}
	}
	on, err := s.listed(ctx, kind, d)
	if err != nil || len(on) == 0 {
		return err
	}
	d.Title = on[0].Title
	if ctx, err = s.picked(ctx, kind, d); err != nil {
		return err
	}
	_, err = s.offWatchlist(ctx, kind, d, "asked for through the API; files kept")
	return err
}

// erase has Radarr or Sonarr delete a title, once nothing goes on with it.
func (s *Supervisor) erase(ctx context.Context, key string, r *store.Removal) error {
	t, err := s.subject(ctx, r.Kind, r.ID)
	if errors.Is(err, ErrUnknownTitle) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.ownFolder(ctx, r.Kind, r.ID); err != nil { // it may have been moved
		return err
	}
	// Before anything goes, as the app forgets along with the title what it got for it.
	if err := s.collect(ctx, key, r); err != nil {
		return err
	}
	if err := s.stopSwap(ctx, r.Kind, r.ID); err != nil && !errors.Is(err, ErrNothingToSwap) {
		return err
	}
	swapping, err := s.swappingNow(ctx, r.Kind, r.ID)
	if err != nil {
		return err
	}
	all, err := s.client(r.Kind).Queued(ctx)
	if err != nil {
		return err
	}
	importing := slices.ContainsFunc(all, func(q arr.Queued) bool { return ownedBy(r, q) && q.State == "importing" })
	if (len(swapping) > 0 || importing) && s.now().Sub(r.Off) < takingFor {
		s.log.Info("removing a title once its app is done importing", "title", r.Title)
		return ErrRemovingLater
	}
	if err := errors.Join(s.store.DropKeep(ctx, key), s.store.DropReplacing(ctx, key), s.store.DropKeepOff(ctx, key), s.store.DropSaving(ctx, key), s.store.DropLeftStreams(ctx, key)); err != nil {
		return err
	}
	if err := s.dropOwn(ctx, r); err != nil {
		return err
	}
	reason := "you asked to; its files too"
	if size := s.sizeFor(ctx, r.Kind, r.ID); size > 0 && (!t.managed || s.cfg.Watchlist.Mode != config.Stream) {
		reason += fmt.Sprintf(", %.1f GB", float64(size)/1e9)
	}
	err = s.act(ctx, "delete", r.Kind, r.Title, reason, func() error {
		var err error
		if r.Kind == kindFilm {
			err = s.radarr.DeleteMovie(ctx, r.ID)
		} else {
			err = s.sonarr.DeleteSeries(ctx, r.ID)
		}
		var status *arr.StatusError
		if errors.As(err, &status) && status.Code == http.StatusNotFound {
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.asked, titleKey{r.Kind, t.TMDB})
	s.mu.Unlock()
	return errors.Join(s.store.DropFollow(ctx, key), s.store.ForgetPacksOf(ctx, key))
}

func ownedBy(r *store.Removal, q arr.Queued) bool {
	return r.Kind == kindFilm && q.Movie == r.ID || r.Kind == kindShow && q.Series == r.ID
}

// collect notes the torrents that were added for a title: from the app's history and queue, a swap and the packs.
func (s *Supervisor) collect(ctx context.Context, key string, r *store.Removal) error {
	past, err := s.pastOf(ctx, r.Kind, r.ID)
	if err != nil {
		return err
	}
	names := past.Downloads()
	add := func(hash, name string) {
		if hash = strings.ToLower(hash); hash != "" && names[hash] == "" {
			names[hash] = name
		}
	}
	queued, err := s.client(r.Kind).Queued(ctx)
	if err != nil {
		return err
	}
	for _, q := range queued {
		if ownedBy(r, q) {
			add(q.Hash, q.Name)
		}
	}
	packs, err := s.store.Packs(ctx, key)
	if err != nil {
		return err
	}
	for _, p := range packs {
		add(p.Hash, p.Name)
	}
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return err
	}
	for _, p := range swaps[key].Parts {
		add(p.Hash, p.Release.Title)
		for _, u := range p.Moving {
			add(u.Hash, "")
		}
	}
	for _, hash := range swaps[key].Leave {
		add(hash, "")
	}
	offs, err := s.store.KeepOffs(ctx)
	if err != nil {
		return err
	}
	for _, hash := range slices.Concat(offs[key].Old, offs[key].Drop) {
		add(hash, "")
	}
	for _, b := range r.Torrents {
		delete(names, b.Hash)
	}
	for hash, name := range names {
		at, err := s.broughtAt(ctx, past, hash)
		if err != nil {
			return err
		}
		if at.IsZero() {
			continue // it was there before, or nobody knows
		}
		if name == "" {
			name = hash
		}
		r.Torrents = append(r.Torrents, store.Brought{Hash: hash, Name: name, At: at})
	}
	return s.store.SetRemoval(ctx, key, *r)
}

// dropOwn gives up on what is on its way for a title, but for what something else waits for as well.
func (s *Supervisor) dropOwn(ctx context.Context, r *store.Removal) error {
	seen := map[int]bool{}
	for range maxOwn {
		all, err := s.client(r.Kind).Queued(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(q arr.Queued) bool { return ownedBy(r, q) && !seen[q.QueueID] })
		if i < 0 {
			return nil
		}
		q := all[i]
		seen[q.QueueID] = true
		if shared, err := s.sharedDownload(ctx, r, q.Hash); err != nil {
			return err
		} else if shared {
			continue // clearing it would have the app forget the others too
		}
		if err := s.drop(ctx, r.Kind, r.ID, q.Download); err != nil {
			return err
		}
	}
	return nil
}

// sharedDownload reports whether a download is on its way for another title too, or a swap of one waits for it.
func (s *Supervisor) sharedDownload(ctx context.Context, r *store.Removal, hash string) (bool, error) {
	if waits, err := (&mover{Supervisor: s}).anyWaitsFor(ctx, hash); err != nil || waits {
		return true, err
	}
	if r.Kind == kindShow {
		queued, err := s.sonarr.QueuedEpisodes(ctx)
		for _, d := range queued {
			if d.Series != r.ID && strings.EqualFold(d.Hash, hash) {
				return true, err
			}
		}
		return false, err
	}
	queued, err := s.radarr.QueuedMovies(ctx)
	if err != nil {
		return true, err
	}
	for id, d := range queued {
		if id != r.ID && strings.EqualFold(d.Hash, hash) {
			return true, nil
		}
	}
	return s.otherFilmWaits(ctx, grabbed{kind: kindFilm, id: r.ID, hash: hash})
}

// tidy removes the torrents of a title that is gone, once nothing uses them.
func (s *Supervisor) tidy(ctx context.Context, key string, r *store.Removal) error {
	var left []store.Brought
	var errs []error
	for _, b := range r.Torrents {
		old := leftover{kind: r.Kind, title: r.Title, hash: b.Hash, name: b.Name, key: key, brought: b.At}
		// Its own files are gone, so only others can still use it.
		done, err := s.dropUnused(ctx, old, func(time.Time) (bool, error) { return false, nil })
		if done {
			continue
		}
		if errs = append(errs, err); s.now().Sub(r.Gone) > tidyFor {
			s.log.Warn("leaving a download of a removed title in the torrent client, as it's still in use", "title", r.Title, "download", b.Name)
			continue
		}
		left = append(left, b)
	}
	r.Torrents = left
	return errors.Join(append(errs, s.store.SetRemoval(ctx, key, *r))...)
}

// ownFolder makes sure that a title's folder has nothing but the title in it, as all of it is deleted.
func (s *Supervisor) ownFolder(ctx context.Context, kind string, id int) error {
	plain := func(path string) string { return strings.ReplaceAll(strings.TrimRight(path, `/\`), `\`, "/") }
	own := ""
	var others []string
	add := func(k string, i int, path string) {
		if k == kind && i == id {
			own = plain(path)
		} else if path = plain(path); path != "" {
			others = append(others, path)
		}
	}
	roots := func(c *arr.Client) error {
		folders, err := c.RootFolders(ctx)
		for _, f := range folders {
			others = append(others, plain(f.Path))
		}
		return err
	}
	if s.radarr != nil {
		movies, err := s.radarr.Movies(ctx)
		if err := errors.Join(err, roots(&s.radarr.Client)); err != nil {
			return fmt.Errorf("radarr: %w", err)
		}
		for _, m := range movies {
			add(kindFilm, m.ID, m.Path)
		}
	}
	if s.sonarr != nil {
		shows, err := s.sonarr.Series(ctx)
		if err := errors.Join(err, roots(&s.sonarr.Client)); err != nil {
			return fmt.Errorf("sonarr: %w", err)
		}
		for _, sh := range shows {
			add(kindShow, sh.ID, sh.Path)
		}
	}
	if own == "" || slices.ContainsFunc(others, func(path string) bool { return path == own || strings.HasPrefix(path, own+"/") }) {
		return ErrSharedFolder
	}
	return nil
}

// sizeFor is how much a title's files take, or 0 when that isn't known.
func (s *Supervisor) sizeFor(ctx context.Context, kind string, id int) int64 {
	if kind == kindFilm {
		movies, _ := s.radarr.Movies(ctx)
		for _, m := range movies {
			if m.ID == id {
				return m.Size
			}
		}
		return 0
	}
	shows, _ := s.sonarr.Series(ctx)
	for _, sh := range shows {
		if sh.ID == id {
			return sh.Statistics.Size
		}
	}
	return 0
}

// removals is what a pass needs to know of the titles that were removed.
type removals struct {
	readAt time.Time // when the pass read the watchlist
	all    map[string]store.Removal
}

// finishRemovals goes on with the removals that were cut short, and forgets those that are over.
func (s *Supervisor) finishRemovals(ctx context.Context, titles []title, readAt time.Time) (removals, error) {
	all, err := s.store.Removals(ctx)
	out := removals{readAt, all}
	for key, r := range all {
		ctx := s.forID(ctx, r.Kind, r.Known, r.Title)
		if s.dry(ctx) {
			delete(all, key) // it goes on once the title is live again
			continue
		}
		on := slices.ContainsFunc(titles, func(t title) bool { return t.Type == plexTypeOf(r.Kind) && t.id != 0 && t.id == r.Known })
		over := r.Done() && !out.recent(r)
		if !over && r.Gone.IsZero() && !r.Off.IsZero() && on && !out.recent(r) {
			s.log.Info("not removing a title after all, as it's on the watchlist again", "title", r.Title)
			over = true
		}
		if !over && !r.Done() {
			err := s.finishRemoval(ctx, key, &r)
			switch {
			case errors.Is(err, ErrSharedFolder):
				s.log.Error("could not remove a title, and won't try again", "title", r.Title, "err", err)
				over = true
			case err != nil && !errors.Is(err, ErrRemovingLater):
				s.log.Error("could not remove all of a title, trying again later", "title", r.Title, "err", err)
			}
			all[key] = r
		}
		if over {
			delete(all, key)
			if err := s.store.DropRemoval(ctx, key); err != nil {
				return out, err
			}
		}
	}
	return out, err
}

// recent reports whether the watchlist that a pass read may be from before a title was taken off it.
func (r removals) recent(one store.Removal) bool {
	return one.Off.IsZero() || r.readAt.Before(one.Off.Add(plexLag))
}

// hides reports whether a title on the watchlist is only there because the pass read it too early.
func (r removals) hides(t title) bool {
	for _, one := range r.all {
		if plexTypeOf(one.Kind) == t.Type && one.Known == t.id && !one.Back && r.recent(one) {
			return true
		}
	}
	return false
}

// has reports whether a title is one that was removed, by its ID everywhere.
func (r removals) has(title store.TitleKey) bool {
	for _, one := range r.all {
		if one.Kind == title.Kind && one.Known == title.ID {
			return true
		}
	}
	return false
}

// drop takes the titles that are still to be deleted out of lib.
func (r removals) drop(lib *library) {
	out := leftOver{}
	for _, one := range r.all {
		out[titleKey{one.Kind, one.ID}] = one.Gone.IsZero()
	}
	out.drop(lib)
}

// wantBack lets a title that was removed be added again right away.
func (s *Supervisor) wantBack(ctx context.Context, kind string, known int) error {
	all, err := s.store.Removals(ctx)
	if err != nil {
		return err
	}
	for key, r := range all {
		if r.Kind == kind && r.Known == known {
			r.Back = true
			err = errors.Join(err, s.store.SetRemoval(ctx, key, r))
		}
	}
	return err
}
