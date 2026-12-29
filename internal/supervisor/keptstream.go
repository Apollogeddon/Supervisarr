package supervisor

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// A title that is kept leaves its streams behind, so that the user can go on watching. They go once the kept copy is
// in place: Plex deletes the files, as when the user does that there, and then the torrents go that nothing uses.

// noteStreams remembers the streams of a title that is about to move to root, its permanent library.
func (s *Supervisor) noteStreams(ctx context.Context, k store.Keep, root string) error {
	have, err := s.copiesOf(ctx, k.Kind, k.ID)
	if err != nil {
		return err
	}
	if have.folder == "" || under(root, have.folder) {
		return nil // it moved before, and these are the files to keep
	}
	files, err := s.filesOf(ctx, k.Kind, k.ID)
	if err != nil {
		return err
	}
	l := store.LeftStreams{Kind: k.Kind, ID: k.ID, Title: have.Title, Known: appID(k.Kind, have.Details), At: s.now(), Folder: have.folder}
	for _, f := range files {
		one := store.LeftStream{Path: strings.TrimRight(have.folder, "/") + "/" + f.Path, File: f.ID}
		for _, h := range have.have {
			if h.file == f.ID {
				one.Episodes, one.Hash = append(one.Episodes, h.ID), strings.ToLower(h.from.Hash)
			}
		}
		if len(one.Episodes) > 0 && f.Path != "" {
			l.Files = append(l.Files, one)
		}
	}
	if len(l.Files) == 0 {
		return nil
	}
	return s.store.SetLeftStreams(ctx, s.key(ctx, k.Kind, k.ID), l)
}

func (s *Supervisor) filesOf(ctx context.Context, kind string, id int) ([]arr.HeldFile, error) {
	if kind == kindFilm {
		return s.radarr.Files(ctx, id)
	}
	return s.sonarr.Files(ctx, id)
}

// clearStreams removes the streams that a kept copy has taken the place of.
func (s *Supervisor) clearStreams(ctx context.Context, lib *library) error {
	if s.cfg.Plex.URL == "" {
		return nil // nothing else can delete the files
	}
	s.offLock.Lock() // or the title could be on its way back to being a stream
	defer s.offLock.Unlock()
	all, err := s.store.LeftStreams(ctx)
	if err != nil || len(all) == 0 {
		return err
	}
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return err
	}
	for key, l := range all {
		ctx := forTheirs(s.forID(ctx, l.Kind, l.Known, l.Title), true)
		if _, pending := keeps[key]; pending || s.dry(ctx) {
			continue
		}
		if off, err := s.turningOff(ctx, l.Kind, l.ID); err != nil || off {
			continue
		}
		if t, ok := s.toKeep(store.Keep{Kind: l.Kind, ID: l.ID}, lib); ok && !t.managed {
			before := len(l.Files)
			if err := s.clearStreamsOf(ctx, key, &l); err != nil {
				s.log.Warn("could not remove the old stream of a title yet", "title", l.Title, "err", err)
			}
			if len(l.Files) > 0 {
				if len(l.Files) < before {
					if err := s.store.SetLeftStreams(ctx, key, l); err != nil {
						return err
					}
				}
				continue
			}
		}
		// It's done, or the title is a stream again or gone.
		if err := s.store.DropLeftStreams(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// clearStreamsOf takes those that are done with out of l. A torrent's go together.
func (s *Supervisor) clearStreamsOf(ctx context.Context, key string, l *store.LeftStreams) error {
	now, err := s.copiesOf(ctx, l.Kind, l.ID)
	if err != nil {
		return err
	}
	if now.folder == "" || now.folder == l.Folder {
		return nil
	}
	waits := map[string]bool{}
	for _, f := range l.Files {
		// Until its app has looked in the new folder, it still has the stream down.
		waits[f.Hash] = waits[f.Hash] || slices.ContainsFunc(f.Episodes, func(id int) bool {
			h, ok := now.of(id)
			return !ok || h.file == 0 || h.file == f.File
		})
	}
	var errs []error
	done := map[string]bool{}
	for _, f := range l.Files {
		if _, seen := done[f.Hash]; seen || waits[f.Hash] {
			continue
		}
		done[f.Hash], err = s.clearStream(ctx, key, l, f.Hash, now)
		errs = append(errs, err)
	}
	l.Files = slices.DeleteFunc(slices.Clone(l.Files), func(f store.LeftStream) bool { return done[f.Hash] })
	return errors.Join(errs...)
}

func (s *Supervisor) clearStream(ctx context.Context, key string, l *store.LeftStreams, hash string, now copies) (done bool, err error) {
	files := map[string]bool{}
	for _, f := range l.Files {
		if f.Hash == hash {
			files[f.Path] = true
		}
	}
	if gone, err := s.deleteInPlex(ctx, l, files); err != nil || !gone {
		return false, err
	}
	if hash == "" || slices.ContainsFunc(now.have, func(h held) bool { return strings.EqualFold(h.from.Hash, hash) }) {
		return true, nil // the kept copy is from the same torrent, which is a download now
	}
	name := hash
	if names := now.past.Names(0, hash); len(names) > 0 {
		name = names[0]
	}
	return s.dropUnused(ctx, leftover{kind: l.Kind, title: l.Title, hash: hash, name: name, past: now.past, key: key}, func(ours time.Time) (bool, error) {
		return s.untraced(ctx, l.Kind, l.ID, ours)
	})
}

// deleteInPlex has Plex delete those files, and reports whether they are gone.
func (s *Supervisor) deleteInPlex(ctx context.Context, l *store.LeftStreams, files map[string]bool) (done bool, err error) {
	server := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token)
	libraries, err := server.Libraries(ctx)
	if err != nil {
		return false, err
	}
	var there []plex.Copy
	for _, lib := range libraries {
		if lib.Type != plexTypeOf(l.Kind) || !slices.ContainsFunc(lib.Location, func(at plex.Location) bool { return under(at.Path, l.Folder) }) {
			continue
		}
		found, err := server.Copies(ctx, lib, files)
		if err != nil {
			return false, err
		}
		there = append(there, found...)
	}
	if len(there) == 0 {
		return true, nil
	}
	if watching, err := server.Playing(ctx, there); err != nil || watching {
		return false, err
	}
	for _, v := range there {
		err := server.Delete(ctx, v)
		var status *plex.StatusError
		if errors.As(err, &status) && status.Code < http.StatusInternalServerError {
			s.warnOnce("Plex doesn't delete the old streams of what you keep; set plex.allow_deleting to turn that on, or delete them yourself", "title", l.Title, "err", err)
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	return true, s.act(ctx, "remove stream", l.Kind, l.Title, "the copy you keep is in place", nil)
}
