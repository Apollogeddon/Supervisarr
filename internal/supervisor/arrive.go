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
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// arrival is a file that has arrived, and which of a part's episodes are in it.
type arrival struct {
	take  arr.Take
	units []int
}

// arrive looks at how far a download is, and imports what is there.
func (m *mover) arrive(ctx context.Context, p *store.Part) error {
	q, queued, err := m.queuedAs(ctx, m.grabbed(p))
	if err != nil {
		return err
	}
	if queued && q.Path != "" {
		p.Path = q.Path
	}
	if queued {
		p.Size, p.Left, p.Queued = q.Size, q.Left, q.Queued()
	}
	files, there, err := m.filesOf(ctx, p)
	if err != nil {
		return err
	}
	if !queued && !there {
		// It isn't gone until it has been for a while, as either can be starting.
		if p.Missing.IsZero() {
			p.Missing = m.now()
		} else if m.now().Sub(p.Missing) > missingFor {
			p.Why = "its download is gone from your client"
		}
		return nil
	}
	p.Missing = time.Time{}
	if q.State == "importing" {
		return nil // the app is at it, and may take it by itself
	}
	var got []arrival
	if there {
		got, err = m.fromClient(ctx, p, files, q)
	} else if q.Finished() || q.Status == "completed" {
		got, err = m.fromFolder(ctx, p)
	}
	if err != nil || p.Why != "" {
		return err
	}
	return m.importAll(ctx, p, got)
}

// filesOf returns the files of a part's torrent, and whether the torrent client has it.
func (m *mover) filesOf(ctx context.Context, p *store.Part) ([]qbit.File, bool, error) {
	if m.torrents == nil || p.Release.Protocol == "usenet" {
		return nil, false, nil
	}
	files, err := m.torrents.Files(ctx, p.Hash)
	if errors.Is(err, qbit.ErrNotFound) {
		return nil, false, nil
	}
	return files, err == nil, err
}

// readFiles is what the files of a download are called and what is wrong with them, which doesn't change.
type readFiles struct {
	count int
	named []torrentFile
	fault fault
}

// fromClient returns what has arrived of a torrent, going by the names of its files.
func (m *mover) fromClient(ctx context.Context, p *store.Part, files []qbit.File, q arr.Download) ([]arrival, error) {
	if len(files) == 0 {
		return nil, nil
	}
	d := m.grabbed(p)
	read := m.read[p.Hash]
	if read.count != len(files) {
		named, f, err := m.fault(ctx, d, files)
		if err != nil {
			return nil, err
		}
		read = readFiles{len(files), named, f}
		m.read[p.Hash] = read
	}
	if read.fault.why != "" {
		p.Why = read.fault.why
		return nil, m.noteFake(ctx, d)
	}
	now := map[int]qbit.File{}
	for _, f := range files {
		now[f.Index] = f
	}
	var all []torrentFile
	for _, f := range read.named {
		f.File = now[f.Index]
		if f.video {
			all = append(all, f)
		}
	}
	// Those of a torrent whose files weren't known when it was grabbed.
	if at, err := m.store.LastSearch(ctx, m.checkedKey(ctx, p.Hash)); err != nil {
		return nil, err
	} else if at.IsZero() {
		if err := m.passed(ctx, p.Hash); err != nil {
			return nil, err
		}
		if len(all) > 1 && m.swap.Kind == kindShow {
			if err := m.chooseEpisodes(ctx, m.swap.Title, p.Hash, files, read.named, d.wanted); err != nil {
				return nil, err
			}
		}
	}
	var got []arrival
	size, left := 0.0, 0.0
	var on []int
	unnamed := m.swap.Kind == kindShow && !slices.ContainsFunc(all, func(f torrentFile) bool { return len(f.Episodes) > 0 })
	for i, u := range p.Moving {
		if u.Over() {
			continue
		}
		f, ok := m.fileFor(u, all, len(p.Moving))
		if !ok {
			if !unnamed {
				p.Moving[i].State, p.Moving[i].Why = store.Kept, "it isn't in the new copy"
			}
			continue
		}
		if f.Priority == 0 {
			on = append(on, f.Index)
		}
		size, left = size+float64(f.Size), left+float64(f.Size)*(1-f.Progress)
		if !f.Done() || p.Path == "" {
			continue
		}
		at := f.at(p.Path)
		if j := slices.IndexFunc(got, func(a arrival) bool { return a.take.Path == at }); j >= 0 {
			got[j].units = append(got[j].units, i)
			continue
		}
		if f.Quality.Quality.ID == 0 {
			f.Quality, f.Languages = p.Release.Quality, p.Release.Languages
		}
		f.Group = cmp.Or(f.Group, p.Release.Group)
		got = append(got, arrival{arr.TakeParsed(at, p.Hash, f.Parsed), []int{i}})
	}
	if size > 0 {
		p.Size, p.Left = size, left
	}
	if len(on) > 0 {
		if err := m.torrents.Want(ctx, p.Hash, on, true); err != nil {
			return nil, err
		}
	}
	if unnamed && len(got) == 0 && (q.Finished() || q.Status == "completed") {
		return m.fromFolder(ctx, p) // the app opens them, and may know better
	}
	if p.Path == "" && size > 0 && left == 0 {
		m.trouble(p, "your app doesn't see the download")
	}
	return got, nil
}

// fileFor picks the file of an episode or film from the videos of a torrent.
func (m *mover) fileFor(u store.Moving, videos []torrentFile, units int) (torrentFile, bool) {
	if m.swap.Kind == kindShow {
		i := slices.IndexFunc(videos, func(f torrentFile) bool { return slices.Contains(f.Episodes, u.Episode) })
		if i < 0 && units == 1 && len(videos) == 1 && len(videos[0].Episodes) == 0 {
			i = 0
		}
		if i < 0 {
			return torrentFile{}, false
		}
		return videos[i], true
	}
	if len(videos) == 0 {
		return torrentFile{}, false
	}
	return slices.MaxFunc(videos, func(a, b torrentFile) int {
		is := func(f torrentFile) int {
			if f.Movie == m.swap.ID {
				return 1
			}
			return 0
		}
		return cmp.Or(cmp.Compare(is(a), is(b)), cmp.Compare(a.Size, b.Size))
	}), true
}

// fromFolder returns what the app finds in a finished download.
func (m *mover) fromFolder(ctx context.Context, p *store.Part) ([]arrival, error) {
	if p.Path == "" {
		m.trouble(p, "your app doesn't see the download")
		return nil, nil
	}
	var files []arr.PackFile
	var err error
	if m.swap.Kind == kindFilm {
		files, err = m.radarr.FilesIn(ctx, p.Path)
	} else {
		files, err = m.sonarr.FilesIn(ctx, m.swap.ID, p.Path)
	}
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(f arr.PackFile) bool { return sampleName.MatchString(path.Base(f.Path)) })
	if len(files) == 0 {
		m.trouble(p, "your app finds no video in the download")
		return nil, nil
	}
	slices.SortStableFunc(files, func(a, b arr.PackFile) int { return cmp.Compare(b.Size, a.Size) })
	var got []arrival
	for i, u := range p.Moving {
		if u.Over() {
			continue
		}
		j := slices.IndexFunc(files, func(f arr.PackFile) bool {
			return m.swap.Kind == kindFilm && f.Movie == m.swap.ID || u.Episode != 0 && slices.Contains(f.Episodes, u.Episode)
		})
		if j < 0 && len(p.Moving) == 1 && (m.swap.Kind == kindFilm && files[0].Movie == 0 || len(files) == 1 && len(files[0].Episodes) == 0) {
			j = 0
		}
		if j < 0 {
			p.Moving[i].State, p.Moving[i].Why = store.Kept, "it isn't in the new copy"
			continue
		}
		if k := slices.IndexFunc(got, func(a arrival) bool { return a.take.Path == files[j].Path }); k >= 0 {
			got[k].units = append(got[k].units, i)
			continue
		}
		got = append(got, arrival{arr.TakeFile(files[j], p.Hash), []int{i}})
	}
	return got, nil
}

// trouble gives up on a copy that has arrived once something has been in the way of it for too long.
func (m *mover) trouble(p *store.Part, why string) {
	if p.Trouble.IsZero() {
		p.Trouble = m.now()
	} else if m.now().Sub(p.Trouble) > troubleFor {
		p.Why = why
	}
}

// passing is how the reasons of an app start that can go away.
var passing = []string{"Not enough free space", "Locked file", "Unable to determine if file is a sample", "Unable to check free disk space"}

// importAll imports what has arrived, one file at a time. Something wrong with the disk would otherwise
// cost every old copy at once.
func (m *mover) importAll(ctx context.Context, p *store.Part, got []arrival) error {
	for _, a := range got {
		if a.units = slices.DeleteFunc(a.units, func(i int) bool { return p.Moving[i].Over() }); len(a.units) == 0 {
			continue // since an earlier one
		}
		a.take.Movie, a.take.Series = m.swap.ID, 0
		if m.swap.Kind == kindShow {
			a.take.Movie, a.take.Series = 0, m.swap.ID
			for _, i := range a.units {
				a.take.Season = p.Moving[i].Season
				a.take.Episodes = append(a.take.Episodes, p.Moving[i].Episode)
			}
		}
		if ok, err := m.checked(ctx, p, a); err != nil {
			return err
		} else if !ok {
			if p.Why != "" {
				return nil
			}
			continue
		}
		// The others may have taken a while, and so did the check.
		if err := m.lookAgain(ctx, p, &a); err != nil {
			return err
		}
		if len(a.units) == 0 || !m.ready(p, a.units) {
			continue
		}
		if err := m.save(ctx); err != nil || m.swap.Stopped {
			return err
		}
		if ok, err := m.replace(ctx, p, a); err != nil || !ok {
			return err
		}
	}
	return nil
}

// lookAgain sees whether anybody changed the old copies meanwhile, and leaves out what is over then. A copy
// that the user deleted must not come back, nor must a better one go.
func (m *mover) lookAgain(ctx context.Context, p *store.Part, a *arrival) error {
	o, err := m.copiesOf(ctx, m.swap.Kind, m.swap.ID)
	if err != nil {
		return err
	}
	old := map[int]bool{}
	for _, i := range a.units {
		old[p.Moving[i].File] = true
	}
	type looked struct {
		p *store.Part
		u *store.Moving
	}
	var all []looked
	for i := range m.swap.Parts {
		other := &m.swap.Parts[i]
		for j := range other.Moving {
			u := &other.Moving[j]
			if (other == p || u.File != 0 && old[u.File]) && (u.State == store.Waiting || u.State == store.Checked) {
				all = append(all, looked{other, u})
			}
		}
	}
	if o, err = m.onceKnown(ctx, o, func(o copies) bool {
		return slices.ContainsFunc(all, func(l looked) bool { return replacedOtherwise(l.p, *l.u, o) })
	}); err != nil {
		return err
	}
	for _, l := range all {
		if err := m.look(ctx, l.p, l.u, o); err != nil {
			return err
		}
	}
	a.units = slices.DeleteFunc(a.units, func(i int) bool { return p.Moving[i].Over() })
	a.take.Episodes = nil
	for _, i := range a.units {
		u := &p.Moving[i]
		if u.File != 0 && slices.ContainsFunc(o.have, func(h held) bool { return h.file == u.File && !m.has(h.ID) }) {
			u.State, u.Why = store.Kept, "its file also has an episode that isn't part of the swap"
		}
		if m.swap.Kind == kindShow {
			a.take.Episodes = append(a.take.Episodes, u.Episode)
		}
		u.Last = o.past.Took(u.Episode, p.Hash)
	}
	if slices.ContainsFunc(a.units, func(i int) bool { return p.Moving[i].Over() }) {
		a.units = nil
	}
	return nil
}

// has reports whether an episode is part of the swap.
func (m *mover) has(episode int) bool {
	return slices.ContainsFunc(m.swap.Parts, func(p store.Part) bool {
		return slices.ContainsFunc(p.Moving, func(u store.Moving) bool { return u.Episode == episode })
	})
}

// checked reports whether the app would take a file, but for what it thinks of the old one. It has to
// open it for that, so a file that can't be read costs nothing.
func (m *mover) checked(ctx context.Context, p *store.Part, a arrival) (bool, error) {
	for _, i := range a.units {
		if u := p.Moving[i]; m.now().Sub(u.At) < tryAgain {
			return false, nil
		}
	}
	against, err := m.app().Check(ctx, a.take)
	var status *arr.StatusError
	if errors.As(err, &status) {
		m.trouble(p, "your app can't read the new copy")
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(against) > 0 {
		if slices.ContainsFunc(passing, func(start string) bool { return strings.HasPrefix(against[0], start) }) {
			m.trouble(p, "your app wouldn't take the new copy: "+against[0])
			return false, nil
		}
		for _, i := range a.units {
			p.Moving[i].State, p.Moving[i].Why = store.Kept, "your app wouldn't take the new copy: "+against[0]
		}
		return false, nil
	}
	p.Trouble = time.Time{}
	for _, i := range a.units {
		p.Moving[i].State = store.Checked
	}
	return true, nil
}

// ready reports whether every episode of the old files that would go has a new copy at hand. An app
// deletes the file of two episodes when it gets either.
func (m *mover) ready(p *store.Part, units []int) bool {
	for _, i := range units {
		u := &p.Moving[i]
		if m.shared(u, store.Kept, store.Gone) {
			for _, j := range units {
				p.Moving[j].State, p.Moving[j].Why = store.Kept, "the other episode in the same file didn't work"
			}
			return false
		}
		if m.shared(u, store.Waiting) {
			return false
		}
	}
	return true
}

// replace has the app put a new file in the place of the old one, and reports whether that worked.
func (m *mover) replace(ctx context.Context, p *store.Part, a arrival) (bool, error) {
	var units []store.Moving
	for _, i := range a.units {
		units = append(units, p.Moving[i])
		for _, other := range m.swap.Parts {
			for _, u := range other.Moving {
				if u.File != 0 && u.File == p.Moving[i].File {
					units = append(units, u)
				}
			}
		}
	}
	// The old file goes as part of it, which isn't the user's doing.
	if err := m.wantAgain(ctx, units); err != nil {
		return false, err
	}
	set := func(state string, command int) {
		for _, i := range a.units {
			p.Moving[i].State, p.Moving[i].Command, p.Moving[i].At = state, command, m.now()
		}
	}
	set(store.Importing, 0)
	if err := m.save(ctx); err != nil {
		return false, err
	}
	command, err := m.app().Replace(context.WithoutCancel(ctx), a.take)
	if err != nil {
		var status *arr.StatusError
		if errors.As(err, &status) {
			set(store.Waiting, 0) // it said no, so nothing has started
			for _, i := range a.units {
				m.failed(&p.Moving[i])
			}
			return false, nil
		}
		return false, err // it may have started
	}
	set(store.Importing, command)
	if err := m.save(ctx); err != nil {
		return false, err
	}
	if err := m.waitFor(ctx, command); err != nil {
		return false, err
	}
	worked := true
	for _, i := range a.units {
		if err := m.outcome(ctx, p, &p.Moving[i]); err != nil {
			return false, err
		}
		worked = worked && p.Moving[i].State == store.Moved
	}
	return worked, m.save(ctx)
}

// waitFor gives a command some time to end, so that a whole season doesn't take a step for each episode.
func (m *mover) waitFor(ctx context.Context, command int) error {
	for range importWait {
		busy, err := m.app().Busy(ctx, command)
		if err != nil || !busy {
			return err
		}
		if err := m.sleep(ctx, time.Second); err != nil {
			return err
		}
	}
	return nil
}

func (m *mover) failed(u *store.Moving) {
	if u.Tries++; u.Tries >= importTries {
		u.State, u.Why = store.Kept, "your app couldn't put the new copy in its place"
	}
}

// outcome sees how an import went, or putting the old copy back.
func (m *mover) outcome(ctx context.Context, p *store.Part, u *store.Moving) error {
	if u.Command != 0 {
		if busy, err := m.app().Busy(ctx, u.Command); err != nil || busy {
			return err
		}
	}
	file, past, err := m.fileAndPast(ctx, m.swap.Kind, m.swap.ID, u.Episode)
	if err != nil {
		return err
	}
	// Whichever the app was told to take, it had it.
	told := p.Hash
	if u.State == store.Restoring {
		told = u.Hash
	}
	if took := past.Took(u.Episode, told); took.After(u.Last) {
		// From here on, only the user deletes it.
		if err := m.store.WantAgain(ctx, m.searchKey(ctx, *u), took); err != nil {
			return err
		}
		if file == 0 {
			u.State, u.Why, u.Took = store.Gone, "you deleted it", true
			m.leave(u.Hash)
			return nil
		}
	}
	switch {
	case u.State == store.Importing && file != 0 && file != u.File:
		return m.moved(ctx, u)
	case u.State == store.Importing && file != 0 && past.Took(u.Episode, p.Hash).After(u.Last):
		return m.moved(ctx, u)
	case u.State == store.Restoring && file != 0:
		u.State, u.Why = store.Kept, "your app couldn't put the new copy in its place"
		return nil
	case u.Command == 0 && m.now().Sub(u.At) < tryAgain:
		return nil // nobody knows whether it started
	case file != 0 || m.swap.Left:
		u.State = store.Waiting
		m.failed(u)
		return nil
	case u.State == store.Restoring && u.Tries >= importTries || u.File == 0 && u.Path == "":
		return m.lost(ctx, u, neither)
	}
	p.Why = "your app couldn't put the new copy in its place" // nor would it the rest, at the cost of the old ones
	if u.State == store.Importing {
		// Or that it once took the old one looks like it was put back, if this goes wrong before it's asked to.
		u.Last = past.Took(u.Episode, u.Hash)
	}
	return m.putBack(ctx, u)
}

// putBack has the app import the old copy again, from the download that it came from. This is for when
// it deleted the old file and then couldn't write the new one, as on a full disk.
func (m *mover) putBack(ctx context.Context, u *store.Moving) error {
	if u.State != store.Restoring {
		u.State, u.Tries = store.Restoring, 0
		m.log.Warn("the new copy could not be put in place after the old one went, so the old one is put back", "title", m.name(*u))
	}
	u.Tries++
	u.Command, u.At = 0, m.now()
	if u.Path == "" {
		return m.lost(ctx, u, neither)
	}
	take := arr.TakeParsed(u.Path, u.Hash, arr.Parsed{Quality: u.Quality, Languages: u.Languages})
	take.Movie = m.swap.ID
	if m.swap.Kind == kindShow {
		take.Movie, take.Series, take.Season, take.Episodes = 0, m.swap.ID, u.Season, []int{u.Episode}
	}
	if _, err := m.app().Check(ctx, take); err != nil {
		var status *arr.StatusError
		if errors.As(err, &status) && u.Tries >= importTries {
			return m.lost(ctx, u, neither)
		}
		return err
	}
	_, past, err := m.fileAndPast(ctx, m.swap.Kind, m.swap.ID, u.Episode)
	if err != nil {
		return err
	}
	u.Last = past.Took(u.Episode, u.Hash)
	if err := m.save(ctx); err != nil {
		return err
	}
	command, err := m.app().Replace(context.WithoutCancel(ctx), take)
	u.Command = command
	return err
}

const neither = "neither copy could be put in place"

// lost has a title that ended up with neither copy looked for again.
func (m *mover) lost(ctx context.Context, u *store.Moving, why string) error {
	u.State, u.Why = store.Lost, why
	key, at := m.searchKey(ctx, *u), m.now().Add(afterSwap)
	if err := errors.Join(m.store.WantAgain(ctx, key, at), m.store.ForgetSearches(ctx, key)); err != nil {
		return err
	}
	switch {
	case m.swap.Theirs:
		return m.findAgainByApp(ctx, []store.Moving{*u})
	case m.swap.Kind == kindFilm:
		return nil
	}
	return m.store.Ask(ctx, m.swapKey(ctx, kindShow, m.swap.ID), u.Episode, at)
}
