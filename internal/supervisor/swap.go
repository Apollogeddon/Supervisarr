package supervisor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
)

// afterSwap covers the time that Radarr or Sonarr takes to record that a file was deleted, so that
// it doesn't look like the user's own doing.
const afterSwap = time.Minute

// longPass is how long a pass may take, with searches, before a gap between two of them means that
// nobody was watching the downloads.
const longPass = 30 * time.Minute

// notAgain is why a release that was swapped out is turned down.
const notAgain = "It was swapped for another release"

// ErrNothingToSwap means that a title has neither a file nor a download.
var ErrNothingToSwap = errors.New("nothing to swap")

// item is a movie or an episode, with its file or download.
type item struct {
	kind     string
	id       int
	episode  int      // its ID, or 0 for a movie
	title    string   // with the episode, if it's one
	keys     []string // what it's searched for under
	file     int
	download *arr.Download
	at       arr.Episode // of a show
	asked    []int       // the episodes in keys that the user asked for, wherever they're up to
}

// Swap gives up on the release that a movie or episode has, deleting its file or download, and
// makes it due for another. episode is an episode's ID, or 0 for a movie.
func (s *Supervisor) Swap(ctx context.Context, kind string, id, episode int) error {
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	it, err := s.item(ctx, kind, id, episode)
	if err != nil {
		return err
	}
	if it.kind == kindShow && s.ahead() > 0 && !slices.Contains(it.asked, episode) {
		// Or one that was watched would be deleted and not looked for.
		if err := s.startAt(ctx, id, it.at, s.now()); err != nil {
			return err
		}
	}
	return s.swap(ctx, it, "you turned down")
}

func (s *Supervisor) item(ctx context.Context, kind string, id, episode int) (item, error) {
	switch {
	case kind == kindFilm && s.radarr != nil:
		return s.movieItem(ctx, id)
	case kind == kindShow && s.sonarr != nil:
		return s.episodeItem(ctx, id, episode)
	}
	return item{}, ErrUnknownTitle
}

func (s *Supervisor) movieItem(ctx context.Context, id int) (item, error) {
	movies, err := s.managedMovies(ctx)
	if err != nil {
		return item{}, err
	}
	i := slices.IndexFunc(movies, func(m arr.Movie) bool { return m.ID == id })
	if i < 0 {
		return item{}, ErrUnknownTitle
	}
	queued, err := s.radarr.QueuedMovies(ctx)
	if err != nil {
		return item{}, err
	}
	it := item{kind: kindFilm, id: id, title: movies[i].Title, keys: []string{s.key(ctx, kindFilm, id)}}
	if movies[i].HasFile {
		it.file = movies[i].File.ID
	}
	return it.with(queued, id)
}

func (s *Supervisor) episodeItem(ctx context.Context, id, episode int) (item, error) {
	shows, err := s.managedShows(ctx)
	if err != nil {
		return item{}, err
	}
	i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == id })
	if i < 0 {
		return item{}, ErrUnknownTitle
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		return item{}, err
	}
	j := slices.IndexFunc(episodes, func(e arr.Episode) bool { return e.ID == episode })
	if j < 0 {
		return item{}, ErrUnknownTitle
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return item{}, err
	}
	e := episodes[j]
	it := item{kind: kindShow, id: id, episode: e.ID, title: episodeName(shows[i].Title, e), at: e}
	if e.HasFile {
		it.file = e.FileID
	}
	if it, err = it.with(queued, e.ID); err != nil {
		return it, err
	}
	had, err := s.had(ctx, id)
	if err != nil {
		return item{}, err
	}
	asks, err := s.store.Asks(ctx, s.key(ctx, kindShow, id))
	if err != nil {
		return item{}, err
	}
	// Everything that goes along with it must be found again too, but not what the user deleted,
	// which a series pack can have in it.
	for _, other := range episodes {
		if other.ID != e.ID && !other.HasFile && had[other.ID] {
			continue
		}
		if other.ID == e.ID || it.download == nil && other.HasFile && other.FileID == e.FileID ||
			it.download != nil && queued.Has(other.ID) && queued[other.ID].Hash == it.download.Hash {
			it.keys = append(it.keys, s.key(ctx, "episode", other.ID))
			if _, ok := asks[other.ID]; ok {
				it.asked = append(it.asked, other.ID)
			}
		}
	}
	return it, nil
}

// with adds the item's download, which is what gets swapped when there's a file as well.
func (it item) with(queued arr.Queue, id int) (item, error) {
	// A pack that is still in the queue after its import has the files of other episodes too.
	if d, ok := queued[id]; ok && (it.file == 0 || !d.Finished()) {
		it.download, it.file = &d, 0
	} else if it.file == 0 {
		return it, ErrNothingToSwap
	}
	return it, nil
}

func episodeName(show string, e arr.Episode) string {
	return fmt.Sprintf("%s S%02dE%02d", show, e.Season, e.Number)
}

func (s *Supervisor) swap(ctx context.Context, it item, why string) error {
	names, err := s.releaseNames(ctx, it)
	if err != nil {
		return err
	}
	if len(names) > 0 {
		why += " " + names[0]
	} else {
		why += " a release that has no name on record"
	}
	return s.act(ctx, "swap", it.kind, it.title, why, func() error {
		if err := s.discard(ctx, it, names); err != nil {
			return err
		}
		return s.store.ForgetSearches(ctx, it.keys...)
	})
}

func (s *Supervisor) releaseNames(ctx context.Context, it item) ([]string, error) {
	hash := ""
	if it.download != nil {
		hash = it.download.Hash
	}
	var names []string
	var err error
	if it.kind == kindFilm {
		names, err = s.radarr.ReleaseNames(ctx, it.id, hash)
	} else {
		names, err = s.sonarr.ReleaseNames(ctx, it.id, it.episode, hash)
	}
	if err == nil && len(names) == 0 && it.download != nil && it.download.Name != "" {
		names = []string{it.download.Name}
	}
	return names, err
}

// discard deletes a release. The notes come first: if a later step fails, a file is still there,
// and nothing that is gone is taken for deleted by the user.
func (s *Supervisor) discard(ctx context.Context, it item, names []string) error {
	for _, name := range names {
		if err := s.store.SwapOut(ctx, s.key(ctx, it.kind, it.id), name, s.now()); err != nil {
			return err
		}
	}
	for _, key := range it.keys {
		if err := s.store.WantAgain(ctx, key, s.now().Add(afterSwap)); err != nil {
			return err
		}
	}
	for _, episode := range it.asked {
		if err := s.store.Ask(ctx, s.key(ctx, kindShow, it.id), episode, s.now().Add(afterSwap)); err != nil {
			return err
		}
	}
	switch {
	case it.download == nil && it.kind == kindFilm:
		return s.radarr.DeleteMovieFile(ctx, it.file)
	case it.download == nil:
		return s.sonarr.DeleteEpisodeFile(ctx, it.file)
	}
	var app *arr.Client
	if it.kind == kindFilm {
		app = &s.radarr.Client
	} else {
		app = &s.sonarr.Client
	}
	stays, err := s.mustStay(ctx, it.download.Hash)
	if err != nil {
		return err
	}
	if stays {
		return app.ClearDownload(ctx, it.download.QueueID)
	}
	return app.DropDownload(ctx, it.download.QueueID)
}

// withoutSwapped turns down the releases that were swapped out for a title.
func (s *Supervisor) withoutSwapped(ctx context.Context, kind string, id int, releases []arr.Release) ([]arr.Release, error) {
	names, err := s.store.SwappedOut(ctx, s.key(ctx, kind, id))
	if err != nil || len(names) == 0 {
		return releases, err
	}
	gone := map[string]bool{}
	for _, name := range names {
		gone[plain(name)] = true
	}
	for i, r := range releases {
		if gone[plain(r.Title)] {
			releases[i].Approved = false
			releases[i].Rejections = append([]string{notAgain}, r.Rejections...)
		}
	}
	return releases, nil
}

// plain is a release name without what differs between indexers.
func plain(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
}

// had returns the episodes that had a file which the user has since deleted, if it's gone.
func (s *Supervisor) had(ctx context.Context, series int) (map[int]bool, error) {
	since, err := s.store.WantedAgain(ctx, s.key(ctx, kindShow, series))
	if err != nil {
		return nil, err
	}
	last, err := s.sonarr.EpisodesThatHadFiles(ctx, series, since)
	if err != nil {
		return nil, err
	}
	out := map[int]bool{}
	for id, at := range last {
		again, err := s.store.WantedAgain(ctx, s.key(ctx, "episode", id))
		if err != nil {
			return nil, err
		}
		out[id] = !at.Before(again)
	}
	return out, nil
}

// trying is a download that should be moving, or that the app can't import.
type trying struct {
	kind        string
	id, episode int
	about       arr.Details
	hash        string
	stalled     bool
	refused     bool
}

// swapStalled swaps the downloads that haven't moved for too long, and streams that can't be imported.
func (s *Supervisor) swapStalled(ctx context.Context, lib *library) error {
	after := s.cfg.Releases.StalledAfter
	if after == 0 {
		return nil
	}
	downloads, err := s.watchDownloads(ctx, lib, after)
	if err != nil {
		return err
	}
	stalled, moving := 0, 0
	for _, d := range downloads {
		switch {
		case d.refused:
		case d.stalled:
			stalled++
		default:
			moving++
		}
	}
	offline := stalled > 1 && moving == 0
	if offline {
		s.log.Warn("not swapping: every download has stalled, which looks like the download client's connection", "downloads", stalled)
	}
	period := strings.TrimSuffix(strings.TrimSuffix(after.String(), "0s"), "0m")
	for _, d := range downloads {
		if !d.stalled || d.id == 0 || offline && !d.refused {
			continue
		}
		ctx := s.forTitle(ctx, d.kind, d.about)
		why := "no progress for " + period + " with"
		if d.refused {
			why = "could not be imported for " + period + ":"
			if d.kind == kindShow {
				// The episodes that did import still play from the download.
				imported, err := s.sonarr.Imported(ctx, d.id, d.hash)
				if err != nil {
					return err
				}
				if imported {
					continue
				}
			}
		}
		it, err := s.item(ctx, d.kind, d.id, d.episode)
		if err == nil && it.download != nil {
			err = s.swap(ctx, it, why)
		}
		if err != nil && !errors.Is(err, ErrNothingToSwap) {
			s.log.Error("could not swap a stalled download", "title", it.title, "err", err)
		}
	}
	return nil
}

// watchDownloads returns every download that should be moving or can't be imported, once each. Those that aren't
// supervisarr's have no ID: they only help to tell a dead release from a dead connection.
func (s *Supervisor) watchDownloads(ctx context.Context, lib *library, after time.Duration) (map[string]trying, error) {
	out := map[string]trying{}
	see := func(d arr.Download, t trying) error {
		// A download that takes up disk space is worth importing by hand, but a stream isn't.
		streams := s.cfg.Watchlist.Mode == config.Stream
		t.hash, t.refused = d.Hash, d.Refused() && streams
		// Another try at an import can take longer than a pass, and mustn't start the clock again.
		again := d.State == "importing" && streams
		if _, seen := out[d.Hash]; seen && t.id == 0 || d.Hash == "" || !d.Trying() && !t.refused && !again {
			return nil
		}
		ctx := s.forTitle(ctx, t.kind, t.about)
		since, err := s.store.SeeProgress(ctx, s.key(ctx, t.kind, 0)+"/"+d.Hash, int64(d.Left), s.now(), max(3*s.cfg.Interval, longPass))
		t.stalled = s.now().Sub(since) >= after
		if !again {
			out[d.Hash] = t
		}
		return err
	}
	if s.radarr != nil {
		queued, err := s.radarr.QueuedMovies(ctx)
		if err != nil {
			return nil, fmt.Errorf("radarr: %w", err)
		}
		ours := map[int]arr.Details{}
		for _, m := range lib.movies {
			if managed(m.Tags, lib.forMovies.Tag) {
				ours[m.ID] = m.Details
			}
		}
		for id, d := range queued {
			t := trying{kind: kindFilm}
			if about, ok := ours[id]; ok {
				t.id, t.about = id, about
			}
			if err := see(d, t); err != nil {
				return nil, err
			}
		}
	}
	if s.sonarr != nil {
		queued, err := s.sonarr.QueuedEpisodes(ctx)
		if err != nil {
			return nil, fmt.Errorf("sonarr: %w", err)
		}
		ours := map[int]arr.Details{}
		for _, sh := range lib.series {
			if managed(sh.Tags, lib.forTV.Tag) {
				ours[sh.ID] = sh.Details
			}
		}
		for id, d := range queued {
			t := trying{kind: kindShow}
			if about, ok := ours[d.Series]; ok {
				t.id, t.episode, t.about = d.Series, id, about
			}
			if err := see(d, t); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
