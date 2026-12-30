package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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

// A stream that is good enough to keep needn't be downloaded again: the torrent client saves its files, and Radarr
// or Sonarr takes them from there. Until they can, the title stays the stream that it is, so that anything that goes
// wrong only means that another copy is downloaded, as without this. Every step is saved before the next.

const (
	// saveTries is how often a step of it may go wrong.
	saveTries = 3
	// missFor is how long the client may not list a torrent, as when it restarts, before it's taken to be gone.
	missFor = 10 * time.Minute
	// saveSpare is what has to stay free on the disk beside what is saved. A client may insist on some too.
	saveSpare = 1 << 30
	// takeWait is how many seconds to wait for its app to take the files, before the next pass looks.
	takeWait = 10
)

// Why the copy that is there isn't kept.
const (
	whyNotGood    = "Your copy isn't good enough to keep. Downloading a better one."
	whyNoTorrent  = "Your torrent client doesn't have your copy any more. Downloading it again."
	whyCantSave   = "Your torrent client can't save to the folder in the settings. Downloading it again."
	whySaveFailed = "Your torrent client couldn't save your copy. Downloading it again."
	whySaveSlow   = "Saving your copy took too long. Downloading it again."
	whyNoRoom     = "There isn't enough free space to keep your copy, so it stays a stream."
	whyCantOpen   = "%s can't use the saved copy. Downloading it again."
)

// errNotYet has the next pass look again.
var errNotYet = errors.New("not yet")

// saves reports whether the copy of a stream can be kept.
func (s *Supervisor) saves() bool {
	return s.torrents != nil && s.cfg.Torrent.SaveFolder != "" && s.cfg.Watchlist.Mode == config.Stream
}

// saver takes one title further from being streamed to being kept with the same files.
type saver struct {
	*Supervisor
	key  string
	t    kept
	r    store.Saving
	lib  *library
	keep store.Keep
}

func (v *saver) save(ctx context.Context) error {
	return v.store.SetSaving(context.WithoutCancel(ctx), v.key, v.r) // a restart must find what was just done
}

func (v *saver) to(ctx context.Context, stage string) error {
	v.r.Stage, v.r.Tries, v.r.Command, v.r.Missed = stage, 0, 0, time.Time{}
	return v.save(ctx)
}

// saveCopy takes a title that is kept a step further, if the copy that is there can be. instead is set when another
// is to be downloaded.
func (s *Supervisor) saveCopy(ctx context.Context, key string, k store.Keep, t kept, lib *library) (done, instead bool, err error) {
	all, err := s.store.Savings(ctx)
	if err != nil {
		return false, false, err
	}
	r, ok := all[key]
	switch {
	case ok && !r.Active() && !r.At.Before(k.At):
		return r.Stopped, !r.Stopped, nil // it was given up on
	case ok && r.Active():
		// It goes on even when that was turned off meanwhile, as the client is at it.
	case !t.managed || !s.saves():
		return false, true, nil
	default:
		r = store.Saving{Kind: k.Kind, ID: k.ID, Title: t.Title, Known: appID(k.Kind, t.Details), At: k.At, Folder: path.Clean(s.cfg.Torrent.SaveFolder)}
	}
	v := &saver{s, key, t, r, lib, k}
	if !t.managed && r.Stage != store.SaveReady && r.Stage != store.SaveAdding {
		return false, true, v.giveUp(ctx, "") // someone else moved it on
	}
	for {
		stage := v.r.Stage
		switch stage {
		case store.SaveChoosing:
			err = v.choosing(ctx)
		case store.SaveSaving:
			err = v.saving(ctx)
		case store.SaveChecking:
			err = v.checking(ctx)
		case store.SaveReady:
			err = v.moving(ctx)
		case store.SaveAdding:
			if done, err = v.adding(ctx); done && err == nil {
				// In this order, or a restart in between would have it all downloaded.
				return true, false, errors.Join(s.store.DropKeep(ctx, key), s.store.DropSaving(ctx, key))
			}
		}
		if errors.Is(err, errNotYet) {
			return false, false, nil
		}
		if err != nil || !v.r.Active() || v.r.Stage == stage {
			over := err == nil && !v.r.Active()
			return over && v.r.Stopped, over && !v.r.Stopped, err
		}
	}
}

// giveUp ends it for a download, or for nothing to be said about it without a why.
func (v *saver) giveUp(ctx context.Context, why string) error {
	v.r.Ended, v.r.Why = v.now(), why
	if err := v.save(ctx); err != nil {
		return err
	}
	v.putBack(ctx, v.r)
	if why == "" {
		return nil
	}
	return v.act(ctx, "not save", v.r.Kind, v.r.Title, why, nil)
}

// stop ends it with the title still a stream, as a download wouldn't fit either.
func (v *saver) stop(ctx context.Context) error {
	v.r.Ended, v.r.Stopped, v.r.Why = v.now(), true, whyNoRoom
	if err := v.save(ctx); err != nil {
		return err
	}
	v.putBack(ctx, v.r)
	return v.act(ctx, "not keep", v.r.Kind, v.r.Title, whyNoRoom, nil)
}

// room reports whether so much more fits on the disk of the library that the title goes to. Its app may have to
// make a copy, and that is on this disk.
func (v *saver) room(ctx context.Context, size int64) (bool, error) {
	return v.fits(ctx, v.r.Kind, path.Join(v.folderOf(v.keepsIn(v.r.Kind, v.t.Details)), "x"), size+saveSpare)
}

// putBack has the client leave a torrent where it was. It may not do that, which only takes space.
func (s *Supervisor) putBack(ctx context.Context, r store.Saving) {
	all, err := s.store.Savings(ctx)
	if err != nil {
		s.log.Warn("could not see what else is being saved, so nothing goes back", "title", r.Title, "err", err)
		return
	}
	for _, t := range r.Torrents {
		if t.Was == "" || !t.Asked || slices.ContainsFunc(slicesOf(all), func(o store.Saving) bool {
			return o.Active() && (o.Kind != r.Kind || o.ID != r.ID) && o.Has(t.Hash)
		}) {
			continue
		}
		err := s.torrents.SetLocation(ctx, t.Hash, t.Was)
		if err == nil && len(t.On) > 0 {
			err = s.torrents.Want(ctx, t.Hash, t.On, false)
		}
		if err != nil {
			s.log.Warn("the torrent client didn't take a torrent back to where it was", "title", r.Title, "hash", t.Hash, "err", err)
		}
	}
}

func slicesOf(all map[string]store.Saving) []store.Saving {
	out := make([]store.Saving, 0, len(all))
	for _, r := range all {
		out = append(out, r)
	}
	return out
}

// endSavings puts back what is saved of titles that aren't to be kept after all, and forgets the old ones.
func (s *Supervisor) endSavings(ctx context.Context) error {
	s.offLock.Lock()
	defer s.offLock.Unlock()
	all, err := s.store.Savings(ctx)
	if err != nil || len(all) == 0 {
		return err
	}
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return err
	}
	for key, r := range all {
		if _, ok := keeps[key]; ok || !r.Active() && s.now().Sub(r.Ended) < tellFor {
			continue
		}
		ctx := s.forID(ctx, r.Kind, r.Known, r.Title)
		if s.dry(ctx) {
			continue
		}
		// Those of a title that has moved are done with, as its app has the files.
		if r.Active() && r.Stage != store.SaveReady && r.Stage != store.SaveAdding && s.torrents != nil {
			s.putBack(ctx, r)
		}
		if err := s.store.DropSaving(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// savingNow returns what is being saved of a title, if anything.
func (s *Supervisor) savingNow(ctx context.Context, kind string, id int) (store.Saving, bool, error) {
	all, err := s.store.Savings(ctx)
	r, ok := all[s.key(ctx, kind, id)]
	return r, ok && r.Active(), err
}

// inSaving reports whether a torrent is being saved, or imported from there.
func (s *Supervisor) inSaving(ctx context.Context, hash string) (bool, error) {
	all, err := s.store.Savings(ctx)
	return err != nil || slices.ContainsFunc(slicesOf(all), func(r store.Saving) bool { return r.Active() && r.Has(hash) }), err
}

// choosing finds what is good enough to keep.
func (v *saver) choosing(ctx context.Context) error {
	why, err := v.choose(ctx)
	if err != nil {
		return err
	}
	if len(v.r.Files) == 0 {
		return v.giveUp(ctx, why)
	}
	size := int64(0)
	for _, f := range v.r.Files {
		size += f.Size
	}
	if ok, err := v.room(ctx, size); err != nil {
		return err
	} else if !ok {
		return v.stop(ctx)
	}
	v.r.Moved = v.now()
	if err := v.to(ctx, store.SaveSaving); err != nil {
		return err
	}
	return v.act(ctx, "save", v.r.Kind, v.r.Title, "you asked to keep it, and it's good enough", nil)
}

// choose fills in the files to save and their torrents, or says why there are none.
func (v *saver) choose(ctx context.Context) (why string, err error) {
	have, err := v.copiesOf(ctx, v.r.Kind, v.r.ID)
	if err != nil {
		return "", err
	}
	good, err := v.goodToKeep(ctx, have.profile)
	if err != nil {
		return "", err
	}
	v.r.Gone = nil
	if v.r.Kind == kindShow {
		if v.r.Gone, err = v.gone(ctx, v.r.ID, slices.Collect(maps.Values(have.episodes))); err != nil {
			return "", err
		}
	}
	var fit []store.SavingFile
	seen := map[int]int{} // where each file of the app is in fit
	for _, h := range have.have {
		if h.download || h.file == 0 {
			continue
		}
		if i, ok := seen[h.file]; ok {
			if i >= 0 {
				fit[i].Episodes = append(fit[i].Episodes, h.ID)
			}
			continue
		}
		if seen[h.file] = -1; !good(h) || h.from.Hash == "" {
			why = cmp.Or(why, whyNotGood)
			continue
		}
		seen[h.file] = len(fit)
		fit = append(fit, store.SavingFile{
			Episodes: []int{h.ID}, Season: h.Season, Hash: strings.ToLower(h.from.Hash), Name: h.from.Path, Size: h.size,
			Quality: h.quality, Languages: h.languages, Group: h.group, Was: h.file,
		})
	}
	before, files := v.r.Torrents, v.r.Files
	v.r.Files, v.r.Torrents = nil, nil
	for _, f := range fit {
		if v.r.Has(f.Hash) {
			continue
		}
		var of []store.SavingFile
		for _, o := range fit {
			if o.Hash == f.Hash {
				of = append(of, o)
			}
		}
		t := store.SavingTorrent{Hash: f.Hash}
		if i := slices.IndexFunc(before, func(o store.SavingTorrent) bool { return o.Hash == f.Hash }); i >= 0 {
			t = before[i]
		}
		if of, err = v.inTorrent(ctx, &t, of, have); err != nil {
			return "", err
		}
		if len(of) == 0 {
			if !v.missing() {
				v.r.Files, v.r.Torrents = files, before
				return "", errors.Join(errNotYet, v.save(ctx))
			}
			why = whyNoTorrent
			continue
		}
		v.r.Files, v.r.Torrents = append(v.r.Files, of...), append(v.r.Torrents, t)
	}
	v.r.Missed = time.Time{}
	return why, nil
}

// gone returns the episodes that the user deleted, in order.
func (s *Supervisor) gone(ctx context.Context, series int, episodes []arr.Episode) ([]int, error) {
	had, err := s.hadFiles(ctx, series)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range episodes {
		if had[e.ID] && !e.HasFile {
			out = append(out, e.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}

// noteGone remembers what the user deleted of a show that is to be downloaded. Once it has moved, its streams look
// deleted as well.
func (s *Supervisor) noteGone(ctx context.Context, key string, k store.Keep, t kept) error {
	episodes, err := s.sonarr.Episodes(ctx, k.ID)
	if err != nil {
		return err
	}
	gone, err := s.gone(ctx, k.ID, episodes)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(episodes, func(e arr.Episode) bool { return e.Season != 0 && !slices.Contains(gone, e.ID) }) {
		gone = nil // nothing is left of it, so it's all of it that is wanted
	}
	all, err := s.store.Savings(ctx)
	if err != nil {
		return err
	}
	r, ok := all[key]
	if !ok || r.At.Before(k.At) {
		if len(gone) == 0 {
			return nil
		}
		r = store.Saving{Kind: k.Kind, ID: k.ID, Title: t.Title, Known: appID(k.Kind, t.Details), At: k.At, Ended: s.now()}
	}
	r.Gone = gone
	return s.store.SetSaving(ctx, key, r)
}

// getBest has the app find a title that was moved, but not what the user deleted of a show.
func (s *Supervisor) getBest(ctx context.Context, key string, k store.Keep, t kept) error {
	all, err := s.store.Savings(ctx)
	if err != nil {
		return err
	}
	r, ok := all[key]
	if k.Kind != kindShow || !ok || r.At.Before(k.At) || len(r.Gone) == 0 {
		return t.GetBest(ctx, t.id)
	}
	episodes, err := s.sonarr.Episodes(ctx, k.ID)
	if err != nil {
		return err
	}
	missing, err := s.monitorBut(ctx, k.ID, episodes, r.Gone, nil)
	if err != nil || len(missing) == 0 {
		return err
	}
	if episodes, err = s.sonarr.Episodes(ctx, k.ID); err != nil {
		return err
	}
	return s.searchByApp(ctx, k.ID, episodes, missing)
}

// monitorBut has Sonarr go on with a show except for some episodes, and returns those to look for.
func (s *Supervisor) monitorBut(ctx context.Context, series int, episodes []arr.Episode, gone []int, saved map[int]bool) (missing []int, err error) {
	m := arr.Monitoring{Seasons: map[int]bool{}, New: true}
	for _, e := range episodes {
		switch {
		case e.Season == 0:
			continue
		case slices.Contains(gone, e.ID):
			m.Off = append(m.Off, e.ID)
		default:
			m.On = append(m.On, e.ID)
			if s.isOut(e) && !saved[e.ID] {
				missing = append(missing, e.ID)
			}
		}
		m.Seasons[e.Season] = true
	}
	return missing, s.sonarr.Monitor(ctx, series, m)
}

// goodToKeep returns whether a copy is one that its app would look no further than.
func (v *saver) goodToKeep(ctx context.Context, profile int) (func(held) bool, error) {
	profiles, err := v.t.client.Profiles(ctx)
	if err == nil && v.t.profile != "" {
		profile, err = profiles.Named(v.t.profile)
	}
	if err != nil {
		return nil, err
	}
	allowed, weights, goals := profiles.Allowed(profile), profiles.Weights(profile), profiles.Goals()
	scores, least := profiles.Scores(profile)
	return func(h held) bool {
		score := 0
		for _, f := range h.formats {
			score += scores[f]
		}
		return allowed[h.quality.Quality.ID] && score >= least && goals[profile].Met(weights.Of(h.quality), score)
	}, nil
}

// inTorrent finds the files in a torrent. What else its app is going to want of a pack comes along, as it may well
// choose the same one for that, which the client has already. What the user deleted doesn't.
func (v *saver) inTorrent(ctx context.Context, t *store.SavingTorrent, want []store.SavingFile, have copies) ([]store.SavingFile, error) {
	files, err := v.torrents.Files(ctx, t.Hash)
	if errors.Is(err, qbit.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []store.SavingFile
	for _, f := range want {
		i := slices.IndexFunc(files, func(o qbit.File) bool { return f.Name == o.Name || strings.HasSuffix(f.Name, "/"+o.Name) })
		if i < 0 {
			i = slices.IndexFunc(files, func(o qbit.File) bool { return path.Base(f.Name) == path.Base(o.Name) && o.Size == f.Size })
		}
		if i < 0 {
			continue
		}
		f.Name, f.Size = files[i].Name, files[i].Size
		out = append(out, f)
	}
	if len(out) == 0 || v.r.Kind != kindShow {
		return out, nil
	}
	named, err := v.episodeFiles(ctx, v.r.ID, v.r.Title, files)
	if err != nil {
		return nil, err
	}
	saved := map[int]bool{}
	for _, f := range out {
		for _, id := range f.Episodes {
			saved[id] = true
		}
	}
	for _, f := range named {
		if !f.video || f.hasAny(saved) || len(f.Episodes) == 0 || slices.ContainsFunc(f.Episodes, func(id int) bool {
			e, ok := have.episodes[id]
			return !ok || e.HasFile || e.Season == 0 || !v.isOut(e) || slices.Contains(v.r.Gone, id)
		}) {
			continue
		}
		out = append(out, store.SavingFile{
			Episodes: f.Episodes, Season: have.episodes[f.Episodes[0]].Season, Hash: t.Hash, Name: f.Name, Size: f.Size,
			Quality: out[0].Quality, Languages: out[0].Languages, Group: out[0].Group,
		})
		for _, id := range f.Episodes {
			saved[id] = true
		}
	}
	return out, v.onlyWanted(ctx, t, files, named, saved)
}

// onlyWanted has the client get the files of the episodes that are saved, and not write those that are deleted.
func (v *saver) onlyWanted(ctx context.Context, t *store.SavingTorrent, files []qbit.File, named []torrentFile, saved map[int]bool) error {
	var on, off []int
	for _, f := range named {
		switch {
		case files[slices.IndexFunc(files, func(o qbit.File) bool { return o.Index == f.Index })].Priority == 0:
			if f.hasAny(saved) {
				on = append(on, f.Index)
			}
		case len(f.Episodes) > 0 && !slices.ContainsFunc(f.Episodes, func(id int) bool { return !slices.Contains(v.r.Gone, id) }):
			off = append(off, f.Index)
		}
	}
	if len(on) > 0 {
		t.On = append(t.On, on...)
		if err := v.torrents.Want(ctx, t.Hash, on, true); err != nil {
			return err
		}
	}
	if len(off) == 0 {
		return nil
	}
	if shared, err := v.shared(ctx, t.Hash); err != nil || shared {
		return err
	}
	return v.torrents.Want(ctx, t.Hash, off, false)
}

// shared reports whether anything but this show came from a torrent.
func (v *saver) shared(ctx context.Context, hash string) (bool, error) {
	if v.radarr != nil {
		imports, err := v.radarr.ImportsFrom(ctx, hash)
		if err != nil || len(imports) > 0 {
			return true, err
		}
	}
	imports, err := v.sonarr.ImportsFrom(ctx, hash)
	return slices.ContainsFunc(imports, func(i arr.Import) bool { return i.Series != v.r.ID }), err
}

// saving waits for the client to have written all of it.
func (v *saver) saving(ctx context.Context) error {
	now, err := v.torrents.All(ctx)
	if err != nil {
		return err
	}
	left, size, ready := int64(0), int64(0), true
	for i := range v.r.Torrents {
		t := &v.r.Torrents[i]
		info, ok := now.Of(t.Hash)
		if !ok {
			if v.missing() {
				return v.giveUp(ctx, whyNoTorrent)
			}
			return v.save(ctx)
		}
		size, left = size+info.Size, left+int64(float64(info.Size)*(1-min(info.Progress, 1)))
		if t.Asked && info.Failed() {
			if v.r.Tries++; v.r.Tries >= saveTries {
				if ok, err := v.room(ctx, int64(float64(info.Size)*(1-min(info.Progress, 1)))); err != nil {
					return err
				} else if !ok {
					return v.stop(ctx)
				}
				return v.giveUp(ctx, whySaveFailed)
			}
			t.Asked = false // to have it tried again
		}
		if info.In(v.r.Folder) {
			files, err := v.torrents.Files(ctx, t.Hash)
			if err != nil {
				return err
			}
			if t.Content = info.Content; !v.whole(*t, files) {
				ready = false
			}
			continue
		}
		ready = false
		if t.Asked {
			continue
		}
		if t.Was == "" {
			t.Was = info.SavePath
		}
		t.Asked = true
		if err := v.save(ctx); err != nil {
			return err
		}
		if err := v.torrents.SetLocation(ctx, info.Hash, v.r.Folder); errors.Is(err, qbit.ErrFolder) {
			v.log.Warn("the torrent client can't save a copy", "title", v.r.Title, "folder", v.r.Folder, "err", err)
			t.Asked = false
			return v.giveUp(ctx, whyCantSave)
		} else if err != nil {
			t.Asked = false
			return errors.Join(err, v.save(ctx))
		}
	}
	v.r.Missed = time.Time{}
	if left != v.r.Left || size != v.r.Size {
		v.r.Left, v.r.Size, v.r.Moved = left, size, v.now()
	}
	if ready {
		return v.to(ctx, store.SaveChecking)
	}
	if stuck, err := v.stalled(ctx); err != nil {
		return err
	} else if stuck {
		return v.giveUp(ctx, whySaveSlow)
	}
	return v.save(ctx)
}

// missing notes that the client doesn't list a torrent, and reports whether it's gone rather than restarting.
func (v *saver) missing() bool {
	if v.r.Missed.IsZero() {
		v.r.Missed = v.now()
	}
	return v.now().Sub(v.r.Missed) >= missFor
}

// whole reports whether the client has all of the files to save of a torrent, and notes where they are.
func (v *saver) whole(t store.SavingTorrent, files []qbit.File) bool {
	for i := range v.r.Files {
		f := &v.r.Files[i]
		if f.Hash != t.Hash {
			continue
		}
		at := slices.IndexFunc(files, func(o qbit.File) bool { return o.Name == f.Name })
		if at < 0 || !files[at].Done() {
			return false
		}
		f.Path = path.Join(v.r.Folder, f.Name)
		if t.Content != "" && f.Path != path.Clean(t.Content) && !under(t.Content, f.Path) {
			f.Path = torrentFile{File: files[at]}.at(t.Content)
		}
	}
	return true
}

// stalled reports whether nothing at all has been saved for too long. A client may do one at a time.
func (v *saver) stalled(ctx context.Context) (bool, error) {
	limit := v.cfg.Releases.StalledAfter
	if limit == 0 || v.now().Sub(v.r.Moved) < limit {
		return false, nil
	}
	all, err := v.store.Savings(ctx)
	return !slices.ContainsFunc(slicesOf(all), func(r store.Saving) bool {
		return r.Active() && r.Stage == store.SaveSaving && v.now().Sub(r.Moved) < limit
	}), err
}

func (v *saver) take(f store.SavingFile) arr.Take {
	take := arr.TakeParsed(f.Path, f.Hash, arr.Parsed{Quality: f.Quality, Languages: f.Languages, Group: f.Group})
	if v.r.Kind == kindFilm {
		take.Movie = v.r.ID
	} else {
		take.Series, take.Season, take.Episodes = v.r.ID, f.Season, f.Episodes
	}
	return take
}

// checking has its app look at the saved files. Nothing has changed there yet.
func (v *saver) checking(ctx context.Context) error {
	// More may have been streamed since.
	was := v.r.Files
	if why, err := v.choose(ctx); err != nil {
		return err
	} else if len(v.r.Files) == 0 {
		return v.giveUp(ctx, why)
	}
	for i, f := range v.r.Files {
		at := slices.IndexFunc(was, func(o store.SavingFile) bool { return o.Hash == f.Hash && o.Name == f.Name && o.Path != "" })
		if at < 0 {
			v.r.Moved = v.now()
			return v.to(ctx, store.SaveSaving)
		}
		v.r.Files[i].Path = was[at].Path
	}
	good, client := 0, v.t.client
	for i := range v.r.Files {
		f := &v.r.Files[i]
		against, err := client.Check(ctx, v.take(*f))
		if err != nil {
			v.log.Warn("could not have a saved copy looked at", "title", v.r.Title, "path", f.Path, "err", err)
			if v.r.Tries++; v.r.Tries < saveTries {
				return v.save(ctx)
			}
			return v.giveUp(ctx, fmt.Sprintf(whyCantOpen, appName(v.r.Kind)))
		}
		if f.Out = len(against) > 0; f.Out {
			v.log.Warn("a saved copy was turned down", "title", v.r.Title, "path", f.Path, "why", strings.Join(against, "; "))
			continue
		}
		good++
	}
	if good == 0 {
		return v.giveUp(ctx, fmt.Sprintf(whyCantOpen, appName(v.r.Kind)))
	}
	return v.to(ctx, store.SaveReady)
}

// moving points its app at the permanent library. The streams stay where they are until its files are there.
func (v *saver) moving(ctx context.Context) error {
	if v.t.managed {
		name := v.keepsIn(v.r.Kind, v.t.Details)
		if err := v.act(ctx, "keep", v.r.Kind, v.t.Title, "you asked to; your copy goes in "+name, func() error {
			return v.move(ctx, v.keep, v.t, v.lib, name, false)
		}); err != nil {
			return err
		}
		letGo(v.keep, v.lib)
	}
	v.r.Moved = v.now()
	return v.to(ctx, store.SaveAdding)
}

// adding has its app take the files, and then get whatever wasn't streamed.
func (v *saver) adding(ctx context.Context) (done bool, err error) {
	for {
		tried := v.r.Command != 0
		if tried {
			if busy, err := v.busy(ctx); err != nil || busy {
				return false, err
			}
			v.r.Command = 0
		}
		left, err := v.notIn(ctx)
		if err != nil {
			return false, err
		}
		if len(left) == 0 {
			break
		}
		if tried && v.r.Tries < saveTries {
			return false, v.save(ctx) // the next pass tries again
		}
		if v.r.Tries++; v.r.Tries > saveTries {
			for i := range v.r.Files {
				v.r.Files[i].Out = !v.r.Files[i].In
			}
			v.log.Warn("its app didn't take all of a saved copy, so it gets another", "title", v.r.Title, "files", len(left))
			if err := v.save(ctx); err != nil {
				return false, err
			}
			break
		}
		if v.r.Command, err = v.t.client.ImportAll(ctx, left); err != nil {
			return false, errors.Join(err, v.save(ctx))
		}
		if err := v.save(ctx); err != nil {
			return false, err
		}
	}
	if err := v.save(ctx); err != nil {
		return false, err
	}
	if v.r.Kind == kindShow {
		return v.rest(ctx)
	}
	if !v.r.Files[0].In {
		return true, v.radarr.GetBest(ctx, v.r.ID)
	}
	return true, v.radarr.Monitor(ctx, v.r.ID)
}

func (v *saver) busy(ctx context.Context) (bool, error) {
	for try := 0; ; try++ {
		busy, err := v.t.client.Busy(ctx, v.r.Command)
		if err != nil || !busy || try == takeWait {
			return busy, err
		}
		if err := v.sleep(ctx, time.Second); err != nil {
			return true, err
		}
	}
}

// notIn notes which of the files its app has now, and returns the others.
func (v *saver) notIn(ctx context.Context) ([]arr.Take, error) {
	now, err := v.copiesOf(ctx, v.r.Kind, v.r.ID)
	if err != nil {
		return nil, err
	}
	var out []arr.Take
	for i := range v.r.Files {
		f := &v.r.Files[i]
		f.In = !slices.ContainsFunc(f.Episodes, func(id int) bool {
			h, ok := now.of(id)
			// A stream that came from this very folder looks the same, but for its ID.
			return !ok || h.file == 0 || h.file == f.Was || h.from.Path != f.Path || !strings.EqualFold(h.from.Hash, f.Hash) || h.size != f.Size
		})
		if !f.In && !f.Out {
			out = append(out, v.take(*f))
		}
	}
	return out, nil
}

// rest has Sonarr go on with a show: it gets what wasn't streamed, and leaves alone what the user deleted.
func (v *saver) rest(ctx context.Context) (done bool, err error) {
	saved := map[int]bool{}
	for _, f := range v.r.Files {
		for _, id := range f.Episodes {
			saved[id] = saved[id] || f.In
		}
	}
	episodes, err := v.sonarr.Episodes(ctx, v.r.ID)
	if err != nil {
		return false, err
	}
	// Until it has noticed that the other streams aren't in the new folder, it only looks for better.
	streamed := func(e arr.Episode) bool { return e.HasFile && !saved[e.ID] && e.Season != 0 }
	if slices.ContainsFunc(episodes, streamed) && v.now().Sub(v.r.Moved) < letGoWithin {
		if err := v.t.Rescan(ctx, v.r.ID); err != nil {
			return false, err
		}
		if episodes, err = v.sonarr.Episodes(ctx, v.r.ID); err != nil || slices.ContainsFunc(episodes, streamed) {
			return false, err
		}
	}
	missing, err := v.monitorBut(ctx, v.r.ID, episodes, v.r.Gone, saved)
	if err != nil {
		return false, err
	}
	if len(missing) == 0 {
		return true, nil
	}
	if err := v.wholeAgain(ctx, v.r.ID, v.r.Has); err != nil {
		v.log.Warn("could not get the rest of a pack", "title", v.r.Title, "err", err)
	}
	if episodes, err = v.sonarr.Episodes(ctx, v.r.ID); err != nil {
		return false, err
	}
	return true, v.searchByApp(ctx, v.r.ID, episodes, missing)
}

// Saving is how keeping the copy that is there goes.
type Saving struct {
	Adding  bool // its app is taking it, so there's no way back
	Known   bool // whether Percent is
	Percent int
	Why     string // why another copy is downloaded instead, or none is
	Stopped bool   // whether none is
}

// savingState returns how saving the copy of a title goes, or nil when there's nothing to say about it.
func (s *Supervisor) savingState(ctx context.Context, kind string, id int) (*Saving, error) {
	all, err := s.store.Savings(ctx)
	r, ok := all[s.key(ctx, kind, id)]
	switch {
	case err != nil || !ok || !r.Active() && r.Why == "":
		return nil, err
	case !r.Active():
		return &Saving{Why: r.Why, Stopped: r.Stopped}, nil
	case r.Stage != store.SaveSaving:
		return &Saving{Adding: r.Stage == store.SaveReady || r.Stage == store.SaveAdding}, nil
	}
	size, left := r.Size, r.Left
	if s.torrents != nil {
		// What was saved can be a pass ago.
		if now, err := s.torrents.All(ctx); err == nil {
			size, left = 0, 0
			for _, t := range r.Torrents {
				info, _ := now.Of(t.Hash)
				size, left = size+info.Size, left+int64(float64(info.Size)*(1-min(info.Progress, 1)))
			}
		}
	}
	return &Saving{Known: size > 0, Percent: int(100 * (size - left) / max(size, 1))}, nil
}
