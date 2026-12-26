package supervisor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// A torrent client takes a torrent that it has already for a new one, and goes on with the files it
// has. Others may still play from there, so nothing of it is switched off or dropped then, whatever it
// was grabbed for this time. Radarr and Sonarr forget what came from it along with a title that is
// removed, so what they say isn't enough: only a torrent that was new when supervisarr grabbed it goes.

// newKey and hadKey are where it's noted when a torrent was grabbed, by whether the client had it before.
func newKey(hash string) string { return "torrent/new/" + strings.ToLower(hash) }
func hadKey(hash string) string { return "torrent/had/" + strings.ToLower(hash) }

// noteTorrent notes whether the client had a torrent before it was grabbed, for the checks of its files,
// which can be after a restart.
func (s *Supervisor) noteTorrent(ctx context.Context, hash string, had bool) error {
	note, other := newKey(hash), hadKey(hash)
	if had {
		note, other = other, note
	}
	if err := s.store.ForgetSearches(ctx, other); err != nil {
		return err
	}
	return s.store.SetSearched(ctx, note, s.now())
}

// before looks at what the client has before a release is grabbed, and returns whether it had a torrent.
// It's taken to have it when it can't tell.
func (s *Supervisor) before(ctx context.Context, r arr.Release) func(hash string) bool {
	if r.Hash != "" {
		gone := s.removed(ctx, r.Hash)
		return func(string) bool { return !gone }
	}
	hashes, err := s.torrents.Hashes(ctx)
	if err != nil {
		s.log.Warn("could not see what the torrent client has, so a bad download may stay there", "release", r.Title, "err", err)
	}
	return func(hash string) bool {
		return err != nil || slices.ContainsFunc(hashes, func(h string) bool { return strings.EqualFold(h, hash) })
	}
}

// inUse reports whether something may play from a torrent: anything but one that was new when supervisarr
// grabbed it, and that nothing came from.
func (s *Supervisor) inUse(ctx context.Context, hash string) (bool, error) {
	since, err := s.store.LastSearch(ctx, newKey(hash))
	if err != nil || since.IsZero() {
		return true, err
	}
	return s.imported(ctx, hash, since)
}

// mustStay reports whether a torrent that is given up on stays in the client. Unlike inUse it lets go of
// one that supervisarr knows nothing about, as when the user swaps what they grabbed themselves.
func (s *Supervisor) mustStay(ctx context.Context, hash string) (bool, error) {
	if s.torrents == nil || hash == "" {
		return false, nil
	}
	had, err := s.store.LastSearch(ctx, hadKey(hash))
	if err != nil || !had.IsZero() {
		return true, err
	}
	since, err := s.store.LastSearch(ctx, newKey(hash))
	if err != nil {
		return true, err
	}
	return s.imported(ctx, hash, since)
}

// imported reports whether any film or episode came from a torrent since it was added. One from before
// counts for as long as it has a file, as a client that is still starting says that it has no torrents.
func (s *Supervisor) imported(ctx context.Context, hash string, since time.Time) (bool, error) {
	none := true
	if s.radarr != nil {
		imports, err := s.radarr.ImportsFrom(ctx, hash)
		if err != nil {
			return false, err
		}
		if len(imports) > 0 {
			none = false
			movies, err := s.radarr.Movies(ctx)
			if err != nil {
				return false, err
			}
			for _, i := range imports {
				if i.At.After(since) || slices.ContainsFunc(movies, func(m arr.Movie) bool { return m.ID == i.Movie && m.HasFile }) {
					return true, nil
				}
			}
		}
	}
	if s.sonarr != nil {
		imports, err := s.sonarr.ImportsFrom(ctx, hash)
		if err != nil {
			return false, err
		}
		shows := map[int][]arr.Episode{}
		for _, i := range imports {
			none = false
			if i.At.After(since) {
				return true, nil
			}
			if _, asked := shows[i.Series]; !asked {
				if shows[i.Series], err = s.sonarr.Episodes(ctx, i.Series); err != nil {
					return false, err
				}
			}
			if slices.ContainsFunc(shows[i.Series], func(e arr.Episode) bool { return e.ID == i.Episode && e.HasFile }) {
				return true, nil
			}
		}
	}
	if !none {
		return false, nil
	}
	// The apps may have forgotten.
	return s.store.HasPack(ctx, hash)
}

// wantedFrom returns the episodes that a release is taken for.
func wantedFrom(r arr.Release) map[int]bool {
	wanted := map[int]bool{}
	for _, id := range r.Wanted {
		wanted[id] = true
	}
	if r.Wanted == nil {
		for _, e := range r.Episodes {
			wanted[e.ID] = true
		}
	}
	return wanted
}

// lacksKeys is where it's noted which releases turned out to lack each thing that one was grabbed for.
func (s *Supervisor) lacksKeys(ctx context.Context, d grabbed) []string {
	if d.kind == kindFilm {
		return []string{s.key(ctx, "lacks/"+kindFilm, d.id)}
	}
	var out []string
	for id := range d.wanted {
		out = append(out, s.key(ctx, "lacks/episode", id))
	}
	return out
}

// noteLacks notes it by hash as well, as one torrent can have several names.
func (s *Supervisor) noteLacks(ctx context.Context, d grabbed) error {
	for _, key := range s.lacksKeys(ctx, d) {
		if err := errors.Join(s.store.SwapOut(ctx, key, d.name, s.now()), s.store.SwapOut(ctx, key, strings.ToLower(d.hash), s.now())); err != nil {
			return err
		}
	}
	return nil
}

// lacks reports whether a release is a torrent that the client has and that lacks what it would be grabbed
// for. Grabbing it would only get the same files. When it can't tell, settle still looks afterwards.
func (s *Supervisor) lacks(ctx context.Context, t store.Target, r arr.Release) bool {
	if s.torrents == nil || r.Protocol == "usenet" {
		return false
	}
	out, err := s.lacksWanted(ctx, t, r)
	if err != nil {
		s.log.Warn("could not tell whether a release is a download in use", "title", t.Title, "err", err)
	}
	return out && err == nil
}

func (s *Supervisor) lacksWanted(ctx context.Context, t store.Target, r arr.Release) (bool, error) {
	d := grabbed{kind: t.Kind, id: t.ID, title: t.Title, hash: r.Hash, name: r.Title, wanted: wantedFrom(r)}
	if noted, err := s.lacksNoted(ctx, d); err != nil || noted {
		return noted, err
	}
	if r.Hash == "" {
		return false, nil
	}
	files, err := s.torrents.Files(ctx, r.Hash)
	if errors.Is(err, qbit.ErrNotFound) || err == nil && len(files) == 0 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// What is taken from the packs has been by now, if they have it.
	key := s.key(ctx, kindShow, t.ID)
	if t.Kind == kindFilm {
		key = s.allFilms(ctx)
	}
	packs, err := s.store.Packs(ctx, key)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(packs, func(p store.Pack) bool { return p.Path != "" && strings.EqualFold(p.Hash, r.Hash) }) {
		return true, nil
	}
	_, f, err := s.fault(ctx, d, files)
	return f.why != "", err
}

// lacksNoted reports whether it's on record that a release lacks all that it would be grabbed for.
func (s *Supervisor) lacksNoted(ctx context.Context, d grabbed) (bool, error) {
	noted := 0
	keys := s.lacksKeys(ctx, d)
	for _, key := range keys {
		names, err := s.store.SwappedOut(ctx, key)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(names, func(n string) bool { return plain(n) == plain(d.name) }) {
			noted++
		}
	}
	return noted > 0 && noted == len(keys), nil
}

// clearLacking clears a torrent in use that wasn't in the queue yet when it turned out to lack what it was
// grabbed for.
func (s *Supervisor) clearLacking(ctx context.Context, d grabbed) error {
	lacks := func(d grabbed) (bool, error) {
		names, err := s.store.SwappedOut(ctx, s.lacksKeys(ctx, d)[0])
		return slices.Contains(names, strings.ToLower(d.hash)), err
	}
	found := false
	if d.kind == kindFilm {
		var err error
		if found, err = lacks(d); err != nil {
			return err
		}
	}
	missing := map[int]bool{}
	for _, id := range d.holds {
		d.wanted = map[int]bool{id: true}
		if ok, err := lacks(d); err != nil {
			return err
		} else if ok {
			missing[id], found = true, true
		}
	}
	if d.wanted = missing; !found {
		return nil
	}
	if used, err := s.inUse(ctx, d.hash); err != nil || !used {
		return err
	}
	return s.clearUnused(ctx, d)
}

// clearUnused has the app stop watching a torrent in use that lacks what it was grabbed for. It would
// wait for that for good, and nothing else would be looked for. The torrent stays as it is.
func (s *Supervisor) clearUnused(ctx context.Context, d grabbed) error {
	q, ok, err := s.queuedAs(ctx, d)
	if err != nil || !ok {
		return err
	}
	if d.kind == kindFilm {
		if waits, err := s.otherFilmWaits(ctx, d); err != nil || waits {
			return err
		}
		return s.radarr.ClearDownload(ctx, q.QueueID)
	}
	episodes, err := s.sonarr.Episodes(ctx, d.id)
	if err != nil {
		return err
	}
	grabs, err := s.sonarr.Grabs(ctx, d.id, s.now().Add(-keepDecisions))
	if err != nil {
		return err
	}
	had, err := s.had(ctx, d.id)
	if err != nil {
		return err
	}
	// Sonarr may still be importing another that it was grabbed for. It lists every episode that the name claims.
	for _, g := range grabs {
		if strings.EqualFold(g.Hash, d.hash) && !d.wanted[g.Episode] &&
			slices.ContainsFunc(episodes, func(e arr.Episode) bool { return e.ID == g.Episode && !e.HasFile && !had[e.ID] }) {
			return nil
		}
	}
	return s.sonarr.ClearDownload(ctx, q.QueueID)
}

// otherFilmWaits reports whether another film is still to come from a torrent.
func (s *Supervisor) otherFilmWaits(ctx context.Context, d grabbed) (bool, error) {
	movies, err := s.radarr.Movies(ctx)
	if err != nil {
		return false, err
	}
	queued, err := s.radarr.QueuedMovies(ctx)
	if err != nil {
		return false, err
	}
	for _, m := range movies {
		if m.ID == d.id || m.HasFile {
			continue
		}
		packs, err := s.store.Packs(ctx, s.key(ctx, kindFilm, m.ID))
		if err != nil {
			return false, err
		}
		if strings.EqualFold(queued[m.ID].Hash, d.hash) || slices.ContainsFunc(packs, func(p store.Pack) bool { return strings.EqualFold(p.Hash, d.hash) }) {
			return true, nil
		}
	}
	return false, nil
}
