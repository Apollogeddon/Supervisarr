package supervisor

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// What the user can do about a download that Radarr or Sonarr can't import, or that takes too long: say
// which file is what, have another copy, or be rid of it. It's for every title, and not only for those that
// supervisarr manages.

const (
	// followEvery is how often an import is looked at, and followFor for how long.
	followEvery = 2 * time.Second
	followFor   = 30 * time.Minute
)

var (
	// ErrNoDownload means that a download isn't in the queue any more.
	ErrNoDownload = errors.New("the download isn't there any more")
	// ErrNoFiles means that no file was picked to import.
	ErrNoFiles = errors.New("no file was picked")
	// ErrTwice means that two files were picked for one episode.
	ErrTwice = errors.New("two files were picked for the same episode")
	// ErrFixing means that the files of a download are being imported already.
	ErrFixing = errors.New("it's being imported already")
)

// fixing is how it goes with a download that the user did something about. s.mu guards it.
type fixing struct {
	working bool
	failed  string    // why its files weren't imported
	over    time.Time // when it was dealt with. An older look at the queue may still have it
}

// Waiting is a download in the queue of an app.
type Waiting struct {
	Kind, Hash, Name string
	Refused          bool     // it's finished, and can't be imported
	Reasons          []string // why
	Working          bool     // its files are being imported, as the user said
	Failed           string   // why that didn't work
	Known            bool     // whether Percent is
	Percent          int
	Queued           bool          // the download client has it wait
	Episodes         []arr.Episode // that it was grabbed for
}

// Fix is a download, and what can be done about it.
type Fix struct {
	Waiting
	ID         int // of its title, or 0 when nobody knows
	Title      string
	Chosen     bool // the user said which title it is, as the app can't tell
	DryRun     bool
	CanReplace bool // whether another copy can be looked for
	Looking    bool // that goes on by itself
	Files      []FixFile
	FilesErr   error
	Choices    []arr.Episode // what a file can be, by season and number
	Titles     []Page        // to pick from when it isn't known what this is of
}

// FixFile is a video in a download.
type FixFile struct {
	ID, Name string
	Size     int64
	For      []int // the episodes it most likely has, or for a film a 0. Empty means none
	Found    []arr.Episode
	Against  []string
	path     string
	file     arr.PackFile
}

func fileID(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:8])
}

func (s *Supervisor) client(kind string) *arr.Client {
	switch {
	case kind == kindFilm && s.radarr != nil:
		return &s.radarr.Client
	case kind == kindShow && s.sonarr != nil:
		return &s.sonarr.Client
	}
	return nil
}

// subject is what a download is of, and how that is looked after.
type subject struct {
	arr.Details
	id, profile int
	managed     bool
	hasFile     bool // of a film
}

func (s *Supervisor) subject(ctx context.Context, kind string, id int) (subject, error) {
	tag, err := s.client(kind).Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return subject{}, err
	}
	if kind == kindFilm {
		movies, err := s.radarr.Movies(ctx)
		i := slices.IndexFunc(movies, func(m arr.Movie) bool { return m.ID == id })
		if err != nil || i < 0 {
			return subject{}, cmp.Or(err, ErrUnknownTitle)
		}
		m := movies[i]
		return subject{m.Details, id, m.Profile, managed(m.Tags, tag), m.HasFile}, nil
	}
	shows, err := s.sonarr.Series(ctx)
	i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == id })
	if err != nil || i < 0 {
		return subject{}, cmp.Or(err, ErrUnknownTitle)
	}
	return subject{shows[i].Details, id, shows[i].Profile, managed(shows[i].Tags, tag), false}, nil
}

// queued returns a download by its hash.
func (s *Supervisor) queued(ctx context.Context, kind, hash string) (arr.Queued, error) {
	app := s.client(kind)
	if app == nil {
		return arr.Queued{}, ErrNoDownload
	}
	all, err := app.Queued(ctx)
	if err != nil {
		return arr.Queued{}, err
	}
	i := slices.IndexFunc(all, func(q arr.Queued) bool { return strings.EqualFold(q.Hash, hash) })
	if i < 0 || s.dealtWith(kind, hash, s.now()) {
		return arr.Queued{}, ErrNoDownload
	}
	return all[i], nil
}

func fixKey(kind, hash string) string { return kind + "/" + strings.ToLower(hash) }

func (s *Supervisor) fixState(kind, hash string) fixing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fixes[fixKey(kind, hash)]
}

func (s *Supervisor) setFix(kind, hash string, f fixing) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fixes[fixKey(kind, hash)] = f
}

// startFix notes that a download is being dealt with, unless it is already.
func (s *Supervisor) startFix(kind, hash string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fixes[fixKey(kind, hash)].working {
		return false
	}
	s.fixes[fixKey(kind, hash)] = fixing{working: true}
	return true
}

// dealtWith reports whether what a look at the queue saw at that time is out of date. The apps take a
// moment to leave a download out of it.
func (s *Supervisor) dealtWith(kind, hash string, at time.Time) bool {
	over := s.fixState(kind, hash).over
	return !over.IsZero() && at.Before(over.Add(time.Minute))
}

// waiting is how a download is doing, with what the user did about it.
func (s *Supervisor) waiting(kind string, q arr.Queued, episodes map[int]arr.Episode) Waiting {
	f := s.fixState(kind, q.Hash)
	w := Waiting{Kind: kind, Hash: q.Hash, Name: q.Name, Refused: q.Refused(), Working: f.working, Failed: f.failed}
	if w.Refused {
		w.Reasons = q.Reasons()
	}
	if q.Size > 0 {
		w.Known, w.Percent = true, min(max(int(100*(1-q.Left/q.Size)), 0), 100)
		w.Queued = q.Queued()
	}
	for _, id := range q.Episodes {
		if e, ok := episodes[id]; ok {
			w.Episodes = append(w.Episodes, e)
		}
	}
	slices.SortFunc(w.Episodes, inOrder)
	return w
}

// waitingFor returns the downloads for a title.
func (s *Supervisor) waitingFor(ctx context.Context, kind string, id int, episodes []arr.Episode) ([]Waiting, error) {
	all, err := s.client(kind).Queued(ctx)
	byID := map[int]arr.Episode{}
	for _, e := range episodes {
		byID[e.ID] = e
	}
	var out []Waiting
	for _, q := range all {
		if cmp.Or(q.Movie, q.Series) == id && !s.dealtWith(kind, q.Hash, s.now()) {
			out = append(out, s.waiting(kind, q, byID))
		}
	}
	return out, err
}

// Fix returns what can be done about a download. title is what the user says it's of, when the app can't tell,
// or 0.
func (s *Supervisor) Fix(ctx context.Context, kind, hash string, title int) (Fix, error) {
	q, err := s.queued(ctx, kind, hash)
	if err != nil {
		return Fix{}, err
	}
	id := cmp.Or(q.Movie, q.Series)
	out := Fix{Waiting: s.waiting(kind, q, nil), DryRun: s.cfg.DryRun}
	if id == 0 {
		for _, p := range s.Pages(ctx) {
			if p.Kind == kind {
				out.Titles = append(out.Titles, p)
			}
		}
		slices.SortFunc(out.Titles, func(a, b Page) int { return cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) })
		if title == 0 {
			return out, nil
		}
		id, out.Chosen = title, true
	}
	of, err := s.subject(ctx, kind, id)
	if err != nil {
		return out, err
	}
	if _, err := s.picked(ctx, kind, of.Details); err != nil {
		return out, err
	}
	out.ID, out.Title, out.CanReplace = id, of.Title, !out.Chosen
	var episodes []arr.Episode
	if kind == kindShow {
		if episodes, err = s.sonarr.Episodes(ctx, id); err != nil {
			return out, err
		}
		slices.SortFunc(episodes, inOrder)
	}
	byID := map[int]arr.Episode{}
	for _, e := range episodes {
		byID[e.ID] = e
	}
	out.Waiting = s.waiting(kind, q, byID)
	if swap, err := s.swapState(s.forTitle(ctx, kind, of.Details), kind, id); err != nil {
		return out, err
	} else if swap != nil {
		out.Looking, out.CanReplace = swap.Looking, out.CanReplace && (swap.Looking || swap.Over)
	}
	if !out.Refused || out.Working {
		return out, nil
	}
	if out.Files, out.FilesErr = s.fixFiles(ctx, kind, q, episodes); out.FilesErr != nil {
		s.log.Warn("could not read the files of a download", "download", q.Name, "err", out.FilesErr)
	}
	out.Choices = episodes
	return out, nil
}

// digits matches the numbers in a name, for 2 to come before 10.
var digits = regexp.MustCompile(`\d+`)

func inNumberOrder(name string) string {
	return digits.ReplaceAllStringFunc(strings.ToLower(name), func(n string) string { return fmt.Sprintf("%012s", n) })
}

// fixFiles reads the videos of a download, and says what each most likely is.
func (s *Supervisor) fixFiles(ctx context.Context, kind string, q arr.Queued, episodes []arr.Episode) ([]FixFile, error) {
	if q.Path == "" {
		return nil, nil
	}
	found, err := s.client(kind).AllFilesIn(ctx, q.Path)
	if err != nil {
		return nil, err
	}
	byID := map[int]arr.Episode{}
	for _, e := range episodes {
		byID[e.ID] = e
	}
	var out []FixFile
	for _, f := range found {
		one := FixFile{ID: fileID(f.Path), Name: strings.TrimPrefix(strings.TrimPrefix(f.Path, q.Path), "/"), Size: f.Size, Against: f.Against, path: f.Path, file: f}
		if one.Name == "" {
			one.Name = path.Base(f.Path)
		}
		for _, id := range f.Episodes {
			if e, ok := byID[id]; ok {
				one.Found = append(one.Found, e)
			}
		}
		out = append(out, one)
	}
	slices.SortFunc(out, func(a, b FixFile) int { return cmp.Compare(inNumberOrder(a.Name), inNumberOrder(b.Name)) })
	if kind == kindFilm {
		suggestFilm(out)
		return out, nil
	}
	var wanted []arr.Episode
	for _, id := range q.Episodes {
		if e, ok := byID[id]; ok {
			wanted = append(wanted, e)
		}
	}
	slices.SortFunc(wanted, inOrder)
	suggest(out, wanted)
	return out, nil
}

// suggestFilm takes the biggest file for the film.
func suggestFilm(files []FixFile) {
	if len(files) == 0 {
		return
	}
	biggest := 0
	for i, f := range files {
		if f.Size > files[biggest].Size {
			biggest = i
		}
	}
	files[biggest].For = []int{0}
}

// suggest matches files to the episodes that the download was grabbed for. The app may number them from the
// first season, or from the start of the show, when their names don't have the season. Episodes that are there
// already are matched too, as the user looks at it before this copy takes their place, but not when nobody
// knows what it was grabbed for: a season that was read wrongly would replace another.
func suggest(files []FixFile, wanted []arr.Episode) {
	taken := map[int]bool{}
	give := func(f *FixFile, episodes []arr.Episode) {
		var ids []int
		for _, e := range episodes {
			if e.ID == 0 || taken[e.ID] || e.HasFile && len(wanted) == 0 {
				return
			}
			ids = append(ids, e.ID)
		}
		for _, id := range ids {
			taken[id] = true
		}
		f.For = ids
	}
	same := func(e arr.Episode) arr.Episode {
		i := slices.IndexFunc(wanted, func(w arr.Episode) bool { return w.ID == e.ID })
		if len(wanted) == 0 {
			return e
		}
		if i < 0 {
			return arr.Episode{}
		}
		return wanted[i]
	}
	each := func(of func(arr.Episode) arr.Episode) {
		for i := range files {
			if len(files[i].For) > 0 || len(files[i].Found) == 0 {
				continue
			}
			var to []arr.Episode
			for _, e := range files[i].Found {
				to = append(to, of(e))
			}
			give(&files[i], to)
		}
	}
	each(same)
	seasons := map[int]bool{}
	for _, w := range wanted {
		seasons[w.Season] = true
	}
	if len(seasons) == 1 {
		each(func(e arr.Episode) arr.Episode {
			i := slices.IndexFunc(wanted, func(w arr.Episode) bool { return w.Number == e.Number })
			if i < 0 {
				return arr.Episode{}
			}
			return wanted[i]
		})
	}
	// Otherwise by their order, but only when there are as many of either and nothing says different.
	if len(taken) > 0 || len(files) != len(wanted) {
		return
	}
	for i := range files {
		give(&files[i], wanted[i:i+1])
	}
}

// matched is what the user said that a file is.
type matched struct {
	take     arr.Take
	episodes []int
	before   map[int]time.Time // when each was last imported from the download, until now
}

// MatchFiles has the app import the files of a download as the user says: the episodes of each file by its ID,
// or for a film a 0.
func (s *Supervisor) MatchFiles(ctx context.Context, kind, hash string, title int, picks map[string][]int) error {
	q, err := s.queued(ctx, kind, hash)
	if err != nil {
		return err
	}
	id := cmp.Or(q.Movie, q.Series, title)
	of, err := s.subject(ctx, kind, id)
	if err != nil {
		return err
	}
	if ctx, err = s.picked(ctx, kind, of.Details); err != nil {
		return err
	}
	if s.fixState(kind, hash).working {
		return ErrFixing
	}
	var episodes []arr.Episode
	if kind == kindShow {
		if episodes, err = s.sonarr.Episodes(ctx, id); err != nil {
			return err
		}
	}
	files, err := s.fixFiles(ctx, kind, q, episodes)
	if err != nil {
		return err
	}
	all, err := s.matched(ctx, kind, q.Hash, id, files, episodes, picks)
	if err != nil {
		return err
	}
	var takes []arr.Take
	for _, m := range all {
		takes = append(takes, m.take)
	}
	command := 0
	err = s.act(ctx, "match", kind, of.Title, "you matched "+countOf(len(all), "file")+" of "+q.Name, func() (err error) {
		if !s.startFix(kind, q.Hash) {
			return ErrFixing
		}
		if command, err = s.client(kind).ImportAll(ctx, takes); err != nil {
			s.setFix(kind, q.Hash, fixing{})
		}
		return err
	})
	if err != nil || s.dry(ctx) {
		return err
	}
	go s.follow(context.WithoutCancel(ctx), kind, id, q, all, command)
	return nil
}

func countOf(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func (s *Supervisor) matched(ctx context.Context, kind, hash string, id int, files []FixFile, episodes []arr.Episode, picks map[string][]int) ([]matched, error) {
	past, err := s.pastOf(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	var out []matched
	taken := map[int]bool{}
	for _, f := range files {
		ids := picks[f.ID]
		if len(ids) == 0 {
			continue
		}
		m := matched{take: arr.TakeFile(f.file, hash), episodes: ids, before: map[int]time.Time{}}
		for _, e := range ids {
			if taken[e] {
				return nil, ErrTwice
			}
			taken[e] = true
			m.before[e] = past.Took(e, hash)
			if kind == kindFilm {
				continue
			}
			i := slices.IndexFunc(episodes, func(x arr.Episode) bool { return x.ID == e })
			if i < 0 {
				return nil, ErrOldChoice
			}
			m.take.Season = episodes[i].Season
		}
		if kind == kindFilm {
			m.take.Movie = id
		} else {
			m.take.Series, m.take.Episodes = id, ids
		}
		out = append(out, m)
	}
	switch {
	case len(out) == 0 && len(picks) > 0:
		return nil, ErrOldChoice
	case len(out) == 0:
		return nil, ErrNoFiles
	}
	return out, nil
}

func (s *Supervisor) pastOf(ctx context.Context, kind string, id int) (arr.Past, error) {
	if kind == kindFilm {
		return s.radarr.Past(ctx, id)
	}
	return s.sonarr.Past(ctx, id)
}

// follow waits for an import to end and sees what came of it. A restart in between costs only the word on it.
func (s *Supervisor) follow(ctx context.Context, kind string, id int, q arr.Queued, all []matched, command int) {
	ctx, cancel := context.WithTimeout(ctx, followFor)
	defer cancel()
	app := s.client(kind)
	name := map[string]string{kindFilm: "Radarr", kindShow: "Sonarr"}[kind]
	fail := func(why string, err error) {
		s.log.Warn("could not import what the user matched", "download", q.Name, "reason", why, "err", err)
		s.setFix(kind, q.Hash, fixing{failed: why})
	}
	for {
		busy, err := app.Busy(ctx, command)
		if err == nil && !busy {
			break
		}
		if err := s.sleep(ctx, followEvery); err != nil {
			fail(name+" is still busy with it.", err)
			return
		}
	}
	past, err := s.pastOf(ctx, kind, id)
	if err != nil {
		fail(name+" didn't say whether it worked.", err)
		return
	}
	missed := 0
	for _, m := range all {
		if slices.ContainsFunc(m.episodes, func(e int) bool { return !past.Took(e, q.Hash).After(m.before[e]) }) {
			missed++
		}
	}
	if missed > 0 {
		what := "the " + countOf(len(all), "file")
		if missed < len(all) {
			what = fmt.Sprintf("%d of the %d files", missed, len(all))
		} else if missed == 1 {
			what = "the file"
		}
		fail(name+" didn't take "+what+". Its own log says why.", nil)
		return
	}
	// It's done with by itself, unless the user left some files out.
	left, err := app.Queued(ctx)
	if i := slices.IndexFunc(left, func(x arr.Queued) bool { return strings.EqualFold(x.Hash, q.Hash) }); i >= 0 {
		err = app.ClearDownload(ctx, left[i].QueueID)
		var status *arr.StatusError
		if errors.As(err, &status) && status.Code == http.StatusNotFound {
			err = nil
		}
	}
	if err != nil {
		s.log.Warn("could not take an imported download off the list", "download", q.Name, "err", err)
	}
	s.setFix(kind, q.Hash, fixing{over: s.now()})
}

// RemoveDownload removes a download with its files. With never, it isn't picked again.
func (s *Supervisor) RemoveDownload(ctx context.Context, kind, hash string, never bool) error {
	q, err := s.queued(ctx, kind, hash)
	if err != nil {
		return err
	}
	if s.fixState(kind, hash).working {
		return ErrFixing
	}
	of := subject{Details: arr.Details{Title: q.Name}}
	if id := cmp.Or(q.Movie, q.Series); id != 0 {
		if of, err = s.subject(ctx, kind, id); err != nil {
			return err
		}
		if ctx, err = s.picked(ctx, kind, of.Details); err != nil {
			return err
		}
	} else if s.leftOut(ctx) {
		return ErrNotLive
	}
	return s.act(ctx, "remove download", kind, of.Title, "you removed "+q.Name, func() error {
		return s.removeQueued(ctx, kind, q, of, never)
	})
}

func (s *Supervisor) removeQueued(ctx context.Context, kind string, q arr.Queued, of subject, never bool) error {
	if !of.managed {
		if err := s.client(kind).RemoveDownload(ctx, q.QueueID, never); err != nil {
			return err
		}
		s.setFix(kind, q.Hash, fixing{over: s.now()})
		return nil
	}
	if never {
		names, err := s.namesOf(ctx, kind, of.id, q)
		if err != nil {
			return err
		}
		for _, name := range names {
			if err := s.store.SwapOut(ctx, s.key(ctx, kind, of.id), name, s.now()); err != nil {
				return err
			}
		}
	}
	// Something may play from a stream, which this looks at first.
	if err := s.drop(ctx, kind, of.id, q.Download); err != nil {
		return err
	}
	s.setFix(kind, q.Hash, fixing{over: s.now()})
	return nil
}

func (s *Supervisor) namesOf(ctx context.Context, kind string, id int, q arr.Queued) ([]string, error) {
	past, err := s.pastOf(ctx, kind, id)
	names := past.Names(0, q.Hash)
	if len(names) == 0 && q.Name != "" {
		names = []string{q.Name}
	}
	return names, err
}

// fixPicker chooses among other copies of what a download was grabbed for, for a title that its app looks after.
func (s *Supervisor) fixPicker(ctx context.Context, kind string, q arr.Queued, of subject) (picker, error) {
	o := copies{Details: of.Details, kind: kind, id: of.id, episodes: map[int]arr.Episode{}, theirs: true}
	names, err := s.namesOf(ctx, kind, of.id, q)
	if err != nil {
		return picker{}, err
	}
	if kind == kindFilm {
		o.have = []held{stillToCome(q.Download, names)}
	} else {
		episodes, err := s.sonarr.Episodes(ctx, of.id)
		if err != nil {
			return picker{}, err
		}
		slices.SortFunc(episodes, inOrder)
		for _, e := range episodes {
			o.episodes[e.ID] = e
			if slices.Contains(q.Episodes, e.ID) {
				h := stillToCome(q.Download, names)
				h.Episode = e
				o.have = append(o.have, h)
			}
		}
	}
	if len(o.have) == 0 {
		return picker{}, ErrNothingToSwap
	}
	p := picker{copies: o, around: o.have[0], min: s.cfg.Releases.MinSeeders, partly: s.worthIt(0, 1)}
	p.first = o.about("", p.around)
	return p, nil
}

// replaceable reads a download that is to be replaced, and the context to do it in.
func (s *Supervisor) replaceable(ctx context.Context, kind, hash string) (context.Context, arr.Queued, subject, error) {
	q, err := s.queued(ctx, kind, hash)
	if err != nil {
		return ctx, q, subject{}, err
	}
	id := cmp.Or(q.Movie, q.Series)
	if id == 0 {
		return ctx, q, subject{}, ErrUnknownTitle
	}
	if s.fixState(kind, hash).working {
		return ctx, q, subject{}, ErrFixing
	}
	of, err := s.subject(ctx, kind, id)
	if err != nil {
		return ctx, q, of, err
	}
	ctx, err = s.picked(ctx, kind, of.Details)
	return ctx, q, of, err
}

// around is the episode that a swap in place of a download starts from. Swaps only have those that aren't there yet.
func (s *Supervisor) around(ctx context.Context, kind string, id int, hash string) (int, error) {
	o, err := s.copiesOf(ctx, kind, id)
	if err != nil {
		return 0, err
	}
	i := slices.IndexFunc(o.have, func(h held) bool { return h.download && strings.EqualFold(h.from.Hash, hash) })
	if i < 0 {
		return 0, ErrNothingToSwap
	}
	return o.have[i].ID, nil
}

// OfferFix is OfferSwap for what a download was grabbed for.
func (s *Supervisor) OfferFix(ctx context.Context, kind, hash string) (Offered, error) {
	out := Offered{DryRun: s.cfg.DryRun}
	ctx, q, of, err := s.replaceable(ctx, kind, hash)
	if err != nil {
		return out, err
	}
	if of.managed {
		around, err := s.around(ctx, kind, of.id, hash)
		if err != nil {
			return out, err
		}
		return s.OfferSwap(ctx, kind, of.id, "", around)
	}
	p, err := s.fixPicker(ctx, kind, q, of)
	if err != nil {
		return out, err
	}
	out.TitleStatus = TitleStatus{Kind: kind, ID: of.id, Title: of.Title}
	out.Current, out.Names, out.Ours = p.around.about(), p.around.names, map[string]bool{strings.ToLower(q.Hash): true}
	for _, h := range p.have {
		out.Have, out.About = append(out.Have, h.about()), append(out.About, h.about())
	}
	return out, s.offer(ctx, &p, &out)
}

// FixWith has another copy take the place of a download.
func (s *Supervisor) FixWith(ctx context.Context, kind, hash string, pick Picked) error {
	ctx, q, of, err := s.replaceable(ctx, kind, hash)
	if err != nil {
		return err
	}
	pick.Scope = ""
	if of.managed {
		if pick.Episode, err = s.around(ctx, kind, of.id, hash); err != nil {
			return err
		}
		return s.Swap(ctx, kind, of.id, pick)
	}
	p, err := s.fixPicker(ctx, kind, q, of)
	if err != nil {
		return err
	}
	c, err := s.chosen(ctx, &p, pick)
	if err != nil {
		return err
	}
	return s.replaceDownload(ctx, p, c, q, of, pick.Never)
}

// replaceDownload gets the releases of a choice, and only then removes the download that they're in place of.
func (s *Supervisor) replaceDownload(ctx context.Context, p picker, c Choice, q arr.Queued, of subject, never bool) error {
	for _, part := range c.Parts {
		r := part.Release
		if p.kind == kindShow {
			r.Wanted = nil
			for _, h := range part.Replaces {
				r.Wanted = append(r.Wanted, h.ID)
			}
		}
		why := fmt.Sprintf("in place of %s: %s (%d seeders)", q.Name, r.Title, r.Seeders)
		if err := s.act(ctx, "grab", p.kind, of.Title, why, func() error {
			return s.grabOnce(ctx, p.kind, of.id, r, func() error { return s.sendFor(ctx, p.kind, of.id, part, r) })
		}); err != nil {
			return err
		}
	}
	if s.dry(ctx) {
		return nil
	}
	// What it waited for is on its way, so it isn't looked for any more.
	if err := s.stopSwap(ctx, p.kind, of.id); err != nil && !errors.Is(err, ErrNothingToSwap) {
		return err
	}
	if len(c.Missing) > 0 {
		return nil // it still has something that the others don't
	}
	return s.act(ctx, "remove download", p.kind, of.Title, "another copy takes the place of "+q.Name, func() error {
		return s.removeQueued(ctx, p.kind, q, of, never)
	})
}

// sendFor grabs a release for a title that its app looks after.
func (s *Supervisor) sendFor(ctx context.Context, kind string, id int, part Copy, r arr.Release) error {
	grab := func(r arr.Release) error {
		switch {
		case kind == kindShow:
			return s.sonarr.GrabWanted(ctx, r, id)
		case r.Movie == 0:
			return s.radarr.GrabFor(ctx, r, id)
		}
		return s.radarr.Grab(ctx, r)
	}
	err := grab(r)
	var status *arr.StatusError
	if !errors.As(err, &status) || status.Code != http.StatusNotFound {
		return err
	}
	// The apps only remember what they found for half an hour.
	found, _, err := s.searchWith(ctx, kind, arr.Delay{}, func() ([]arr.Release, error) { return s.searchFor(ctx, kind, id, part.season, part.episode) })
	if err != nil {
		return err
	}
	i := slices.IndexFunc(found, func(f arr.Release) bool { return f.GUID == r.GUID && f.IndexerID == r.IndexerID })
	if i < 0 {
		return ErrOldChoice
	}
	found[i].Wanted = r.Wanted
	return grab(found[i])
}

// KeepFixing has other copies searched for at the usual times, in place of a download. That stays until there is one.
func (s *Supervisor) KeepFixing(ctx context.Context, kind, hash string, pick Picked) error {
	ctx, q, of, err := s.replaceable(ctx, kind, hash)
	if err != nil {
		return err
	}
	pick.Scope = ""
	if of.managed {
		if pick.Episode, err = s.around(ctx, kind, of.id, hash); err != nil {
			return err
		}
		return s.KeepLooking(ctx, kind, of.id, pick)
	}
	return s.keepLooking(ctx, store.Replacing{Kind: kind, ID: of.id, Title: of.Title, Known: appID(kind, of.Details), Never: pick.Never, Fix: q.Hash})
}

// lookForFix is lookForSwap in place of a download that its app looks after.
func (s *Supervisor) lookForFix(ctx context.Context, key string, r store.Replacing) error {
	ctx, q, of, err := s.replaceable(ctx, r.Kind, r.Fix)
	if errors.Is(err, ErrNoDownload) || errors.Is(err, ErrUnknownTitle) {
		return s.editSwap(ctx, key, func(*store.Replacing) bool { return false })
	}
	if err != nil {
		return err
	}
	p, err := s.fixPicker(ctx, r.Kind, q, of)
	if err != nil {
		return err
	}
	c, ok, without, err := s.huntNow(ctx, &p)
	if err != nil {
		return err
	}
	if !ok {
		s.noteWithout(s.key(ctx, "swap/"+r.Kind, r.ID), r.Kind, without)
		return s.act(ctx, "wait to swap", r.Kind, r.Title, "no other copy that your rules like", nil)
	}
	return s.replaceDownload(ctx, p, c, q, of, r.Never)
}
