package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// KeptTitle is a title that supervisarr doesn't manage: one that Radarr or Sonarr looks after, or that is only in Plex.
type KeptTitle struct {
	Kind  string
	ID    int // 0 for one that is only in Plex
	Title string
	Added time.Time
	// State is Ready with a file, Coming with a download, Unaired before it's out, and Looking otherwise.
	State State
	// Next is when a movie comes out or the next episode airs, or nil.
	Next *time.Time
	// Missing is how many episodes a show lacks of those that Sonarr is to have.
	Missing int
	Files   int // episodes that are here
	Size    int64
	Quality string // of a film
	Library string // the one that it's in, or ""
	Genres  []string
	Score   float64
	// Watching is when an episode was last watched, of a show that has more of them. Only Plex knows.
	Watching time.Time
	// Finished means that the user watched the film, or the latest episode that is out.
	Finished bool
	Keeping  bool // the user asked to keep it, and nothing has been downloaded for good yet
	Idle     bool // its app doesn't look for it
	// OnlyPlex means that neither app has it.
	OnlyPlex bool
	Key      string // what the Plex server calls one that only it has
	Listing  Listing
	Lacks    []Speaks // the languages by season, as far as they were read
	Blank    Blank    // what is missing from a file that wasn't watched
}

// Has reports whether the title, or any episode of it, is in a state.
func (t KeptTitle) Has(state State) bool {
	switch state {
	case Ready:
		return t.State == Ready || t.Files > 0
	case Looking:
		return t.State == Looking || t.Missing > 0 && t.State != Coming
	}
	return t.State == state
}

// KeptTitles returns every title that isn't one of supervisarr's, with those that are only in Plex last. It may
// return some along with an error, as when only one of the apps answers.
func (s *Supervisor) KeptTitles(ctx context.Context) ([]KeptTitle, error) {
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return nil, err
	}
	var films, shows []KeptTitle
	var allFilms, allShows []arr.Details
	var filmsErr, showsErr error
	var both sync.WaitGroup
	if s.radarr != nil {
		both.Go(func() { films, allFilms, filmsErr = s.keptFilms(ctx, keeps) })
	}
	if s.sonarr != nil {
		both.Go(func() { shows, allShows, showsErr = s.keptShows(ctx, keeps) })
	}
	both.Wait()
	out := slices.Concat(films, shows)
	slices.SortStableFunc(out, func(a, b KeptTitle) int { return b.Added.Compare(a.Added) })
	only := s.onlyInPlex(ctx, map[string][]arr.Details{kindFilm: allFilms, kindShow: allShows}, map[string]bool{kindFilm: filmsErr == nil, kindShow: showsErr == nil})
	if filmsErr != nil {
		filmsErr = fmt.Errorf("radarr: %w", filmsErr)
	}
	if showsErr != nil {
		showsErr = fmt.Errorf("sonarr: %w", showsErr)
	}
	return append(out, only...), errors.Join(filmsErr, showsErr)
}

func (s *Supervisor) keptFilms(ctx context.Context, keeps map[string]store.Keep) (out []KeptTitle, all []arr.Details, err error) {
	tag, err := s.radarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return nil, nil, err
	}
	movies, err := s.radarr.Movies(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, m := range movies {
		all = append(all, m.Details)
	}
	movies = slices.DeleteFunc(movies, func(m arr.Movie) bool { return managed(m.Tags, tag) })
	var queued arr.Queue
	if slices.ContainsFunc(movies, func(m arr.Movie) bool { return !m.HasFile }) {
		if queued, err = s.radarr.QueuedMovies(ctx); err != nil {
			return nil, nil, err
		}
	}
	held := map[int][]plex.Held{}
	for _, h := range s.contents(ctx)[kindFilm] {
		if id, _ := h.IDs(); id != 0 {
			held[id] = append(held[id], h)
		}
	}
	for _, m := range movies {
		t := KeptTitle{Kind: kindFilm, ID: m.ID, Title: m.Title, Added: m.Added, State: Looking, Idle: !m.Monitored, Size: m.Size, Quality: arr.Called(m.File.Quality.Quality.Name, m.File.Name), Genres: sameNames(m.Genres), Score: float64(m.Score)}
		t.Listing, t.Lacks, t.Blank = s.listing(ctx, kindFilm, m.Details), s.lackingNow(kindFilm, m.ID), s.blankNow(kindFilm, m.ID)
		tick, err := s.store.Ticks(ctx, s.key(ctx, kindFilm, m.ID))
		if err != nil {
			return nil, nil, err
		}
		t.Finished = filmDone(tick[0], held[appID(kindFilm, m.Details)])
		t.Library = s.libraryOf(kindFilm, m.Details, m.Path, s.cfg.Libraries.Permanent)
		// Until it's handed over, any file is its stream.
		_, t.Keeping = keeps[s.key(s.forTitle(ctx, kindFilm, m.Details), kindFilm, m.ID)]
		switch {
		case m.HasFile:
			t.State = Ready
		case s.onItsWay(kindFilm, queued, m.ID):
			t.State = Coming
		case !m.IsAvailable:
			t.State = Unaired
			if u := s.release(m); u != nil {
				t.Next = &u.At
			}
		}
		out = append(out, t)
	}
	return out, all, nil
}

// onItsWay reports whether something is, that the user didn't just remove.
func (s *Supervisor) onItsWay(kind string, queued arr.Queue, id int) bool {
	d, ok := queued[id]
	return ok && !s.dealtWith(kind, d.Hash, s.now())
}

// missing is how many of the episodes that Sonarr is to have of a show aren't there.
func missing(sh arr.Series) int { return max(sh.Statistics.Wanted-sh.Statistics.Files, 0) }

func (s *Supervisor) keptShows(ctx context.Context, keeps map[string]store.Keep) (out []KeptTitle, all []arr.Details, err error) {
	tag, err := s.sonarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return nil, nil, err
	}
	shows, err := s.sonarr.Series(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, sh := range shows {
		all = append(all, sh.Details)
	}
	shows = slices.DeleteFunc(shows, func(sh arr.Series) bool { return managed(sh.Tags, tag) })
	watched := map[int]plex.Held{}
	for _, h := range s.contents(ctx)[kindShow] {
		if _, id := h.IDs(); id != 0 {
			watched[id] = h
		}
	}
	coming := map[int]bool{}
	if slices.ContainsFunc(shows, func(sh arr.Series) bool { return missing(sh) > 0 }) {
		queued, err := s.sonarr.QueuedEpisodes(ctx)
		if err != nil {
			return nil, nil, err
		}
		for id, d := range queued {
			coming[d.Series] = coming[d.Series] || s.onItsWay(kindShow, queued, id)
		}
	}
	for _, sh := range shows {
		t := KeptTitle{Kind: kindShow, ID: sh.ID, Title: sh.Title, Added: sh.Added, State: Unaired, Missing: missing(sh), Files: sh.Statistics.Files, Size: sh.Statistics.Size, Idle: !sh.Monitored, Genres: sameNames(sh.Genres), Score: float64(sh.Score)}
		h := watched[appID(kindShow, sh.Details)]
		t.Score = cmp.Or(h.AnyScore(), t.Score)
		t.Listing, t.Lacks, t.Blank = s.listing(ctx, kindShow, sh.Details), s.lackingNow(kindShow, sh.ID), s.blankNow(kindShow, sh.ID)
		t.Finished = s.isDone(sh.ID)
		t.Library = s.libraryOf(kindShow, sh.Details, sh.Path, s.cfg.Libraries.Permanent)
		if h.Viewed > 0 && h.Viewed < h.Episodes {
			t.Watching = time.Unix(h.LastViewed, 0)
		}
		_, t.Keeping = keeps[s.key(s.forTitle(ctx, kindShow, sh.Details), kindShow, sh.ID)]
		if at := sh.NextAiring; at != nil && at.After(s.now()) {
			t.Next = at
		}
		switch {
		case coming[sh.ID]:
			t.State = Coming
		case sh.Statistics.Files > 0:
			t.State = Ready
		case t.Missing > 0:
			t.State = Looking
		}
		out = append(out, t)
	}
	return out, all, nil
}

const (
	// plexEvery is how often Plex is asked for everything it has, which can be a lot.
	plexEvery = 10 * time.Minute
	// plexTakes is how long the page waits for that, when there is nothing from before to show.
	plexTakes = 5 * time.Second
	// plexAnswers is how long Plex has to answer.
	plexAnswers = 5 * time.Minute
)

// inPlex is what the server had at some time, by kind.
type inPlex struct {
	at  time.Time
	has map[string][]plex.Held
	in  map[string]string // the name of the library that each is in, by its key
}

// asking is a look at everything that Plex has.
type asking struct {
	done, late chan struct{} // late is closed once nobody waits for it any longer
}

// contents returns everything on the Plex server, or what there was at the last look while Plex is asked again.
func (s *Supervisor) contents(ctx context.Context) map[string][]plex.Held {
	s.mu.Lock()
	last := s.onServer
	if s.cfg.Plex.URL == "" || !last.at.IsZero() && s.now().Sub(last.at) < plexEvery {
		s.mu.Unlock()
		return last.has
	}
	now := s.asking
	if now == nil {
		now = &asking{make(chan struct{}), make(chan struct{})}
		time.AfterFunc(plexTakes, func() { close(now.late) })
		s.asking = now
		go s.askPlex(context.WithoutCancel(ctx), last, s.now(), now.done)
	}
	s.mu.Unlock()
	if last.has != nil {
		return last.has
	}
	select {
	case <-now.done:
	case <-now.late:
	case <-ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.onServer.has
}

// askPlex reads everything on the Plex server, as of at. It goes on when whoever asked has left, as the next one needs it too.
func (s *Supervisor) askPlex(ctx context.Context, last inPlex, at time.Time, done chan struct{}) {
	defer close(done)
	ctx, cancel := context.WithTimeout(ctx, plexAnswers)
	defer cancel()
	now := inPlex{at: at, has: map[string][]plex.Held{}, in: map[string]string{}}
	server := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token)
	libraries, err := server.Libraries(ctx)
	for _, l := range libraries {
		kind := map[string]string{plex.Movie: kindFilm, plex.Show: kindShow}[l.Type]
		if kind == "" || err != nil {
			continue
		}
		var held []plex.Held
		held, err = server.Contents(ctx, l)
		now.has[kind] = append(now.has[kind], held...)
		for _, h := range held {
			now.in[h.RatingKey] = l.Title
		}
	}
	if err != nil {
		s.log.Warn("could not list what Plex has", "err", err)
		now.has, now.in = last.has, last.in // and it isn't asked again right away
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onServer, s.asking = now, nil
}

// PlexPoster returns the poster of a title on the Plex server, by what the server calls it.
func (s *Supervisor) PlexPoster(ctx context.Context, key string) ([]byte, error) {
	for _, held := range s.contents(ctx) {
		if i := slices.IndexFunc(held, func(h plex.Held) bool { return h.RatingKey == key }); i >= 0 {
			return plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token).OwnPoster(ctx, held[i].Thumb)
		}
	}
	return nil, ErrUnknownTitle
}

func tagNames(tags []plex.Tag) []string { return plex.About{Genres: tags}.GenreNames() }

// asPlexShows returns what the page says about a title: who it's suitable for by the user's own libraries, which know
// their country, and TMDB's score of a show, as Sonarr has one that isn't. What Plex doesn't have stays as it is.
func (s *Supervisor) asPlexShows(ctx context.Context, kind string, d arr.Details) arr.Details {
	id := appID(kind, d)
	if id == 0 {
		return d
	}
	for _, h := range s.contents(ctx)[kind] {
		tmdb, tvdb := h.IDs()
		if kind == kindFilm && tmdb != id || kind == kindShow && tvdb != id {
			continue
		}
		d.Certification = cmp.Or(h.Suits(), d.Certification)
		if kind == kindShow {
			d.Score = cmp.Or(arr.Score(h.AnyScore()), d.Score)
		}
		return d
	}
	return d
}

// SeenFilms is when each film on the Plex server was last watched, by its TMDB ID. It goes by what KeptTitles read.
func (s *Supervisor) SeenFilms(ctx context.Context) map[int]time.Time {
	out := map[int]time.Time{}
	for _, h := range s.contents(ctx)[kindFilm] {
		if id, _ := h.IDs(); id != 0 && h.Views > 0 {
			out[id] = time.Unix(h.LastViewed, 0)
		}
	}
	return out
}

// onlyInPlex returns what Plex has of the kinds that are known, and the apps don't.
func (s *Supervisor) onlyInPlex(ctx context.Context, theirs map[string][]arr.Details, known map[string]bool) []KeptTitle {
	has := s.contents(ctx)
	s.mu.Lock()
	in := s.onServer.in
	s.mu.Unlock()
	libraries := s.libraryNames()
	var out []KeptTitle
	for _, kind := range []string{kindFilm, kindShow} {
		if !known[kind] {
			continue
		}
		ids, names, seen := map[int]bool{}, map[string]bool{}, map[string]bool{}
		for _, d := range theirs[kind] {
			ids[appID(kind, d)], names[plain(d.Title)] = true, true
		}
		for _, h := range has[kind] {
			tmdb, tvdb := h.IDs()
			id := tmdb
			if kind == kindShow {
				id = tvdb
			}
			name := fmt.Sprintf("%s %d", plain(h.Title), h.Year)
			if !h.Playable() || seen[name] || id != 0 && ids[id] || id == 0 && names[plain(h.Title)] {
				continue
			}
			seen[name] = true
			t := KeptTitle{Kind: kind, Title: h.Title, State: Ready, OnlyPlex: true, Key: h.RatingKey, Genres: sameNames(tagNames(h.Genres)), Score: h.AnyScore()}
			if i := slices.IndexFunc(libraries, func(name string) bool { return strings.EqualFold(name, in[h.RatingKey]) }); i >= 0 {
				t.Library = libraries[i]
			}
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b KeptTitle) int { return cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) })
	return out
}
