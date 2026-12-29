package supervisor

import (
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Some shows, mostly finished ones, are only shared as a series pack: one torrent with several
// seasons. Sonarr never takes one by itself, so supervisarr names the episodes it wants from it. With
// a torrent client configured it does the same for a pack of one season.

// packAgain is how long to leave a series pack that didn't have an episode it should have had.
const packAgain = 7 * 24 * time.Hour

// worthIt reports whether to take a pack for the episodes that are wanted from it. One that is mostly
// unwanted wastes space when every file is downloaded in full.
func (s *Supervisor) worthIt(wanted, of int) bool {
	return s.torrents != nil || s.cfg.Watchlist.Mode == config.Stream || 2*wanted >= of
}

// inPart reports whether a release is a pack that can be taken for some of its episodes.
func (s *Supervisor) inPart(r arr.Release) bool {
	return r.SeriesPack() || s.torrents != nil && r.Hash != "" && r.Pack()
}

// usable approves the packs that have an episode in need, and turns down the releases that
// were swapped out.
func (s *Supervisor) usable(ctx context.Context, series int, need map[int]bool, releases []arr.Release) ([]arr.Release, error) {
	if slices.ContainsFunc(releases, s.inPart) {
		tried, err := s.tried(ctx, series)
		if err != nil {
			return nil, err
		}
		for i, r := range releases {
			if !s.inPart(r) {
				continue
			}
			var wanted []int
			for _, e := range r.Episodes {
				if need[e.ID] && !tried[packed{e.ID, plain(r.Title)}] {
					wanted = append(wanted, e.ID)
				}
			}
			if r.Approved && len(wanted) == len(r.Episodes) {
				continue // Sonarr can have all of it
			}
			// Or Sonarr would get all of one that nothing is wanted from.
			releases[i].Approved = false
			if len(wanted) > 0 && s.worthIt(len(wanted), len(r.Episodes)) {
				releases[i].Approved, releases[i].FullSeason, releases[i].Wanted = true, true, wanted
			}
		}
	}
	return s.withoutSwapped(ctx, kindShow, series, releases)
}

// packed is an episode in a release.
type packed struct {
	episode int
	release string
}

// tried returns the episodes that were grabbed lately, by release. One that is needed all the same
// wasn't in there, and Sonarr doesn't check that for a series pack.
func (s *Supervisor) tried(ctx context.Context, series int) (map[packed]bool, error) {
	grabs, err := s.sonarr.Grabs(ctx, series, s.now().Add(-packAgain))
	if err != nil {
		return nil, err
	}
	show, err := s.store.WantedAgain(ctx, s.key(ctx, kindShow, series))
	if err != nil {
		return nil, err
	}
	out, removed := map[packed]bool{}, map[string]bool{}
	for _, g := range grabs {
		gone, asked := removed[g.Hash]
		if !asked {
			gone = s.removed(ctx, g.Hash)
			removed[g.Hash] = gone
		}
		if gone {
			continue
		}
		again, err := s.store.WantedAgain(ctx, s.key(ctx, "episode", g.Episode))
		if err != nil {
			return nil, err
		}
		if !g.At.Before(show) && !g.At.Before(again) {
			out[packed{g.Episode, plain(g.Release)}] = true
		}
	}
	return out, nil
}

// removed reports whether the torrent client no longer has a torrent. Whoever removed it before Sonarr
// imported it left nothing in Sonarr's history, so what it lacked isn't known.
func (s *Supervisor) removed(ctx context.Context, hash string) bool {
	if s.torrents == nil || hash == "" {
		return false
	}
	_, err := s.torrents.Files(ctx, hash)
	return errors.Is(err, qbit.ErrNotFound)
}

// cover notes that a series pack is on its way with episodes of any season, so that none of them is
// searched for before the pack shows up in the queue.
func (s *Supervisor) cover(ctx context.Context, episodes []int, left, need map[int]bool) {
	for _, id := range episodes {
		delete(left, id)
		delete(need, id)
		if err := s.store.SetSearched(ctx, s.key(ctx, "episode", id), s.now()); err != nil {
			s.log.Error("could not save a search", "episode", id, "err", err)
		}
	}
}

// clearPacks takes the packs that were imported out of Sonarr's queue. Sonarr expects every
// episode of a pack, so one with some that weren't wanted, or are missing, would stay there for good
// and look like it's still on its way.
func (s *Supervisor) clearPacks(ctx context.Context, lib *library) error {
	if s.sonarr == nil {
		return nil
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return err
	}
	packs, seasons, holds := map[string]arr.Download{}, map[string]map[int]bool{}, map[string][]int{}
	for id, d := range queued {
		if d.Hash == "" || !d.Finished() {
			continue
		}
		if packs[d.Hash] = d; seasons[d.Hash] == nil {
			seasons[d.Hash] = map[int]bool{}
		}
		seasons[d.Hash][d.Season] = true
		holds[d.Hash] = append(holds[d.Hash], id)
	}
	swapping, err := s.inSwap(ctx)
	if err != nil {
		return err
	}
	for hash, d := range packs {
		if swapping[strings.ToLower(hash)] {
			continue
		}
		i := slices.IndexFunc(lib.series, func(sh arr.Series) bool { return sh.ID == d.Series && managed(sh.Tags, lib.forTV.Tag) })
		if i < 0 || len(seasons[hash]) < 2 && (s.torrents == nil || len(holds[hash]) < 2) {
			continue
		}
		ctx := s.forTitle(ctx, kindShow, lib.series[i].Details)
		imported, err := s.sonarr.Imported(ctx, d.Series, hash)
		if err != nil {
			return err
		}
		if !imported {
			continue // a real problem, which the user should see in Sonarr
		}
		if wait, err := s.stillImporting(ctx, d, holds[hash]); err != nil || wait {
			if err != nil {
				return err
			}
			continue
		}
		if d.Path != "" {
			if err := s.store.KeepPack(ctx, s.key(ctx, kindShow, d.Series), store.Pack{Hash: hash, Name: d.Name, Path: d.Path}); err != nil {
				return err
			}
		}
		if err := s.act(ctx, "clear", kindShow, lib.series[i].Title, "Sonarr imported what it could from "+d.Name,
			func() error { return s.sonarr.ClearDownload(ctx, d.QueueID) }); err != nil {
			return err
		}
	}
	return nil
}

// stillImporting reports whether Sonarr may yet import an episode of a pack that is wanted: it keeps
// trying, and a stream can take a while to deliver the start of a file.
func (s *Supervisor) stillImporting(ctx context.Context, d arr.Download, holds []int) (bool, error) {
	episodes, err := s.sonarr.Episodes(ctx, d.Series)
	if err != nil {
		return false, err
	}
	had, err := s.had(ctx, d.Series)
	if err != nil {
		return false, err
	}
	waiting := map[int]bool{}
	for _, e := range episodes {
		if !e.HasFile && !had[e.ID] && slices.Contains(holds, e.ID) {
			waiting[e.ID] = true
		}
	}
	if len(waiting) == 0 {
		return false, nil
	}
	recent, err := s.sonarr.Grabs(ctx, d.Series, s.now().Add(-retryAfter))
	return slices.ContainsFunc(recent, func(g arr.Grab) bool { return plain(g.Release) == plain(d.Name) && waiting[g.Episode] }), err
}

// recallPacks remembers the packs that left Sonarr's queue before clearPacks saw them. Sonarr drops one by itself
// when it can't tell the show from its name, or had all of it before, and then turns it down in a search.
func (s *Supervisor) recallPacks(ctx context.Context, sh arr.Series, episodes []arr.Episode, queued arr.Queue, need map[int]bool) error {
	if s.torrents == nil || len(need) == 0 {
		return nil
	}
	past, err := s.sonarr.Past(ctx, sh.ID)
	if err != nil {
		return err
	}
	there := map[int]bool{}
	for _, e := range episodes {
		there[e.ID] = e.HasFile
	}
	// A copy that was replaced isn't one to take more from, even while the client still has it.
	forgotten := past.InUse(func(id int) bool { return there[id] })
	for _, d := range queued {
		delete(forgotten, strings.ToLower(d.Hash))
	}
	key := s.key(ctx, kindShow, sh.ID)
	packs, err := s.store.Packs(ctx, key)
	if err != nil {
		return err
	}
	for _, p := range packs {
		delete(forgotten, strings.ToLower(p.Hash))
	}
	if len(forgotten) == 0 {
		return nil
	}
	swapping, err := s.inSwap(ctx)
	if err != nil {
		return err
	}
	names := past.Downloads()
	for _, hash := range slices.Sorted(maps.Keys(forgotten)) {
		if swapping[hash] {
			continue
		}
		files, err := s.torrents.Files(ctx, hash)
		if errors.Is(err, qbit.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if folder := packFolder(files, forgotten[hash]); folder != "" {
			if err := s.store.KeepPack(ctx, key, store.Pack{Hash: hash, Name: names[hash], Path: folder}); err != nil {
				return err
			}
			s.log.Info("remembered a pack from before", "title", sh.Title, "pack", names[hash])
		}
	}
	return nil
}

// packFolder returns where a torrent with several videos is for the app, which took one of its files from there. It
// returns "" when that can't be told.
func packFolder(files []qbit.File, taken string) string {
	count, folder := 0, ""
	for _, f := range files {
		if !slices.Contains(videos, strings.ToLower(path.Ext(f.Name))) || sampleName.MatchString(f.Name) {
			continue
		}
		count++
		top, _, inFolder := strings.Cut(f.Name, "/")
		if parent, ok := strings.CutSuffix(taken, "/"+f.Name); ok && inFolder {
			folder = parent + "/" + top
		}
	}
	if count < 2 {
		return ""
	}
	return folder
}

// fromPacks imports the episodes in need that are in a pack from before, and takes them out of need.
// The torrent client has the pack already, and Sonarr won't take the same one twice.
func (s *Supervisor) fromPacks(ctx context.Context, sh arr.Series, episodes []arr.Episode, need map[int]bool) error {
	packs, err := s.store.Packs(ctx, s.key(ctx, kindShow, sh.ID))
	if err != nil || len(packs) == 0 {
		return err
	}
	// One that didn't import the last time is searched for instead.
	fresh := map[int]string{}
	for _, e := range episodes {
		ok, err := s.due(ctx, s.key(ctx, "import", e.ID), nil)
		if err != nil {
			return err
		}
		if !need[e.ID] || !ok {
			continue
		}
		fresh[e.ID] = episodeName(sh.Title, e)
		if err := s.store.SetSearched(ctx, s.key(ctx, "import", e.ID), s.now()); err != nil {
			return err
		}
	}
	turnedDown, err := s.store.SwappedOut(ctx, s.key(ctx, kindShow, sh.ID))
	if err != nil {
		return err
	}
	for _, p := range packs {
		if len(fresh) == 0 {
			return nil
		}
		if slices.ContainsFunc(turnedDown, func(name string) bool { return plain(name) == plain(p.Name) }) {
			continue
		}
		if s.torrents != nil {
			done, err := s.fromTorrent(ctx, sh, p, fresh, need)
			if err != nil {
				s.log.Warn("could not choose from a pack", "title", sh.Title, "pack", p.Name, "err", err)
			}
			if done || err != nil {
				continue
			}
		}
		files, err := s.sonarr.FilesIn(ctx, sh.ID, p.Path)
		if err != nil {
			s.log.Warn("could not look in a pack", "title", sh.Title, "pack", p.Name, "err", err)
			continue
		}
		for _, f := range files {
			if len(f.Episodes) == 0 || slices.ContainsFunc(f.Episodes, func(id int) bool { return fresh[id] == "" }) {
				continue
			}
			if err := s.act(ctx, "import", kindShow, fresh[f.Episodes[0]], "it's in a pack that is there already: "+p.Name,
				func() error {
					return s.takes(ctx, p.Hash, func() error { return s.sonarr.ImportFile(ctx, sh.ID, p.Hash, f) })
				}); err != nil {
				return err
			}
			for _, id := range f.Episodes {
				delete(need, id)
				delete(fresh, id)
			}
		}
	}
	return nil
}
