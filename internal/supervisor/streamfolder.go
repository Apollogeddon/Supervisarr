package supervisor

import (
	"cmp"
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// With torrent.stream_folder, one torrent client has both the streams and the downloads. It downloads whatever it gets
// until a torrent is moved to the folder that it streams from. A download that is moved there by mistake would be lost
// from the disk, so that only happens to a torrent that is surely for a stream.

const (
	// tellTries is how many seconds a torrent gets to show up in the client after its grab.
	tellTries = 5
	// lateFor is how long one that didn't is looked for between passes.
	lateFor = 30 * time.Minute
)

// tellsStreams reports whether the client has to be told what to stream.
func (s *Supervisor) tellsStreams() bool {
	return s.torrents != nil && s.cfg.Torrent.StreamFolder != "" && s.cfg.Watchlist.Mode == config.Stream
}

// streamed is a title that supervisarr has streams of.
type streamed struct {
	arr.Details
	kind string
	id   int
}

// lateStream is a torrent that wasn't in the client yet.
type lateStream struct {
	kind  string
	id    int
	until time.Time
}

// forStreams reports whether titles in a folder are streams, which those with the tag are but for one that somebody moved.
func (s *Supervisor) forStreams(kind, folder string) bool {
	of, root := config.Movies, s.cfg.Radarr.RootFolder
	if kind == kindShow {
		of, root = config.Shows, s.cfg.Sonarr.RootFolder
	}
	s.mu.Lock()
	rooted, permanent := s.rooted, s.permanent
	s.mu.Unlock()
	if rooted == nil && !s.cfg.Libraries.Empty() {
		return false // the folders aren't known yet
	}
	best := shelf{}
	for _, l := range rooted {
		if under(l.root, folder) && len(l.root) > len(best.root) {
			best = l
		}
	}
	if best.root != "" {
		return permanent[best.Name] != best.root
	}
	return !slices.ContainsFunc(s.cfg.Libraries.Temporary, func(l config.Library) bool { return l.Type == of }) && (root == "" || under(root, folder))
}

// streamGrabbed has a torrent streamed that was just grabbed, whatever for. One that isn't there yet, or that the client
// doesn't move, is tried again before the next look at the swaps, as those import what is finished.
func (s *Supervisor) streamGrabbed(ctx context.Context, kind string, id int, hash string, tries int) {
	if !s.tellsStreams() || hash == "" || s.dry(ctx) {
		return
	}
	hash = strings.ToLower(hash)
	t, ok, err := s.streamedTitle(ctx, kind, id)
	late := err != nil
	for try := 1; err == nil && ok; try++ {
		var all qbit.Infos
		if all, err = s.torrents.All(ctx); err != nil {
			late = true
			break
		}
		if info, there := all.Of(hash); there && !info.Busy() {
			err = s.streamTorrent(ctx, t, hash, info)
			late = err != nil
			break
		}
		if late = true; try >= tries {
			break
		}
		if err = s.sleep(ctx, time.Second); err != nil {
			break
		}
	}
	s.mu.Lock()
	_, known := s.late[hash]
	if !late {
		delete(s.late, hash)
	} else if !known {
		s.late[hash] = lateStream{kind, id, s.now().Add(lateFor)}
	}
	s.mu.Unlock()
	if err != nil && !known {
		s.log.Warn("could not have a torrent streamed yet, trying again", "hash", hash, "err", err)
	}
}

// streamLate is streamGrabbed for what wasn't in the client yet, so that little of it is downloaded. After a restart, a
// swap can grab before a pass has found the libraries.
func (s *Supervisor) streamLate(ctx context.Context, swapping bool) {
	if s.tellsStreams() && swapping {
		if err := s.findLibraries(serverWide(ctx)); err != nil {
			s.warnOnce("could not find the libraries to have a swap streamed, trying again soon", "err", err)
		}
	}
	s.mu.Lock()
	late := map[string]lateStream{}
	for hash, l := range s.late {
		if s.now().After(l.until) {
			delete(s.late, hash)
			continue
		}
		late[hash] = l
	}
	s.mu.Unlock()
	for hash, l := range late {
		s.streamGrabbed(ctx, l.kind, l.id, hash, 1)
	}
}

// streamedTitle reads a title, and reports whether it's one that is streamed.
func (s *Supervisor) streamedTitle(ctx context.Context, kind string, id int) (streamed, bool, error) {
	s.mu.Lock()
	known := s.rooted != nil || s.cfg.Libraries.Empty()
	s.mu.Unlock()
	if !known {
		return streamed{}, false, errors.New("the folders of the libraries aren't known yet")
	}
	tag, err := s.client(kind).Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return streamed{}, false, err
	}
	if kind == kindFilm {
		m, err := s.movie(ctx, id)
		return streamed{m.Details, kind, id}, err == nil && managed(m.Tags, tag) && s.forStreams(kind, m.Path), err
	}
	sh, err := s.sonarr.One(ctx, id)
	return streamed{sh.Details, kind, id}, err == nil && managed(sh.Tags, tag) && s.forStreams(kind, sh.Path), err
}

// streamQueued has what is on its way for streams streamed, for whatever wasn't when it was grabbed: after a restart, or
// what an app grabbed by itself. A torrent can be finished by then.
func (s *Supervisor) streamQueued(ctx context.Context, lib *library) error {
	if !s.tellsStreams() {
		return nil
	}
	titles := map[store.TitleKey]streamed{}
	for _, m := range lib.movies {
		if managed(m.Tags, lib.forMovies.Tag) && s.forStreams(kindFilm, m.Path) {
			titles[store.TitleKey{Kind: kindFilm, ID: m.ID}] = streamed{m.Details, kindFilm, m.ID}
		}
	}
	for _, sh := range lib.series {
		if managed(sh.Tags, lib.forTV.Tag) && s.forStreams(kindShow, sh.Path) {
			titles[store.TitleKey{Kind: kindShow, ID: sh.ID}] = streamed{sh.Details, kindShow, sh.ID}
		}
	}
	if len(titles) == 0 {
		return nil
	}
	// By hash, as the other app may have the same torrent.
	queued := map[string][]arr.Queued{}
	of := func(q arr.Queued) store.TitleKey {
		if q.Movie != 0 {
			return store.TitleKey{Kind: kindFilm, ID: q.Movie}
		}
		return store.TitleKey{Kind: kindShow, ID: q.Series}
	}
	some := false
	for _, kind := range []string{kindFilm, kindShow} {
		c := s.client(kind)
		if c == nil {
			continue
		}
		all, err := c.Queued(ctx)
		if err != nil {
			return err
		}
		for _, q := range all {
			if q.Protocol != "usenet" {
				hash := strings.ToLower(q.Hash)
				queued[hash] = append(queued[hash], q)
				_, ours := titles[of(q)]
				some = some || ours
			}
		}
	}
	if !some {
		return nil
	}
	infos, err := s.torrents.All(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for hash, all := range queued {
		i := slices.IndexFunc(all, func(q arr.Queued) bool { _, ours := titles[of(q)]; return ours })
		info, there := infos.Of(hash)
		if i < 0 || !there || info.Busy() || all[i].State == "importing" || all[i].State == "imported" {
			continue
		}
		t := titles[of(all[i])]
		if slices.ContainsFunc(all, func(q arr.Queued) bool { _, ours := titles[of(q)]; return !ours }) {
			s.leaveTorrent(t.Title, hash, "another title that isn't streamed is getting it too")
			continue
		}
		if err := s.streamTorrent(s.forTitle(ctx, t.kind, t.Details), t, hash, info); err != nil {
			s.log.Warn("could not have a torrent streamed yet, trying again in the next pass", "title", t.Title, "hash", hash, "err", err)
			if ctx.Err() != nil {
				errs = append(errs, ctx.Err())
				break
			}
		}
	}
	return errors.Join(errs...)
}

// leaveTorrent says once why a torrent isn't streamed.
func (s *Supervisor) leaveTorrent(title, hash, why string) {
	key := "leave torrent\n" + hash + "\n" + why
	s.mu.Lock()
	told := s.told[key]
	s.told[key] = true
	s.mu.Unlock()
	if !told {
		s.log.Warn("not having a torrent streamed, as it may be a download: "+why, "title", title, "hash", hash)
	}
}

// streamTorrent moves a torrent for a title to the folder for streams, unless it's there or may be for something else.
func (s *Supervisor) streamTorrent(ctx context.Context, t streamed, hash string, info qbit.Info) error {
	folder := path.Clean(s.cfg.Torrent.StreamFolder)
	if at := path.Clean(info.SavePath); at == folder || under(folder, at) {
		return nil
	}
	// Keep it takes its torrents to another folder while this is held. That folder says nothing by itself, as it can be
	// the one that the client downloads everything to.
	s.offLock.Lock()
	defer s.offLock.Unlock()
	if keeping, err := s.maybeKept(ctx, t, hash); err != nil || keeping {
		return err
	}
	if why, err := s.maybeDownload(ctx, hash); err != nil {
		return err
	} else if why != "" {
		s.leaveTorrent(t.Title, hash, why)
		return nil
	}
	if s.dry(ctx) {
		s.mu.Lock()
		told := s.told["stream torrent\n"+hash]
		s.told["stream torrent\n"+hash] = true
		s.mu.Unlock()
		if !told {
			s.log.InfoContext(ctx, "would have a torrent streamed", "title", t.Title, "hash", hash, "folder", folder, "dry_run", true)
		}
		return nil
	}
	if err := s.torrents.SetLocation(ctx, cmp.Or(info.Hash, hash), folder); err != nil {
		return err
	}
	s.log.InfoContext(ctx, "having a torrent streamed", "title", t.Title, "hash", hash, "folder", folder)
	// It starts over as a stream, so how long it stood still as a download doesn't count.
	_, err := s.store.SeeProgress(ctx, s.progressKey(ctx, t.kind, strings.ToUpper(hash)), -1, s.now(), 0)
	return err
}

// maybeKept reports whether a title is to be kept, or was a moment ago, or a torrent is saved for one that is.
func (s *Supervisor) maybeKept(ctx context.Context, t streamed, hash string) (bool, error) {
	if going, err := s.beingRemoved(ctx, t.kind, t.id); err != nil || going {
		return true, err
	}
	keeps, err := s.store.Keeps(ctx)
	if _, ok := keeps[s.key(ctx, t.kind, t.id)]; err != nil || ok {
		return true, err
	}
	savings, err := s.store.Savings(ctx)
	if err != nil || slices.ContainsFunc(slicesOf(savings), func(r store.Saving) bool { return r.Active() && r.Has(hash) }) {
		return true, err
	}
	offs, err := s.store.KeepOffs(ctx)
	k, ok := offs[s.offKey(ctx, t.kind, t.id)]
	// Only at this stage is what comes for it a stream.
	return err != nil || ok && underway(k) && (k.Stopped || k.Stage != store.OffGetting), err
}

// maybeDownload returns why something may need a torrent as a download, if so.
func (s *Supervisor) maybeDownload(ctx context.Context, hash string) (why string, err error) {
	offs, err := s.store.KeepOffs(ctx)
	if err != nil {
		return "", err
	}
	for _, k := range offs {
		if holds(k.Old, hash) {
			return "it's the copy on disk of " + k.Title, nil
		}
	}
	since, err := s.store.LastSearch(ctx, broughtKey(hash))
	if err != nil {
		return "", err
	}
	if since.IsZero() {
		if had, err := s.store.LastSearch(ctx, hadKey(hash)); err != nil {
			return "", err
		} else if !had.IsZero() {
			return "the torrent client had it before", nil
		}
	}
	if at, err := s.store.LastSearch(ctx, takingKey(hash)); err != nil {
		return "", err
	} else if s.now().Sub(at) < takingFor {
		return "something is being imported from it", nil
	}
	for _, kind := range []string{kindFilm, kindShow} {
		if c := s.client(kind); c != nil {
			imports, err := c.ImportsFrom(ctx, hash)
			if err != nil {
				return "", err
			}
			if slices.ContainsFunc(imports, func(i arr.Import) bool { return i.At.After(since) }) {
				return "something was imported from it", nil
			}
		}
	}
	return "", nil
}
