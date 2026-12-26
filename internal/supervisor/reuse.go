package supervisor

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// A torrent client takes a torrent that it has already for a new one, and goes on with the files it
// has. What Radarr or Sonarr imported from it may still play from there, so then nothing of it is
// switched off or dropped, whatever it was grabbed for this time.

// anewKey is where it's noted when a torrent was last added that the client didn't have any more.
func (s *Supervisor) anewKey(ctx context.Context, hash string) string {
	return s.key(ctx, "anew", 0) + "/" + strings.ToLower(hash)
}

// inUse reports whether any film or episode came from a torrent. What came from it before it was
// removed and added anew doesn't count.
func (s *Supervisor) inUse(ctx context.Context, hash string) (bool, error) {
	anew, err := s.store.LastSearch(ctx, s.anewKey(ctx, hash))
	if err != nil {
		return false, err
	}
	if anew.IsZero() {
		if has, err := s.store.HasPack(ctx, hash); err != nil || has {
			return has, err
		}
	}
	var apps []*arr.Client
	if s.radarr != nil {
		apps = append(apps, &s.radarr.Client)
	}
	if s.sonarr != nil {
		apps = append(apps, &s.sonarr.Client)
	}
	for _, c := range apps {
		imports, err := c.ImportsFrom(ctx, hash)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(imports, func(i arr.Import) bool { return i.At.After(anew) }) {
			return true, nil
		}
	}
	return false, nil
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

func (s *Supervisor) noteLacks(ctx context.Context, d grabbed) error {
	for _, key := range s.lacksKeys(ctx, d) {
		if err := s.store.SwapOut(ctx, key, d.name, s.now()); err != nil {
			return err
		}
	}
	return nil
}

// lacks reports whether a release is a torrent in use that doesn't have what it would be grabbed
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
	noted := 0
	keys := s.lacksKeys(ctx, d)
	for _, key := range keys {
		names, err := s.store.SwappedOut(ctx, key)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(names, func(n string) bool { return plain(n) == plain(r.Title) }) {
			noted++
		}
	}
	if noted > 0 && noted == len(keys) {
		return true, nil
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
	if used, err := s.inUse(ctx, r.Hash); err != nil || !used {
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

// clearUnused has the app stop watching a torrent in use that lacks what it was grabbed for. It would
// wait for that for good, and nothing else would be looked for. The torrent stays as it is.
func (s *Supervisor) clearUnused(ctx context.Context, d grabbed) error {
	if ok, err := s.waitQueued(ctx, d); err != nil || !ok {
		return err
	}
	q, ok, err := s.queuedAs(ctx, d)
	if err != nil || !ok {
		return err
	}
	if d.kind == kindFilm {
		return s.radarr.ClearDownload(ctx, q.QueueID)
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return err
	}
	episodes, err := s.sonarr.Episodes(ctx, d.id)
	if err != nil {
		return err
	}
	for _, e := range episodes {
		if strings.EqualFold(queued[e.ID].Hash, d.hash) && !e.HasFile && !d.wanted[e.ID] {
			return nil // Sonarr may still be importing that one
		}
	}
	return s.sonarr.ClearDownload(ctx, q.QueueID)
}
