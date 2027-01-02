package supervisor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Removing files of a title leaves the title where it is. Its app deletes them one by one, by what it has them
// down as now, and nothing fetches them again.

// Why files aren't removed.
var (
	ErrNothingHere = errors.New("nothing that was picked has a file")
	ErrHalfFile    = errors.New("a file has more in it than what was picked")
	ErrKeeping     = errors.New("the title is on its way to being kept")
	ErrSomeLeft    = errors.New("some files could not be deleted")
)

// Which is what to remove the files of: all of a title, or some seasons and episodes.
type Which struct {
	All      bool
	Seasons  []int
	Episodes []int // their IDs
}

func (w Which) has(e arr.Episode) bool {
	return w.All || slices.Contains(w.Seasons, e.Season) || slices.Contains(w.Episodes, e.ID)
}

// goes is a file to delete.
type goes struct {
	file     int
	episodes []arr.Episode // that are in it, or none for a film
	hash     string        // the torrent that it's from, or ""
}

// RemoveFiles deletes files of a title, and the downloads that nothing else uses. When that is all that a title
// had, which isn't on the watchlist, it leaves its app as well, and gone is true.
func (s *Supervisor) RemoveFiles(ctx context.Context, kind string, id int, which Which) (gone bool, err error) {
	if s.client(kind) == nil || id <= 0 {
		return false, ErrUnknownTitle
	}
	t, err := s.subject(ctx, kind, id)
	if err != nil {
		return false, err
	}
	if ctx, err = s.picked(ctx, kind, t.Details); err != nil {
		return false, err
	}
	if which.All && s.canLeave(ctx, kind, t) {
		// A folder with something else in it stays, and then so does the title.
		if err := s.Remove(ctx, kind, id); !errors.Is(err, ErrSharedFolder) {
			return err == nil, err
		}
	}
	// Whoever asked may leave the page meanwhile.
	return false, s.removeFiles(context.WithoutCancel(ctx), kind, id, t, which)
}

// canLeave reports whether a title has no reason to stay in its app without files.
func (s *Supervisor) canLeave(ctx context.Context, kind string, t subject) bool {
	on, err := s.listed(ctx, kind, t.Details)
	if err != nil {
		s.log.Warn("could not see whether a title is on the watchlist, so only its files go", "title", t.Title, "err", err)
	}
	return err == nil && len(on) == 0
}

func (s *Supervisor) removeFiles(ctx context.Context, kind string, id int, t subject, which Which) error {
	s.removing.Lock()
	defer s.removing.Unlock()
	s.offLock.Lock()
	defer s.offLock.Unlock()
	if err := s.mayUnfile(ctx, kind, id); err != nil {
		return err
	}
	past, err := s.pastOf(ctx, kind, id)
	if err != nil {
		return err
	}
	files, watched, err := s.toRemove(ctx, kind, id, which, past)
	if err != nil {
		return err
	}
	reason := "you asked to"
	if kind == kindShow {
		n := 0
		for _, f := range files {
			n += len(f.episodes)
		}
		reason += ": " + countOf(n, "episode")
	}
	if s.dry(ctx) {
		if err := s.act(ctx, "delete files", kind, t.Title, reason, nil); err != nil {
			return err
		}
		return ErrDryRun
	}
	if !t.managed {
		// First, or the app could fetch it again right away.
		if err := s.fetchNoMore(ctx, kind, id, watched); err != nil {
			return err
		}
	}
	var failed []arr.Episode
	var errs []error
	gone := map[string]bool{}
	deleted := 0
	for _, f := range files {
		if err := s.deleteFile(ctx, kind, f.file); err != nil {
			errs, failed = append(errs, err), append(failed, f.episodes...)
			continue
		}
		deleted++
		if f.hash != "" {
			gone[f.hash] = true
		}
	}
	if which.All {
		// A copy that is still being looked for would bring it back.
		if err := s.stopLooking(ctx, kind, id); err != nil {
			errs = append(errs, err)
		}
	}
	if !t.managed && (len(failed) > 0 || deleted == 0) {
		errs = append(errs, s.fetchAgain(ctx, kind, id, watched, failed))
	}
	for hash := range gone {
		l := store.LeftTorrent{Kind: kind, ID: id, Hash: hash, Name: hash, Title: t.Title, Known: appID(kind, t.Details), Theirs: !t.managed, At: s.now()}
		if names := past.Names(0, hash); len(names) > 0 {
			l.Name = names[0]
		}
		errs = append(errs, s.store.LeaveTorrent(ctx, l))
	}
	if deleted > 0 {
		if err := s.act(ctx, "delete files", kind, t.Title, reason, nil); err != nil {
			return err
		}
	}
	if err := s.clearTorrents(ctx); err != nil {
		s.log.Warn("could not remove the downloads of deleted files yet, trying again later", "title", t.Title, "err", err)
	}
	err = errors.Join(errs...)
	if err != nil && deleted > 0 {
		return fmt.Errorf("%w: %w", ErrSomeLeft, err)
	}
	return err
}

// stopLooking calls off the search for another copy of a title.
func (s *Supervisor) stopLooking(ctx context.Context, kind string, id int) error {
	err := s.editSwap(ctx, s.swapKey(ctx, kind, id), func(r *store.Replacing) bool { return !r.Looking })
	if errors.Is(err, errSuperseded) {
		return nil
	}
	return err
}

// mayUnfile returns what goes on with a title that needs its files, if anything.
func (s *Supervisor) mayUnfile(ctx context.Context, kind string, id int) error {
	key := s.key(ctx, kind, id)
	if going, err := s.beingRemoved(ctx, kind, id); err != nil || going {
		return errors.Join(err, unknownIf(err == nil))
	}
	if turning, err := s.turningOff(ctx, kind, id); err != nil {
		return err
	} else if turning {
		return ErrTurning
	}
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return err
	}
	saving, err := s.savingNow(ctx, kind, id)
	if err != nil {
		return err
	}
	if _, keeping := keeps[key]; keeping || saving {
		return ErrKeeping
	}
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return err
	}
	if r, ok := swaps[s.swapKey(ctx, kind, id)]; ok && !r.Looking && !r.Settled() {
		return ErrSwapping
	}
	return nil
}

// toRemove returns the files to delete, and those of the episodes in them that Sonarr looks after now.
func (s *Supervisor) toRemove(ctx context.Context, kind string, id int, which Which, past arr.Past) (files []goes, monitored []int, err error) {
	if kind == kindFilm {
		m, err := s.movie(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if !which.All || !m.HasFile || m.File.ID == 0 {
			return nil, nil, ErrNothingHere
		}
		if m.Monitored {
			monitored = []int{id}
		}
		return []goes{{file: m.File.ID, hash: strings.ToLower(past.Origin(0).Hash)}}, monitored, nil
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(episodes, inOrder)
	at := map[int]int{}
	for _, e := range episodes {
		if !e.HasFile || e.FileID == 0 || !which.has(e) {
			continue
		}
		i, ok := at[e.FileID]
		if !ok {
			i, at[e.FileID] = len(files), len(files)
			files = append(files, goes{file: e.FileID, hash: strings.ToLower(past.Origin(e.ID).Hash)})
		}
		files[i].episodes = append(files[i].episodes, e)
		if e.Monitored {
			monitored = append(monitored, e.ID)
		}
	}
	for _, e := range episodes {
		if _, ok := at[e.FileID]; ok && e.HasFile && !which.has(e) {
			return nil, nil, fmt.Errorf("%w: S%02d E%02d", ErrHalfFile, e.Season, e.Number)
		}
	}
	if len(files) == 0 {
		return nil, nil, ErrNothingHere
	}
	return files, monitored, nil
}

func (s *Supervisor) deleteFile(ctx context.Context, kind string, file int) error {
	var err error
	if kind == kindFilm {
		err = s.radarr.DeleteFile(ctx, file)
	} else {
		err = s.sonarr.DeleteFile(ctx, file)
	}
	var status *arr.StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return nil // it's gone already
	}
	return err
}

// fetchNoMore has an app not look for these by itself: the film, or episodes of a show.
func (s *Supervisor) fetchNoMore(ctx context.Context, kind string, id int, monitored []int) error {
	if len(monitored) == 0 {
		return nil
	}
	if kind == kindFilm {
		return s.radarr.Unmonitor(ctx, []int{id})
	}
	return s.sonarr.MonitorEpisodes(ctx, monitored, false)
}

// fetchAgain takes fetchNoMore back for what is still here after all.
func (s *Supervisor) fetchAgain(ctx context.Context, kind string, id int, monitored []int, still []arr.Episode) error {
	if len(monitored) == 0 {
		return nil
	}
	if kind == kindFilm {
		return s.radarr.Monitor(ctx, id)
	}
	var back []int
	for _, e := range still {
		if slices.Contains(monitored, e.ID) {
			back = append(back, e.ID)
		}
	}
	if len(back) == 0 {
		return nil
	}
	return s.sonarr.MonitorEpisodes(ctx, back, true)
}

// clearTorrents removes the torrents that deleted files came from, once nothing uses them. The caller holds removing.
func (s *Supervisor) clearTorrents(ctx context.Context) error {
	all, err := s.store.LeftTorrents(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, l := range all {
		ctx := forTheirs(s.forID(ctx, l.Kind, l.Known, l.Title), l.Theirs)
		if s.dry(ctx) {
			continue
		}
		done, err := s.clearTorrent(ctx, l)
		if errs = append(errs, err); !done && s.now().Sub(l.At) <= tidyFor {
			continue
		}
		errs = append(errs, s.store.ForgetTorrent(ctx, l))
	}
	return errors.Join(errs...)
}

func (s *Supervisor) clearTorrent(ctx context.Context, l store.LeftTorrent) (done bool, err error) {
	if known, err := s.knows(ctx, l.Kind, l.ID); err != nil || !known {
		return err == nil, err // the removal of the title sees to it
	}
	if !l.Theirs {
		// More of a pack may be wanted later, as the user goes on watching.
		if pack, err := s.store.HasPack(ctx, l.Hash); err != nil || pack {
			return err == nil, err
		}
	}
	past, err := s.pastOf(ctx, l.Kind, l.ID)
	if err != nil {
		return false, err
	}
	old := leftover{kind: l.Kind, title: l.Title, hash: l.Hash, name: l.Name, past: past, key: s.key(ctx, l.Kind, l.ID)}
	return s.dropUnused(ctx, old, func(ours time.Time) (bool, error) { return s.untraced(ctx, l.Kind, l.ID, ours) })
}

// addFiles notes the size of each episode's file, and which torrents the client has that they're from.
func (s *Supervisor) addFiles(ctx context.Context, d *Details, theirs bool) error {
	files, err := s.filesOf(ctx, d.Kind, d.ID)
	if err != nil {
		return err
	}
	s.addBlanks(d, files, !theirs)
	if d.Kind != kindShow {
		return nil
	}
	s.addLacks(d, files)
	size := map[int]int64{}
	for _, f := range files {
		if size[f.ID] = f.Size; f.Season == 0 {
			d.Specials.Files++
			d.Specials.Size += f.Size
		}
	}
	var past arr.Past
	there := func(string) bool { return false }
	if theirs && s.torrents != nil {
		if past, err = s.sonarr.Past(ctx, d.ID); err != nil {
			return err
		}
		there = s.inTheirClient(forTheirs(ctx, true))
	}
	for i := range d.Seasons {
		for j := range d.Seasons[i].Episodes {
			e := &d.Seasons[i].Episodes[j]
			if e.File == 0 {
				continue
			}
			e.Size = size[e.File]
			if hash := strings.ToLower(past.Origin(e.ID).Hash); there(hash) {
				e.From = hash
			}
		}
	}
	return nil
}
