package supervisor

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Some films are only well shared in a collection. Radarr can't tell which film such a release is, so
// supervisarr takes one when nothing else has enough seeders, chooses the film's file in the torrent
// client, and has Radarr import that.

// collectionName is what sets the name of a collection apart.
var collectionName = regexp.MustCompile(`(?i)\b(collection|trilogy|duology|dilogy|quadrilogy|tetralogy|pentalogy|hexalogy|anthology|saga)\b|\b(19|20)\d\d *- *(19|20)\d\d\b`)

// allFilms is where the collections for every film are kept.
func (s *Supervisor) allFilms() string { return s.key(kindFilm, 0) }

// words is a release or title with one space between words, in lower case.
func words(name string) string {
	return strings.ToLower(strings.Join(strings.FieldsFunc(name, func(r rune) bool { return strings.ContainsRune(" ._()[]:'", r) }), " "))
}

// collections approves the collections that may have a movie, if nothing else will do.
func (s *Supervisor) collections(ctx context.Context, m arr.Movie, releases []arr.Release) ([]arr.Release, error) {
	enough := s.cfg.Releases.MinSeeders
	if s.torrents == nil || slices.ContainsFunc(releases, func(r arr.Release) bool { return r.Approved && r.Seeders >= enough }) {
		return releases, nil
	}
	starts := []string{words(m.Title)}
	if series := strings.TrimSpace(strings.TrimSuffix(words(m.Collection.Title), "collection")); series != "" {
		starts = append(starts, series)
	}
	var allowed map[int]bool
	for i, r := range releases {
		name := words(r.Title)
		if r.Hash == "" || !r.UnknownMovie() || !collectionName.MatchString(name) || r.Seeders < enough ||
			!slices.ContainsFunc(starts, func(start string) bool { return strings.HasPrefix(name+" ", start+" ") }) {
			continue
		}
		if allowed == nil {
			var err error
			if allowed, err = s.radarr.Allowed(ctx, m.Profile); err != nil {
				return nil, err
			}
		}
		if allowed[r.Quality.Quality.ID] {
			releases[i].Approved, releases[i].Films = true, true
		}
	}
	return releases, nil
}

// grabFilms grabs a collection for a movie, and chooses its file. Radarr looks at a new download after a few seconds.
func (s *Supervisor) grabFilms(ctx context.Context, m store.Target, r arr.Release) error {
	if err := s.radarr.GrabFor(ctx, r, m.ID); err != nil {
		return err
	}
	if err := s.store.KeepPack(ctx, s.key(kindFilm, m.ID), store.Pack{Hash: strings.ToLower(r.Hash), Name: r.Title}); err != nil {
		return err
	}
	files, err := s.newFiles(ctx, r.Hash)
	if err == nil && len(files) > 0 {
		var chosen []torrentFile
		if chosen, err = s.filmFiles(ctx, m.ID, files); err == nil && len(chosen) > 0 {
			err = s.only(ctx, r.Hash, files, chosen)
		}
	}
	if err != nil {
		s.log.Warn("could not choose the film in a collection yet", "title", m.Title, "err", err)
	}
	return nil
}

// fromCollection gets a movie out of a collection that was grabbed for it, or for another. It
// reports whether there's one to wait for, so that the movie isn't searched for.
func (s *Supervisor) fromCollection(ctx context.Context, m arr.Movie) (bool, error) {
	if s.torrents == nil {
		return false, nil
	}
	turnedDown, err := s.store.SwappedOut(ctx, s.key(kindFilm, m.ID))
	if err != nil {
		return false, err
	}
	asked := false
	for _, key := range []string{s.key(kindFilm, m.ID), s.allFilms()} {
		packs, err := s.store.Packs(ctx, key)
		if err != nil {
			return false, err
		}
		if len(packs) > 0 && !asked {
			since, err := s.store.WantedAgain(ctx, s.key(kindFilm, m.ID))
			if err != nil {
				return false, err
			}
			// One that the user deleted doesn't come back.
			if deleted, err := s.radarr.MovieHadFile(ctx, m.ID, since); err != nil || deleted {
				return false, err
			}
			asked = true
		}
		for _, p := range packs {
			if slices.ContainsFunc(turnedDown, func(name string) bool { return plain(name) == plain(p.Name) }) {
				continue
			}
			if wait, err := s.takeFilm(ctx, m, p, key != s.allFilms()); err != nil || wait {
				return wait, err
			}
		}
	}
	return false, nil
}

// takeFilm has Radarr import a movie from a collection once it's there. ours is whether it was
// grabbed for this movie, and must have it.
func (s *Supervisor) takeFilm(ctx context.Context, m arr.Movie, p store.Pack, ours bool) (wait bool, err error) {
	files, err := s.torrents.Files(ctx, p.Hash)
	if errors.Is(err, qbit.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	since, err := s.store.LastSearch(ctx, s.key("from", m.ID)+"/"+p.Hash)
	if err != nil {
		return false, err
	}
	if since.IsZero() {
		since = s.now()
		if ours || len(files) > 0 {
			if err := s.store.SetSearched(ctx, s.key("from", m.ID)+"/"+p.Hash, since); err != nil {
				return false, err
			}
		}
	}
	// It's too slow, or Radarr won't have it.
	late := s.now().Sub(since) > max(retryAfter, s.cfg.Releases.StalledAfter)
	chosen, err := s.filmFiles(ctx, m.ID, files)
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(chosen, func(f torrentFile) bool { return f.video })
	if late || i < 0 && len(files) > 0 {
		if !ours {
			return false, nil
		}
		return false, s.act(ctx, "give up on", kindFilm, m.Title, "it can't be had from "+p.Name,
			func() error { return s.store.SwapOut(ctx, s.key(kindFilm, m.ID), p.Name, s.now()) })
	}
	if i < 0 {
		return ours, nil // the files aren't known yet
	}
	film := chosen[i]
	if s.cfg.DryRun {
		return true, nil
	}
	if ours && p.Path == "" {
		// Not chosen yet, if they weren't known when it was grabbed.
		err = s.only(ctx, p.Hash, files, chosen)
	} else if film.Priority == 0 {
		err = s.torrents.Want(ctx, p.Hash, []int{film.Index}, true)
	}
	if err != nil {
		return false, err
	}
	d, queued, err := s.radarr.Downloading(ctx, p.Hash)
	if err != nil {
		return false, err
	}
	if d.Path != "" && p.Path != d.Path {
		p.Path = d.Path
		if err := errors.Join(s.store.KeepPack(ctx, s.key(kindFilm, m.ID), p), s.store.KeepPack(ctx, s.allFilms(), p)); err != nil {
			return false, err
		}
	}
	if !film.Done() || p.Path == "" {
		return true, nil
	}
	if due, err := s.due(ctx, s.key("import film", m.ID), nil); err != nil || !due {
		return true, err
	}
	if err := s.store.SetSearched(ctx, s.key("import film", m.ID), s.now()); err != nil {
		return false, err
	}
	if film.Quality.Quality.ID == 0 {
		whole, err := s.radarr.Parse(ctx, p.Name)
		if err != nil {
			return false, err
		}
		film.Quality = whole.Quality
	}
	if err := s.act(ctx, "import", kindFilm, m.Title, "it's in a collection: "+p.Name,
		func() error { return s.radarr.ImportParsed(ctx, m.ID, p.Hash, film.at(p.Path), film.Parsed) }); err != nil {
		return false, err
	}
	if queued {
		// Radarr would go on opening the file, as it waits for a film that it can't tell.
		s.clearFilms(ctx, d)
	}
	return true, nil
}

// clearFilms takes a collection out of Radarr's queue. The import has started by then, so it doesn't matter.
func (s *Supervisor) clearFilms(ctx context.Context, d arr.Download) {
	if err := s.radarr.ClearDownload(ctx, d.QueueID); err != nil {
		s.log.Debug("a collection was out of the queue already", "err", err)
	}
}
