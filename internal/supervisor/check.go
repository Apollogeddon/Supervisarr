package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// With a torrent client configured, the files of what supervisarr grabbed are looked at before Radarr
// or Sonarr imports any, and a download with the wrong ones is turned down.

// maxDoubts is how many downloads in a row may be turned down for lacking the right video. After that it's more
// likely that the client or the app misreports, until one is fine again.
const maxDoubts = 3

// noTorrent is a hash that no torrent has.
const noTorrent = "0000000000000000000000000000000000000000"

var (
	// errTurnedDown means that a release was grabbed and then turned down for its files.
	errTurnedDown = errors.New("turned down for its files")
	errNoAnswer   = errors.New("no answer from the torrent client")
)

var (
	// programs is what runs when it's opened. Not .url, which many a good release has to say where it's from.
	programs = []string{
		".exe", ".scr", ".lnk", ".bat", ".cmd", ".msi", ".msp", ".ps1", ".vbs", ".vbe", ".js", ".jse", ".wsf", ".wsh",
		".jar", ".hta", ".pif", ".cpl", ".scf", ".reg", ".apk", ".dmg", ".pkg",
	}
	// comProgram is a program too. With more in its name it's an address, as many a release has.
	comProgram = regexp.MustCompile(`(?i)^[^\s.]+\.com$`)
	// otherVideos are those that supervisarr doesn't choose from, but that the apps can take.
	otherVideos = []string{".vob", ".iso", ".img", ".divx", ".xvid", ".ogm", ".ogv", ".flv", ".asf", ".rm", ".rmvb", ".3gp", ".m2v", ".mk3d", ".wtv", ".strm"}
)

// fault is what is wrong with the files of a download.
type fault struct {
	why string // empty when nothing is
	// plain is for what can't be a misunderstanding.
	plain bool
}

func extension(name string) string {
	return strings.ToLower(path.Ext(strings.TrimRight(name, " .")))
}

// findFault looks for what is wrong with files, going by their names. others says how the videos, of
// which there are so many, are clearly not what is wanted, or nothing.
func findFault(release string, files []qbit.File, others func(videos int) (string, error)) (fault, error) {
	videoCount := 0
	for _, f := range files {
		ext := extension(f.Name)
		if slices.Contains(programs, ext) || f.Size > 0 && comProgram.MatchString(path.Base(f.Name)) {
			return fault{"it has a program in it, " + path.Base(f.Name), true}, nil
		}
		// The title itself can have the word.
		sample := sampleName.MatchString(f.Name) && !sampleName.MatchString(release)
		if !sample && (slices.Contains(videos, ext) || slices.Contains(otherVideos, ext)) {
			videoCount++
		}
	}
	if videoCount == 0 {
		return fault{why: "there is no video in it"}, nil
	}
	why, err := others(videoCount)
	return fault{why: why}, err
}

// episodesFault checks a download of a show, for the episodes that it was grabbed for.
func (s *Supervisor) episodesFault(ctx context.Context, series int, title, release string, files []qbit.File, wanted map[int]bool) (named []torrentFile, f fault, err error) {
	f, err = findFault(release, files, func(videos int) (string, error) {
		if named, err = s.episodeFiles(ctx, series, title, files); err != nil || len(wanted) == 0 {
			return "", err
		}
		first := ""
		for _, n := range named {
			if !n.video {
				continue
			}
			first = cmp.Or(first, path.Base(n.Name))
			// A name that can't be read proves nothing, nor does a number without its season, which the
			// app takes for one of the first.
			if !n.season || n.Series != series || len(n.Episodes) == 0 || n.hasAny(wanted) {
				return "", nil
			}
			videos--
		}
		if videos > 0 {
			return "", nil
		}
		return "going by their names, its files are other episodes, such as " + first, nil
	})
	return named, f, err
}

// filmFault checks a download of a movie.
func (s *Supervisor) filmFault(ctx context.Context, movie int, release string, files []qbit.File) (named []torrentFile, f fault, err error) {
	f, err = findFault(release, files, func(videos int) (string, error) {
		if named, err = readNames(files, func(name string) (arr.Parsed, error) { return s.radarr.Parse(ctx, name) }); err != nil {
			return "", err
		}
		var m arr.Movie
		for _, n := range named {
			switch {
			case !n.video:
				continue
			case n.Movie == movie || n.Movie == 0 && (n.Year == 0 || len(n.Titles) == 0):
				return "", nil
			case n.Movie == 0:
				if m.ID == 0 {
					if m, err = s.movie(ctx, movie); err != nil {
						return "", err
					}
				}
				if !anotherFilm(n.Parsed, m) {
					return "", nil
				}
			}
			videos--
		}
		if videos > 0 {
			return "", nil
		}
		return "going by its name, it's another film", nil
	})
	return named, f, err
}

func (s *Supervisor) movie(ctx context.Context, id int) (arr.Movie, error) {
	m, err := s.radarr.Movie(ctx, id)
	var status *arr.StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return arr.Movie{}, ErrUnknownTitle
	}
	return m, err
}

// anotherFilm reports whether a name that Radarr can't place is clearly not of a movie: neither its
// title nor its year is. A film in translation has another title, and one with a number in its title
// can seem to be from another year.
func anotherFilm(p arr.Parsed, m arr.Movie) bool {
	if m.Year == 0 || p.Year >= m.Year-1 && p.Year <= m.Year+1 {
		return false
	}
	is := plain(m.Title)
	return !slices.ContainsFunc(p.Titles, func(t string) bool {
		t = plain(t)
		return t == "" || strings.HasPrefix(is, t) || strings.HasPrefix(t, is)
	})
}

func (s *Supervisor) checkedKey(ctx context.Context, hash string) string {
	return s.key(ctx, "checked", 0) + "/" + strings.ToLower(hash)
}

func (s *Supervisor) doubtKey(ctx context.Context, n int) string { return s.key(ctx, "doubt", n) }

// passed notes that the files of a download are fine, so that they aren't looked at again.
func (s *Supervisor) passed(ctx context.Context, hash string) error {
	var doubts []string
	for n := range maxDoubts {
		doubts = append(doubts, s.doubtKey(ctx, n))
	}
	return errors.Join(s.store.SetSearched(ctx, s.checkedKey(ctx, hash), s.now()), s.store.ForgetSearches(ctx, doubts...))
}

// believed reports whether to act on a fault. A client that has the wrong idea of its torrents would
// otherwise cost every download, and every good release with them.
func (s *Supervisor) believed(ctx context.Context, f fault) (bool, error) {
	files, err := s.torrents.Files(ctx, noTorrent)
	if err != nil && !errors.Is(err, qbit.ErrNotFound) {
		return false, err
	}
	if len(files) > 0 {
		s.warnOnce("not turning any download down: the torrent client says it has the files of a torrent that doesn't exist")
		return false, nil
	}
	if f.plain {
		return true, nil
	}
	for n := range maxDoubts {
		at, err := s.store.LastSearch(ctx, s.doubtKey(ctx, n))
		if err != nil {
			return false, err
		}
		if at.IsZero() {
			return true, nil
		}
	}
	s.warnOnce("not turning down more downloads for having no video or the wrong one, as every one lately did; is the torrent client all right?")
	return false, nil
}

// doubt counts a download that was turned down for something that could be a misunderstanding.
func (s *Supervisor) doubt(ctx context.Context, f fault) error {
	if f.plain || s.dry(ctx) {
		return nil
	}
	for n := range maxDoubts {
		at, err := s.store.LastSearch(ctx, s.doubtKey(ctx, n))
		if err != nil {
			return err
		}
		if at.IsZero() {
			return s.store.SetSearched(ctx, s.doubtKey(ctx, n), s.now())
		}
	}
	return nil
}

// settle looks at the files of a release that was just grabbed, and chooses those that are wanted.
// Radarr and Sonarr look at a new download after a few seconds, so this can't wait for the next pass.
// It returns errTurnedDown when another release is to be grabbed instead.
func (s *Supervisor) settle(ctx context.Context, t store.Target, r arr.Release, had func(hash string) bool) error {
	if s.torrents == nil || r.Protocol == "usenet" {
		return nil
	}
	err := s.settleFiles(ctx, t, r, had)
	if err != nil && !errors.Is(err, errTurnedDown) {
		// The next pass has another go.
		s.log.Warn("could not check or choose the files of a download yet", "title", t.Title, "err", err)
		return nil
	}
	return err
}

func (s *Supervisor) settleFiles(ctx context.Context, t store.Target, r arr.Release, had func(hash string) bool) error {
	hash := r.Hash
	if hash == "" {
		var err error
		if t.Kind == kindFilm {
			hash, err = s.radarr.GrabbedAs(ctx, t.ID, r.Title)
		} else {
			hash, err = s.sonarr.GrabbedAs(ctx, t.ID, r.Title)
		}
		if err != nil || hash == "" {
			return err
		}
		if err := s.noteTorrent(ctx, hash, had(hash)); err != nil {
			return err
		}
	}
	// First, as until then all of it is downloaded.
	s.streamGrabbed(ctx, t.Kind, t.ID, hash, tellTries)
	files, err := s.newFiles(ctx, hash)
	if err != nil || len(files) == 0 {
		return err
	}
	wanted := wantedFrom(r)
	d := grabbed{kind: t.Kind, id: t.ID, title: t.Title, hash: hash, name: r.Title, wanted: wanted}
	named, f, err := s.fault(ctx, d, files)
	if err != nil {
		return err
	}
	if f.why != "" {
		if used, err := s.inUse(ctx, hash); err != nil {
			return err
		} else if used {
			s.log.Info("a release is a download in use that lacks what it was grabbed for", "title", t.Title, "release", r.Title, "why", f.why)
			if err := s.noteLacks(ctx, d); err != nil {
				return err
			}
			// The next pass clears it if it isn't in the queue yet.
			_, err := s.waitQueued(ctx, d)
			if err == nil {
				err = s.clearUnused(ctx, d)
			}
			if err != nil {
				s.log.Warn("could not have a download in use left alone", "title", t.Title, "err", err)
			}
			return errTurnedDown
		}
		ok, err := s.believed(ctx, f)
		if err != nil || !ok {
			return err
		}
		// Nothing of it is to be imported while the app gets round to it.
		if err := s.only(ctx, hash, files, nil); err != nil {
			return err
		}
		if ok, err := s.waitQueued(ctx, d); err != nil || !ok {
			return err
		}
		// The next pass has another look at one that wasn't dropped.
		if dropped, err := s.turnDown(ctx, d, f, false); err != nil || !dropped {
			return err
		}
		return errTurnedDown
	}
	if err := s.passed(ctx, hash); err != nil {
		return err
	}
	switch {
	case r.Films:
		chosen := slices.DeleteFunc(named, func(f torrentFile) bool { return f.Movie != t.ID })
		if len(chosen) > 0 {
			return s.only(ctx, hash, files, chosen)
		}
	case r.Wanted != nil:
		return s.chooseEpisodes(ctx, t.Title, hash, files, named, wanted)
	}
	return nil
}

// grabbed is a download on its way, and what it was grabbed for.
type grabbed struct {
	kind   string
	id     int
	title  string
	hash   string
	name   string
	wanted map[int]bool // the episodes, if known
	holds  []int        // the episodes that Sonarr expects from it, if it's in the queue
	about  arr.Details  // when it isn't known yet whether the title is live
}

func (s *Supervisor) fault(ctx context.Context, d grabbed, files []qbit.File) ([]torrentFile, fault, error) {
	if d.kind == kindFilm {
		return s.filmFault(ctx, d.id, d.name, files)
	}
	return s.episodesFault(ctx, d.id, d.title, d.name, files, d.wanted)
}

// queuedAs returns a download as its app has it in the queue. For a show that is by one of its episodes.
func (s *Supervisor) queuedAs(ctx context.Context, d grabbed) (q arr.Download, ok bool, err error) {
	if d.kind == kindFilm {
		return s.radarr.Downloading(ctx, d.hash)
	}
	q, episodes, err := s.sonarr.Downloading(ctx, d.hash)
	return q, len(episodes) > 0 && q.Series == d.id, err
}

// waitQueued waits for an app to have a new download in its queue, which is where it can drop it.
func (s *Supervisor) waitQueued(ctx context.Context, d grabbed) (bool, error) {
	for try := 1; ; try++ {
		_, ok, err := s.queuedAs(ctx, d)
		if ok || err != nil || try == fileTries {
			return ok, err
		}
		if err := s.sleep(ctx, time.Second); err != nil {
			return false, err
		}
	}
}

// turnDown drops a download for its files, and has another found. search is whether that is a matter
// of searching again, rather than of taking the next release from a search that is going on. It reports
// whether the download was really dropped.
func (s *Supervisor) turnDown(ctx context.Context, d grabbed, f fault, search bool) (dropped bool, err error) {
	it, ok, err := s.queuedItem(ctx, d)
	if err != nil || !ok {
		return false, err
	}
	names, err := s.releaseNames(ctx, it)
	if err != nil {
		return false, err
	}
	if !slices.Contains(names, d.name) {
		names = append(names, d.name)
	}
	if err := s.act(ctx, "turn down", it.kind, it.title, fmt.Sprintf("%s: %s", f.why, d.name), func() error { return s.discard(ctx, it, names) }); err != nil || s.dry(ctx) {
		return false, err
	}
	if err := s.noteFake(ctx, d); err != nil {
		return true, err
	}
	if err := s.doubt(ctx, f); err != nil || !search {
		return true, err
	}
	// The first time it's searched for at once. After that it waits as it does after a failed grab.
	key := s.key(ctx, "turned down/"+d.kind, d.id)
	last, err := s.store.LastSearch(ctx, key)
	if err != nil {
		return true, err
	}
	if s.now().Sub(last) < retryAfter {
		for _, k := range it.keys {
			s.retrySoon(ctx, k, it.at.Aired)
		}
	} else if err := s.store.ForgetSearches(ctx, it.keys...); err != nil {
		return true, err
	}
	return true, s.store.SetSearched(ctx, key, s.now())
}

// fakeKey is where the releases are kept whose files turned out to be wrong.
func (s *Supervisor) fakeKey(ctx context.Context, kind string, id int) string {
	return s.key(ctx, "fake/"+kind, id)
}

func (s *Supervisor) noteFake(ctx context.Context, d grabbed) error {
	return s.store.SwapOut(ctx, s.fakeKey(ctx, d.kind, d.id), d.name, s.now())
}

// queuedItem is a download that is to be dropped, with everything that must be found again for it. Its
// app may list episodes for it that have a file from elsewhere, or that the user deleted.
func (s *Supervisor) queuedItem(ctx context.Context, d grabbed) (item, bool, error) {
	q, ok, err := s.queuedAs(ctx, d)
	it := item{kind: d.kind, id: d.id, title: d.title, download: &q}
	if err != nil || !ok || d.kind == kindFilm {
		it.keys = []string{s.key(ctx, d.kind, d.id)}
		return it, ok, err
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return it, false, err
	}
	episodes, err := s.sonarr.Episodes(ctx, d.id)
	if err != nil {
		return it, false, err
	}
	had, err := s.had(ctx, d.id)
	if err != nil {
		return it, false, err
	}
	asks, err := s.store.Asks(ctx, s.key(ctx, kindShow, d.id))
	if err != nil {
		return it, false, err
	}
	for _, e := range episodes {
		if e.HasFile || had[e.ID] || !strings.EqualFold(queued[e.ID].Hash, d.hash) {
			continue
		}
		if it.keys = append(it.keys, s.key(ctx, "episode", e.ID)); len(it.keys) == 1 {
			it.at, it.title = e, episodeName(d.title, e)
		} else {
			it.title = d.title
		}
		if _, ok := asks[e.ID]; ok {
			it.asked = append(it.asked, e.ID)
		}
	}
	return it, true, nil
}

// checkQueued looks at the files of the downloads whose files weren't known when they were grabbed.
func (s *Supervisor) checkQueued(ctx context.Context, lib *library) error {
	if s.torrents == nil {
		return nil
	}
	films, err := s.queuedFilms(ctx, lib)
	if err != nil {
		return err
	}
	shows, err := s.queuedShows(ctx, lib)
	if err != nil {
		return err
	}
	swapping, err := s.inSwap(ctx)
	if err != nil {
		return err
	}
	for _, d := range append(films, shows...) {
		if swapping[strings.ToLower(d.hash)] {
			continue
		}
		err := s.checkOne(s.forTitle(ctx, d.kind, d.about), d)
		if errors.Is(err, errNoAnswer) {
			return err // nor would it for the rest
		}
		if err != nil {
			s.log.Warn("could not check the files of a download", "title", d.title, "err", err)
		}
	}
	return ctx.Err()
}

func (s *Supervisor) queuedFilms(ctx context.Context, lib *library) ([]grabbed, error) {
	if s.radarr == nil {
		return nil, nil
	}
	queued, err := s.radarr.QueuedMovies(ctx)
	if err != nil {
		return nil, err
	}
	var out []grabbed
	for _, m := range lib.movies {
		if !managed(m.Tags, lib.forMovies.Tag) {
			continue
		}
		if d, ok := queued[m.ID]; ok && d.Hash != "" && d.State != "importing" {
			out = append(out, grabbed{kind: kindFilm, id: m.ID, title: m.Title, hash: d.Hash, about: m.Details})
		}
		if m.HasFile {
			continue
		}
		// Radarr can't tell which film a collection is for, and one with a path is being taken from.
		packs, err := s.store.Packs(ctx, s.key(s.forTitle(ctx, kindFilm, m.Details), kindFilm, m.ID))
		if err != nil {
			return nil, err
		}
		for _, p := range packs {
			if p.Path == "" && !strings.EqualFold(p.Hash, queued[m.ID].Hash) {
				out = append(out, grabbed{kind: kindFilm, id: m.ID, title: m.Title, hash: p.Hash, about: m.Details})
			}
		}
	}
	return out, nil
}

func (s *Supervisor) queuedShows(ctx context.Context, lib *library) ([]grabbed, error) {
	if s.sonarr == nil {
		return nil, nil
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return nil, err
	}
	var out []grabbed
	for _, sh := range lib.series {
		if !managed(sh.Tags, lib.forTV.Tag) {
			continue
		}
		seen := map[string]bool{"": true}
		for _, d := range queued {
			if d.Series == sh.ID && !seen[d.Hash] && d.State != "importing" {
				seen[d.Hash] = true
				one := grabbed{kind: kindShow, id: sh.ID, title: sh.Title, hash: d.Hash, about: sh.Details}
				for id, other := range queued {
					if other.Hash == d.Hash && other.Series == sh.ID {
						one.holds = append(one.holds, id)
					}
				}
				out = append(out, one)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b grabbed) int { return strings.Compare(a.hash, b.hash) })
	return out, nil
}

func (s *Supervisor) checkOne(ctx context.Context, d grabbed) error {
	if err := s.clearLacking(ctx, d); err != nil {
		return err
	}
	if at, err := s.store.LastSearch(ctx, s.checkedKey(ctx, d.hash)); err != nil || !at.IsZero() {
		return err
	}
	files, err := s.torrents.Files(ctx, d.hash)
	if errors.Is(err, qbit.ErrNotFound) {
		return nil // not a torrent, or not in this client
	}
	if err != nil {
		return errors.Join(errNoAnswer, err)
	}
	if len(files) == 0 {
		return nil
	}
	if d.name, err = s.grabbedBySupervisarr(ctx, d); err != nil || d.name == "" {
		return err
	}
	used, err := s.inUse(ctx, d.hash)
	if err == nil && d.kind == kindShow {
		var grabs []arr.Grab
		grabs, err = s.sonarr.Grabs(ctx, d.id, s.now().Add(-keepDecisions))
		d.wanted = map[int]bool{}
		for _, g := range grabs {
			if strings.EqualFold(g.Hash, d.hash) {
				d.wanted[g.Episode] = true
			}
		}
	}
	if err != nil {
		return err
	}
	if used {
		return s.store.SetSearched(ctx, s.checkedKey(ctx, d.hash), s.now())
	}
	_, f, err := s.fault(ctx, d, files)
	if err != nil {
		return err
	}
	if f.why == "" {
		return s.passed(ctx, d.hash)
	}
	if ok, err := s.believed(ctx, f); err != nil || !ok {
		return err
	}
	_, err = s.turnDown(ctx, d, f, true)
	return err
}

// grabbedBySupervisarr returns the name of the release that supervisarr grabbed a download as, or "" when
// somebody else did. The torrent itself often has another name.
func (s *Supervisor) grabbedBySupervisarr(ctx context.Context, d grabbed) (string, error) {
	ours, err := s.store.GrabbedReleases(ctx, d.kind, d.id)
	unheard, err2 := s.store.SwappedOut(ctx, s.unheardKey(ctx, d.kind, d.id))
	if err, ours = errors.Join(err, err2), append(ours, unheard...); err != nil || len(ours) == 0 {
		return "", err
	}
	var names []string
	if d.kind == kindFilm {
		names, err = s.radarr.ReleaseNames(ctx, d.id, d.hash)
	} else {
		names, err = s.sonarr.ReleaseNames(ctx, d.id, 0, d.hash)
	}
	for _, n := range names {
		if slices.ContainsFunc(ours, func(o string) bool { return plain(o) == plain(n) }) {
			return n, err
		}
	}
	return "", err
}
