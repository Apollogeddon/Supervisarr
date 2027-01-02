package supervisor

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// With a torrent client configured, supervisarr chooses the files of a pack there, so that Radarr and
// Sonarr find only those: a client downloads or shows no others. Which episode or film a file is comes
// from its name, as opening one costs a download.

// fileTries is how many seconds the files of a torrent that was just added may take to be known. After
// that the next pass chooses.
const fileTries = 20

var (
	videos    = []string{".mkv", ".mp4", ".avi", ".m4v", ".ts", ".m2ts", ".wmv", ".mov", ".webm", ".mpg", ".mpeg"}
	subtitles = []string{".srt", ".ass", ".ssa", ".sub", ".idx", ".vtt", ".sup"}
	// sampleName is a clip of a few seconds, which has the name of the real thing.
	sampleName = regexp.MustCompile(`(?i)(^|[^a-z])sample([^a-z]|$)`)
	// numbers is where a file name says which episodes it has, without the "v2" of a corrected one.
	numbers = regexp.MustCompile(`(?i)\b(s\d{1,3}[ ._-]*e\d{1,4}(?:[ ._-]*e\d{1,4})*|\d{1,2}x\d{1,3})(?:v\d)?\b`)
)

// torrentFile is a video or its subtitles in a torrent, and what the app makes of its name.
type torrentFile struct {
	qbit.File
	arr.Parsed
	video  bool
	season bool // whether its name says which season it's of
}

// hasAny reports whether the file is of one of these episodes.
func (f torrentFile) hasAny(episodes map[int]bool) bool {
	return slices.ContainsFunc(f.Episodes, func(id int) bool { return episodes[id] })
}

// at is where the file is for the app that sees its download at folder, which can be the file itself: qBittorrent says
// so of a torrent with one file, also when that is in a folder.
func (f torrentFile) at(folder string) string {
	name := path.Base(folder)
	switch {
	case f.Name == name || strings.HasSuffix(folder, "/"+f.Name):
		return folder
	case strings.HasPrefix(f.Name, name+"/"):
		return path.Join(path.Dir(folder), f.Name)
	case path.Base(f.Name) == name:
		return folder // of a client that leaves out the torrent's own folder
	}
	return path.Join(folder, f.Name) // of a client that leaves out the torrent's own folder
}

// readNames keeps the videos and subtitles in files, and has parse say what each is.
func readNames(files []qbit.File, parse func(name string) (arr.Parsed, error)) ([]torrentFile, error) {
	var out []torrentFile
	for _, f := range files {
		ext := strings.ToLower(path.Ext(f.Name))
		video := slices.Contains(videos, ext)
		if !video && !slices.Contains(subtitles, ext) || sampleName.MatchString(f.Name) {
			continue
		}
		if !filepath.IsLocal(f.Name) {
			continue // the app would be sent outside the download for it
		}
		name := strings.TrimSuffix(path.Base(f.Name), path.Ext(f.Name))
		p, err := parse(name)
		if err != nil {
			return nil, err
		}
		out = append(out, torrentFile{File: f, Parsed: p, video: video, season: numbers.MatchString(name)})
	}
	return out, nil
}

// episodeFiles says which episodes of a show the files of a torrent are.
func (s *Supervisor) episodeFiles(ctx context.Context, series int, title string, files []qbit.File) ([]torrentFile, error) {
	return readNames(files, func(name string) (arr.Parsed, error) {
		p, err := s.sonarr.Parse(ctx, name)
		if err != nil || p.Series == series && len(p.Episodes) > 0 {
			return p, err
		}
		// Files in a pack often leave out the show, or call it something else than Sonarr does.
		short := name
		if n := numbers.FindStringSubmatch(name); n != nil {
			short = n[1]
		}
		again, err := s.sonarr.Parse(ctx, title+" "+short)
		if err != nil {
			return p, err
		}
		if p.Episodes = nil; again.Series == series {
			p.Series, p.Episodes, p.Languages = again.Series, again.Episodes, again.Languages
		}
		return p, nil
	})
}

// filmFiles says which of the files of a torrent are a movie.
func (s *Supervisor) filmFiles(ctx context.Context, movie int, files []qbit.File) ([]torrentFile, error) {
	out, err := readNames(files, func(name string) (arr.Parsed, error) { return s.radarr.Parse(ctx, name) })
	return slices.DeleteFunc(out, func(f torrentFile) bool { return f.Movie != movie }), err
}

// newFiles waits for a torrent that was just added to have files.
func (s *Supervisor) newFiles(ctx context.Context, hash string) ([]qbit.File, error) {
	for try := 1; ; try++ {
		files, err := s.torrents.Files(ctx, hash)
		if len(files) > 0 || err != nil && !errors.Is(err, qbit.ErrNotFound) || try == fileTries {
			return files, err
		}
		if err := s.sleep(ctx, time.Second); err != nil {
			return nil, err
		}
	}
}

// only has the torrent client leave out every file but the ones chosen. In a torrent in use the others
// stay as they are.
func (s *Supervisor) only(ctx context.Context, hash string, files []qbit.File, chosen []torrentFile) error {
	var on, off []int
	for _, f := range files {
		switch want := slices.ContainsFunc(chosen, func(c torrentFile) bool { return c.Index == f.Index }); {
		case want && f.Priority == 0:
			on = append(on, f.Index)
		case !want && f.Priority > 0:
			off = append(off, f.Index)
		}
	}
	if len(off) > 0 {
		if used, err := s.inUse(ctx, hash); err != nil {
			return err
		} else if used {
			off = nil
		}
	}
	return errors.Join(s.torrents.Want(ctx, hash, off, false), s.torrents.Want(ctx, hash, on, true))
}

// chosenKey is where it's noted that the files of a pack have been chosen.
func (s *Supervisor) chosenKey(ctx context.Context, hash string) string {
	return s.key(ctx, "chosen", 0) + "/" + strings.ToLower(hash)
}

// chooseEpisodes leaves only those episodes in a pack. It leaves the pack whole when it has none of
// them by name, for Sonarr to make something of.
func (s *Supervisor) chooseEpisodes(ctx context.Context, title, hash string, files []qbit.File, named []torrentFile, wanted map[int]bool) error {
	chosen := slices.DeleteFunc(named, func(f torrentFile) bool { return !f.hasAny(wanted) })
	if slices.ContainsFunc(chosen, func(f torrentFile) bool { return f.video }) {
		if err := s.only(ctx, hash, files, chosen); err != nil {
			return err
		}
	} else {
		s.log.Warn("could not tell which files of a pack are the episodes to get", "title", title, "files", len(files))
	}
	return s.store.SetSearched(ctx, s.chosenKey(ctx, hash), s.now())
}

// chooseQueued chooses the episodes in the packs on their way whose files weren't known before.
func (s *Supervisor) chooseQueued(ctx context.Context, lib *library) error {
	if s.sonarr == nil || s.torrents == nil {
		return nil
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return err
	}
	packs, holds := map[string]arr.Download{}, map[string][]int{}
	for id, d := range queued {
		if d.Hash != "" {
			packs[d.Hash], holds[d.Hash] = d, append(holds[d.Hash], id)
		}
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
		if i < 0 || len(holds[hash]) < 2 {
			continue
		}
		ctx := s.forTitle(ctx, kindShow, lib.series[i].Details)
		if at, err := s.store.LastSearch(ctx, s.chosenKey(ctx, hash)); err != nil {
			return err
		} else if !at.IsZero() {
			if err := s.chooseMore(ctx, lib.series[i], d, holds[hash], at); err != nil {
				s.log.Warn("could not choose more files of a pack", "title", lib.series[i].Title, "err", err)
			}
			continue
		}
		if err := s.chooseLate(ctx, lib.series[i], d, holds[hash]); err != nil {
			s.log.Warn("could not choose the files of a pack", "title", lib.series[i].Title, "err", err)
		}
	}
	return ctx.Err()
}

func (s *Supervisor) chooseLate(ctx context.Context, sh arr.Series, d arr.Download, holds []int) error {
	files, err := s.torrents.Files(ctx, d.Hash)
	if err != nil || len(files) == 0 {
		return err
	}
	episodes, err := s.sonarr.Episodes(ctx, sh.ID)
	if err != nil {
		return err
	}
	had, asked, err := s.hadAndAsked(ctx, sh.ID)
	if err != nil {
		return err
	}
	seen, err := s.seen(ctx, sh.ID)
	if err != nil {
		return err
	}
	from, err := s.upTo(ctx, sh.ID)
	if err != nil {
		return err
	}
	wanted := map[int]bool{}
	for _, e := range s.plan(episodes, had, asked, seen, from).missing {
		if slices.Contains(holds, e.ID) {
			wanted[e.ID] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	why := "only the episodes you want, from "
	if used, err := s.inUse(ctx, d.Hash); err != nil {
		return err
	} else if used {
		why = "the episodes you want and what was on already, from "
	}
	return s.act(ctx, "choose", kindShow, sh.Title, why+d.Name,
		func() error {
			named, err := s.episodeFiles(ctx, sh.ID, sh.Title, files)
			if err != nil {
				return err
			}
			return s.chooseEpisodes(ctx, sh.Title, d.Hash, files, named, wanted)
		})
}

// chooseMore adds the episodes that the user asked for after the files of a pack on its way were
// chosen. The files that were chosen stay.
func (s *Supervisor) chooseMore(ctx context.Context, sh arr.Series, d arr.Download, holds []int, chosen time.Time) error {
	asked, err := s.askedFor(ctx, sh.ID)
	if err != nil {
		return err
	}
	wanted := map[int]bool{}
	for _, id := range holds {
		if at, ok := asked[id]; ok && !at.Before(chosen) {
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	files, err := s.torrents.Files(ctx, d.Hash)
	if err != nil {
		return err
	}
	named, err := s.episodeFiles(ctx, sh.ID, sh.Title, files)
	if err != nil {
		return err
	}
	var on []int
	for _, f := range named {
		if f.Priority == 0 && f.hasAny(wanted) {
			on = append(on, f.Index)
		}
	}
	if len(on) > 0 {
		err = s.act(ctx, "choose", kindShow, sh.Title, "more episodes you want, from "+d.Name,
			func() error { return s.torrents.Want(ctx, d.Hash, on, true) })
	}
	if err != nil {
		return err
	}
	return s.store.SetSearched(ctx, s.chosenKey(ctx, d.Hash), s.now())
}

// fromTorrent takes the episodes in fresh out of a pack that the torrent client has, and out of need.
// It reports false when it can't tell, so that Sonarr can have a look instead.
func (s *Supervisor) fromTorrent(ctx context.Context, sh arr.Series, p store.Pack, fresh map[int]string, need map[int]bool) (bool, error) {
	files, err := s.torrents.Files(ctx, p.Hash)
	if errors.Is(err, qbit.ErrNotFound) {
		return true, nil // you removed it, so it has nothing any more
	}
	if err != nil {
		return false, err
	}
	named, err := s.episodeFiles(ctx, sh.ID, sh.Title, files)
	if err != nil {
		return false, err
	}
	whole, err := s.sonarr.Parse(ctx, p.Name)
	if err != nil {
		return false, err
	}
	var on []int
	for _, f := range named {
		if f.Priority == 0 && slices.ContainsFunc(f.Episodes, func(id int) bool { return fresh[id] != "" }) {
			on = append(on, f.Index)
		}
	}
	if len(on) > 0 && !s.dry(ctx) {
		if err := s.torrents.Want(ctx, p.Hash, on, true); err != nil {
			return false, err
		}
	}
	found := false
	for _, f := range named {
		found = found || f.video && len(f.Episodes) > 0
		if !f.video || len(f.Episodes) == 0 || slices.ContainsFunc(f.Episodes, func(id int) bool { return fresh[id] == "" }) {
			continue
		}
		if !f.Done() {
			if ok, err := s.arriving(ctx, f.Episodes, fresh, p); err != nil || !ok {
				if err != nil {
					return false, err
				}
				continue
			}
		} else {
			if f.Quality.Quality.ID == 0 {
				f.Quality = whole.Quality
			}
			if f.Group == "" {
				f.Group = whole.Group
			}
			if err := s.act(ctx, "import", kindShow, fresh[f.Episodes[0]], "it's in a pack that is there already: "+p.Name,
				func() error {
					return s.takes(ctx, p.Hash, func() error { return s.sonarr.ImportParsed(ctx, sh.ID, p.Hash, f.at(p.Path), f.Parsed) })
				}); err != nil {
				return false, err
			}
		}
		for _, id := range f.Episodes {
			delete(need, id)
			delete(fresh, id)
		}
	}
	return found, nil
}

// arriving reports whether to go on waiting for episodes whose file in a pack is being downloaded.
func (s *Supervisor) arriving(ctx context.Context, episodes []int, names map[int]string, p store.Pack) (bool, error) {
	if err := s.takes(ctx, p.Hash, nil); err != nil {
		return false, err
	}
	key := s.key(ctx, "arriving", episodes[0])
	since, err := s.store.LastSearch(ctx, key)
	if err != nil {
		return false, err
	}
	switch waited := s.now().Sub(since); {
	case waited > packAgain: // from another time, or never
		if err := s.store.SetSearched(ctx, key, s.now()); err != nil {
			return false, err
		}
		if err := s.act(ctx, "download", kindShow, names[episodes[0]], "it's in a pack that is there already: "+p.Name, nil); err != nil {
			return false, err
		}
	case waited > max(retryAfter, s.cfg.Releases.StalledAfter):
		return false, nil
	}
	// The next pass looks again.
	for _, id := range episodes {
		if err := s.store.ForgetSearches(ctx, s.key(ctx, "import", id)); err != nil {
			return false, err
		}
	}
	return true, nil
}

// wholeAgain has the torrent client fetch all of the packs of a show that is to be kept. Sonarr may
// choose one of them again, and would only find the files chosen before. Those that are saved stay as they are.
func (s *Supervisor) wholeAgain(ctx context.Context, series int, saved func(hash string) bool) error {
	packs, err := s.store.Packs(ctx, s.key(ctx, kindShow, series))
	if err != nil || s.torrents == nil {
		return err
	}
	for _, p := range packs {
		if saved != nil && saved(p.Hash) {
			continue
		}
		files, err := s.torrents.Files(ctx, p.Hash)
		if errors.Is(err, qbit.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		var off []int
		for _, f := range files {
			if f.Priority == 0 {
				off = append(off, f.Index)
			}
		}
		if err := s.torrents.Want(ctx, p.Hash, off, true); err != nil {
			return err
		}
	}
	return nil
}
