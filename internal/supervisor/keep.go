package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// ErrNowhereToKeep means that no permanent library is configured for a title.
var ErrNowhereToKeep = errors.New("no permanent library")

// letGoWithin is how long Radarr or Sonarr gets to notice that a title's streams aren't in its new
// folder. Until then it would only look for something better than them. It never does while that root
// folder is empty, as it takes the disk to be missing.
const letGoWithin = 30 * time.Minute

// Keep has a title moved to its permanent library, which the next pass does.
func (s *Supervisor) Keep(ctx context.Context, kind string, id int) error {
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	if back, err := s.keepAfterAll(ctx, kind, id); err != nil || back {
		return err
	}
	var d arr.Details
	switch {
	case kind == kindFilm && s.radarr != nil:
		movies, err := s.managedMovies(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(movies, func(m arr.Movie) bool { return m.ID == id })
		if i < 0 {
			return ErrUnknownTitle
		}
		d = movies[i].Details
	case kind == kindShow && s.sonarr != nil:
		shows, err := s.managedShows(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == id })
		if i < 0 {
			return ErrUnknownTitle
		}
		d = shows[i].Details
	default:
		return ErrUnknownTitle
	}
	if s.keepsIn(kind, d) == "" {
		return ErrNowhereToKeep
	}
	// What the user keeps is found again for good, so a swap would be for nothing.
	if err := s.stopSwap(ctx, kind, id); err != nil && !errors.Is(err, ErrNothingToSwap) {
		return err
	}
	return s.store.AddKeep(ctx, s.key(ctx, kind, id), store.Keep{Kind: kind, ID: id, At: s.now()})
}

// keepsIn returns the name of the permanent library for a title, or "" without one.
func (s *Supervisor) keepsIn(kind string, d arr.Details) string {
	return matching(kind, d, s.cfg.Libraries.Permanent)
}

// keeping reports whether nothing of a title that is kept has been downloaded for good yet. Until it's
// handed over, any files are its streams.
func (s *Supervisor) keeping(ctx context.Context, keeps map[string]store.Keep, kind string, id int, files bool) bool {
	_, pending := keeps[s.key(ctx, kind, id)]
	return pending || !files
}

// Kept is about a title that Radarr or Sonarr has for good, so that its page has something to say once
// it isn't supervisarr's any more.
func (s *Supervisor) Kept(ctx context.Context, kind string, id int) (Details, error) {
	out := Details{Following: s.cfg.Watchlist.Follow, DryRun: s.cfg.DryRun, Kept: true, Streams: s.cfg.Watchlist.Mode == config.Stream}
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return out, err
	}
	var files bool
	var episodes []arr.Episode
	lacks := map[int]bool{}
	switch {
	case kind == kindFilm && s.radarr != nil:
		movies, err := s.radarr.Movies(ctx)
		i := slices.IndexFunc(movies, func(m arr.Movie) bool { return m.ID == id })
		if err != nil || i < 0 {
			return out, cmp.Or(err, ErrUnknownTitle)
		}
		m := movies[i]
		files, out.About, out.Runtime, out.Quality, out.Size, out.Idle = m.HasFile, m.Details, m.Runtime, arr.Called(m.File.Quality.Quality.Name, m.File.Name), m.Size, !m.Monitored
		switch out.State = Looking; {
		case m.HasFile:
			out.State = Ready
		case !m.IsAvailable:
			out.State, out.Upcoming = Unaired, s.release(m)
		}
	case kind == kindShow && s.sonarr != nil:
		shows, err := s.sonarr.Series(ctx)
		i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == id })
		if err != nil || i < 0 {
			return out, cmp.Or(err, ErrUnknownTitle)
		}
		files, out.About, out.Size, out.Idle = shows[i].Statistics.Files > 0, shows[i].Details, shows[i].Statistics.Size, !shows[i].Monitored
		out.Without = missing(shows[i])
		if episodes, err = s.sonarr.Episodes(ctx, id); err != nil {
			return out, err
		}
		w := s.wants(shows[i], episodes)
		out.Wants = &w
		missing, err := s.missing(ctx, shows[i], episodes)
		if err != nil {
			return out, err
		}
		out.Missing = len(missing)
		for _, e := range missing {
			lacks[e] = true
		}
	default:
		return out, ErrUnknownTitle
	}
	out.Kind, out.ID, out.Title, out.OnDisk = kind, id, out.About.Title, out.Size
	ctx = s.forTitle(ctx, kind, out.About)
	if out.Removing, err = s.beingRemoved(ctx, kind, id); err != nil {
		return out, err
	}
	if out.Follow, err = s.followed(ctx, kind, id, out.About); err != nil {
		return out, err
	}
	if s.cfg.Watchlist.Follow == config.FollowPreview {
		f, err := s.followRecord(ctx, kind, id, out.About)
		if err != nil {
			return out, err
		}
		out.Previewed = f != nil
	}
	out.Keeping = s.keeping(ctx, keeps, kind, id, files)
	if out.Streams && s.torrents != nil {
		past, err := s.pastOf(ctx, kind, id)
		if err != nil {
			return out, err
		}
		there := s.inTheirClient(forTheirs(ctx, true))
		for hash := range past.Downloads() {
			out.Frees = out.Frees || there(hash)
		}
	}
	if out.Waiting, err = s.waitingFor(ctx, kind, id, episodes); err != nil {
		return out, err
	}
	switch {
	case kind == kindShow:
		s.mapKept(&out, episodes, lacks)
	case len(out.Waiting) > 0 && !files:
		out.State = Coming
	case !files && out.State == Looking:
		out.Missing = 1
	}
	s.addSeen(ctx, &out)
	if out.Swap, err = s.swapState(ctx, kind, id); err != nil {
		return out, err
	}
	if out.Off, err = s.offState(ctx, kind, id); err != nil {
		return out, err
	}
	if out.Saving, err = s.savingState(ctx, kind, id); err != nil {
		return out, err
	}
	if files {
		out.Speaks = s.speaks(ctx, kind, id, out.About)
		if err := s.addFiles(ctx, &out, true); err != nil {
			return out, err
		}
	}
	out.Listing = s.listing(ctx, kind, out.About)
	out.Leaves = out.Listing == OffList
	if out.Saving != nil {
		out.KeepsIn = s.keepsIn(kind, out.About)
	}
	out.About = s.asPlexShows(ctx, kind, out.About)
	out.History, err = s.store.DecisionsAbout(ctx, kind, out.Title, recentDecisions)
	return out, err
}

// mapKept fills in the seasons of a show that Sonarr looks after.
func (s *Supervisor) mapKept(out *Details, episodes []arr.Episode, lacks map[int]bool) {
	coming := map[int]State{}
	for _, w := range out.Waiting {
		for _, e := range w.Episodes {
			if coming[e.ID] = Coming; w.Refused {
				coming[e.ID] = Stuck
			}
		}
	}
	slices.SortFunc(episodes, inOrder)
	for _, e := range episodes {
		if e.Season == 0 {
			continue
		}
		aired := e.Aired != nil && !e.Aired.After(s.now())
		if e.Aired != nil && !aired && (out.Upcoming == nil || e.Aired.Before(out.Upcoming.At)) {
			out.Upcoming = &Upcoming{At: *e.Aired, Season: e.Season, Episode: e.Number}
		}
		state := Skipped
		switch {
		case e.HasFile:
			state = Ready
		case coming[e.ID] != "":
			state = coming[e.ID]
		case !aired:
			state = Unaired
		case e.Monitored && !out.Idle:
			state = Looking
		case lacks[e.ID]:
			state = Deleted
		}
		if n := len(out.Seasons); n == 0 || out.Seasons[n-1].Number != e.Season {
			out.Seasons = append(out.Seasons, Season{Number: e.Season})
		}
		last := &out.Seasons[len(out.Seasons)-1]
		last.Episodes = append(last.Episodes, Episode{ID: e.ID, Number: e.Number, Title: e.Title, State: state, Aired: e.Aired, File: e.FileID})
	}
	out.State = Unaired
	for _, state := range []State{Stuck, Coming, Ready, Looking, Deleted, Skipped} {
		if out.Count(state) > 0 {
			out.State = state
			break
		}
	}
}

// Page is a title that Details or Kept has something to say about.
type Page struct {
	Kind  string
	ID    int
	Title string
}

// Pages returns every title that Radarr and Sonarr have, or those of the one that answers.
func (s *Supervisor) Pages(ctx context.Context) []Page {
	var films, shows []Page
	var both sync.WaitGroup
	if s.radarr != nil {
		both.Go(func() {
			movies, err := s.radarr.Movies(ctx)
			if err != nil {
				s.log.Debug("could not list the films", "err", err)
			}
			for _, m := range movies {
				films = append(films, Page{kindFilm, m.ID, m.Title})
			}
		})
	}
	if s.sonarr != nil {
		both.Go(func() {
			series, err := s.sonarr.Series(ctx)
			if err != nil {
				s.log.Debug("could not list the shows", "err", err)
			}
			for _, sh := range series {
				shows = append(shows, Page{kindShow, sh.ID, sh.Title})
			}
		})
	}
	both.Wait()
	return append(films, shows...)
}

// kept is a title that is to be kept, as either app has it.
type kept struct {
	arr.Details
	id       int
	managed  bool
	hasFiles bool
	profile  string
	client   *arr.Client
	keeper
}

// keeper is the part of keeping a title that Radarr and Sonarr do in their own ways.
type keeper interface {
	Move(ctx context.Context, id int, p arr.Placement, files bool) error
	Rescan(ctx context.Context, id int) error
	GetBest(ctx context.Context, id int) error
}

// keep moves the titles that the user asked to keep to their permanent libraries, and hands them over
// to Radarr and Sonarr, which then find the best release and later ones that are better. It takes them
// out of lib's managed ones.
func (s *Supervisor) keep(ctx context.Context, lib *library) error {
	if err := s.endSavings(ctx); err != nil {
		return err
	}
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return err
	}
	for key, k := range keeps {
		t, ok := s.toKeep(k, lib)
		if ok {
			ctx := s.forTitle(ctx, k.Kind, t.Details)
			if s.dry(ctx) && key != s.key(ctx, k.Kind, k.ID) {
				continue // asked for when the title was live, and done when it is again
			}
			if off, err := s.turningOff(ctx, k.Kind, k.ID); err != nil || off {
				continue
			}
			if swapping, err := s.swappingNow(ctx, k.Kind, k.ID); err != nil || len(swapping) > 0 {
				continue // it was called off, and is nearly done with
			}
			done, err := s.keepStill(ctx, key, k, t, lib)
			if err != nil {
				s.log.Error("could not keep a title, trying again later", "title", t.Title, "err", err)
			}
			if !done {
				continue
			}
		}
		if err := s.store.DropKeep(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// keepStill is keepOne, unless the user turned Keep off again since the pass started.
func (s *Supervisor) keepStill(ctx context.Context, key string, k store.Keep, t kept, lib *library) (done bool, err error) {
	s.offLock.Lock()
	defer s.offLock.Unlock()
	keeps, err := s.store.Keeps(ctx)
	if _, ok := keeps[key]; err != nil || !ok {
		return err == nil, err
	}
	if !s.dry(ctx) {
		if done, instead, err := s.saveCopy(ctx, key, k, t, lib); err != nil || !instead {
			return done, err
		}
	}
	return s.keepOne(ctx, key, k, t, lib)
}

func (s *Supervisor) toKeep(k store.Keep, lib *library) (kept, bool) {
	if k.Kind == kindFilm {
		for _, m := range lib.movies {
			if m.ID == k.ID {
				return kept{m.Details, m.ID, managed(m.Tags, lib.forMovies.Tag), m.HasFile, s.cfg.Radarr.KeepProfile, &s.radarr.Client, s.radarr}, true
			}
		}
		return kept{}, false
	}
	for _, sh := range lib.series {
		if sh.ID == k.ID {
			return kept{sh.Details, sh.ID, managed(sh.Tags, lib.forTV.Tag), sh.Statistics.Files > 0, s.cfg.Sonarr.KeepProfile, &s.sonarr.Client, s.sonarr}, true
		}
	}
	return kept{}, false
}

// keepOne takes a title one step further, and reports whether that was the last.
func (s *Supervisor) keepOne(ctx context.Context, key string, k store.Keep, t kept, lib *library) (done bool, err error) {
	streams := s.cfg.Watchlist.Mode == config.Stream
	if s.dry(ctx) && !t.managed {
		return true, nil // it was let go some other way
	}
	if t.managed {
		name := s.keepsIn(k.Kind, t.Details)
		if k.Kind == kindShow && !s.dry(ctx) {
			if err := s.noteGone(ctx, key, k, t); err != nil {
				return false, err
			}
		}
		if err := s.act(ctx, "keep", k.Kind, t.Title, "you asked to; goes in "+name, func() error { return s.move(ctx, k, t, lib, name, !streams) }); err != nil {
			return false, err
		}
		if s.dry(ctx) {
			return true, nil // and not when it goes live, by surprise
		}
		if k.Kind == kindShow {
			if err := s.wholeAgain(ctx, k.ID, nil); err != nil {
				s.log.Warn("could not get the rest of a pack", "title", t.Title, "err", err)
			}
		}
		letGo(k, lib)
		if streams {
			return false, t.Rescan(ctx, t.id)
		}
	} else if streams && t.hasFiles {
		if s.now().Sub(k.At) < letGoWithin {
			return false, t.Rescan(ctx, t.id)
		}
		s.log.Warn("its app still counts the streams, so it will only fetch something better; is the permanent library empty?", "title", t.Title)
	}
	if err := s.getBest(ctx, key, k, t); err != nil {
		return false, err
	}
	s.log.Info("handed over a title to keep", "title", t.Title)
	return true, nil
}

// move changes a title's folder and takes it out of supervisarr's hands. files moves its files along.
// Those of a stream stay until there are others, as moving them would download all of them, and the user can go on watching.
func (s *Supervisor) move(ctx context.Context, k store.Keep, t kept, lib *library, name string, files bool) error {
	root := s.folderOf(name)
	if root == "" {
		return fmt.Errorf("the folder of %q is not known", name)
	}
	p := arr.Placement{Root: root, Tag: lib.forMovies.Tag}
	if k.Kind == kindShow {
		p.Tag = lib.forTV.Tag
	}
	var err error
	if t.profile != "" {
		if p.Profile, err = t.client.QualityProfile(ctx, t.profile); err != nil {
			return err
		}
	}
	if !files {
		// Or a stream that is still on its way would be copied to the new folder.
		if err := s.forgetDownloads(ctx, k); err != nil {
			return err
		}
		if err := s.noteStreams(ctx, k, root); err != nil {
			return err
		}
	}
	return t.Move(ctx, t.id, p, files)
}

// forgetDownloads has Radarr or Sonarr stop watching what is on its way for a title.
func (s *Supervisor) forgetDownloads(ctx context.Context, k store.Keep) error {
	if k.Kind == kindFilm {
		queued, err := s.radarr.QueuedMovies(ctx)
		if d, ok := queued[k.ID]; err == nil && ok {
			err = s.radarr.ClearDownload(ctx, d.QueueID)
		}
		return err
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return err
	}
	cleared := map[string]bool{}
	for _, d := range queued {
		// Every episode of a pack has an entry, and clearing one clears them all.
		if d.Series != k.ID || d.Hash != "" && cleared[d.Hash] {
			continue
		}
		cleared[d.Hash] = true
		if err := s.sonarr.ClearDownload(ctx, d.QueueID); err != nil {
			return err
		}
	}
	return nil
}

// letGo takes a title out of the managed ones in lib. It stays in it, or it would be added again.
func letGo(k store.Keep, lib *library) {
	if k.Kind == kindFilm {
		for i := range lib.movies {
			if lib.movies[i].ID == k.ID {
				lib.movies[i].Tags = nil
			}
		}
		return
	}
	for i := range lib.series {
		if lib.series[i].ID == k.ID {
			lib.series[i].Tags = nil
		}
	}
}
