package supervisor

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

const (
	feedEvery   = 24 * time.Hour
	feedRetry   = time.Hour
	feedTimeout = 30 * time.Minute
	// feedVersion goes up when a feed has something new, so that an older one is made again at once.
	feedVersion = 6
	// readAgain is when what was read about a title is out of date.
	readAgain = 30 * 24 * time.Hour
	// learnFrom is how far back watch history says something about taste.
	learnFrom = 2 * 365 * 24 * time.Hour
	// Reading about a title takes a request, so only the ones that count the most are read about.
	// Films and shows have half of maxLiked each, and what one leaves the other can have, as hours of shows would
	// otherwise leave no room for films.
	maxLiked    = 120
	maxMeasured = 90
	maxListed   = 30
	maxKept     = 150
	maxDisliked = 20
	// Titles by the same people are asked for by fewer, as each takes two requests more. They come on
	// top of maxLikely, and count half as much as similar ones.
	maxAsked       = 25
	maxFromCredits = 100
	creditStrength = 0.5
	// backStrength is for a title that lists a favourite as similar, when the favourite doesn't list it.
	backStrength = 0.5
	creditPause  = 250 * time.Millisecond
	maxLibrary   = 150
	// likedMost is what a show counts for at the most, as more hours say ever less. It starts from those of a film.
	likedMost    = 2.2
	filmHours    = 2
	usualEpisode = 45 * time.Minute // when Plex doesn't say
	// justStarted is how much a title counts for that was left right after the start, next to one that was finished.
	justStarted = 0.4
	// A show was dropped if it was left for for_you.dropped_after_days after so few episodes, and wasn't liked by then.
	episodesTried = 3
	// likeListed is for a title on the watchlist, which is under what any that was watched in learnFrom counts for.
	likeListed = 0.25
	// likeKept is for one that the user has for good and hasn't watched. All of them count for at most keptShare of
	// what was watched, or of fewWatched, as there can be hundreds.
	likeKept   = 0.2
	keptShare  = 0.5
	fewWatched = 5
	// forgotten is when a title that was suggested in vain can come back.
	forgotten = feed.IgnoredAfter + 60*24*time.Hour
	// seriesRounds is how often films of the series that are suggested are looked for.
	seriesRounds = 3
	// Candidates are read about too: the likeliest, and those on Plex's own shelves.
	maxLikely  = 600
	maxShelves = 12
	perShelf   = 15
	// perGenre is how many are read of each shelf of a genre.
	perGenre = 30
	// onList is how many are read of a shelf of titles that aren't out yet.
	onList = 100
	// readNew is when what was read about a title is out of date that came out within newlyOut, or hasn't yet.
	readNew  = 7 * 24 * time.Hour
	newlyOut = 90 * 24 * time.Hour
)

const (
	// feedFirst is how many titles a row has before it grows, and feedLongest how many it can grow to.
	feedFirst   = 18
	feedLongest = 40
	// feedSeen is how many of a row count as seen. Few look at the ones after that.
	feedSeen = 12
)

// ForYou is the feed of suggestions.
type ForYou struct {
	DryRun  bool
	Limits  Limits
	Streams bool // whether titles are streamed, and not downloaded
	Rows    []feed.Row
	Genres  []string          // what it can be filtered by
	Genre   string            // the one that it's filtered by, or ""
	NotLive map[feed.Key]bool // the suggestions that watchlist.only leaves out
	At      time.Time         // zero until there is one
	Err     error             // why the latest try at a new one failed
}

type savedFeed struct {
	Version int
	Rows    []feed.Row
	Genres  []feed.Genre
	// Shown is when each title was first suggested, by its kind and ID.
	Shown map[string]time.Time
}

// ForYouOn reports whether there is a feed at all.
func (s *Supervisor) ForYouOn() bool { return s.cfg.ForYou.Enabled }

// ForYou returns the latest feed, without what was marked since, and with only titles of a genre
// unless it's "" or not one of the feed's. It reads only the database.
func (s *Supervisor) ForYou(ctx context.Context, genre string) (ForYou, error) {
	out := ForYou{DryRun: s.cfg.DryRun, Limits: s.limits(), Streams: s.cfg.Watchlist.Mode == config.Stream}
	s.mu.Lock()
	out.Err = s.feedErr
	s.mu.Unlock()
	saved, at, err := s.savedFeed(ctx)
	if err != nil {
		return out, err
	}
	out.At = at
	marked, err := s.marked(ctx)
	if err != nil {
		return out, err
	}
	out.NotLive = map[feed.Key]bool{}
	out.Rows = unmarked(saved.Rows, marked, at)
	for _, g := range saved.Genres {
		if strings.EqualFold(g.Name, genre) {
			out.Rows, out.Genre = unmarked(g.Rows, marked, at), g.Name
		}
		out.Genres = append(out.Genres, g.Name)
	}
	for _, row := range out.Rows {
		for _, p := range row.Picks {
			if !out.Limits.On || p.Ready {
				continue
			}
			tmdb, tvdb, err := s.knownIDs(ctx, p.ID)
			if err != nil {
				return out, err
			}
			if s.leftOut(s.forTitle(ctx, p.Kind, arr.Details{Title: p.Name, TMDB: tmdb, TVDB: tvdb})) {
				out.NotLive[p.Key] = true
			}
		}
	}
	return out, nil
}

// unmarked returns the rows as they are shown, without what was marked and what that leaves empty.
func unmarked(rows []feed.Row, marked map[feed.Key]store.Marked, made time.Time) []feed.Row {
	var out []feed.Row
	for _, row := range rows {
		row.Picks = slices.DeleteFunc(row.Picks, func(p feed.Pick) bool {
			m, ok := marked[p.Key]
			switch {
			case !ok:
				return false
			case p.Again: // what was marked before is why it's there
				return m.Mark == store.NotInterested || m.Mark != store.Had && !m.At.Before(made.Truncate(time.Second))
			}
			return !p.Ready || turnedDown(m.Mark)
		})
		if len(row.Picks) > 0 {
			out = append(out, row)
		}
	}
	return out
}

// knownIDs is plexIDs without asking Plex: making the feed read about every title that is in it.
func (s *Supervisor) knownIDs(ctx context.Context, id string) (tmdb, tvdb int, err error) {
	tmdb, tvdb, ok, err := s.store.PlexIDs(ctx, id)
	if ok || err != nil {
		return tmdb, tvdb, err
	}
	body, err := s.store.Cached(ctx, aboutKey(id), time.Time{})
	if err != nil || body == nil {
		return 0, 0, err
	}
	var a plex.About
	err = json.Unmarshal(body, &a)
	tmdb, tvdb = a.IDs()
	return tmdb, tvdb, err
}

func aboutKey(id string) string { return "about " + id }

// turnedDown reports whether a mark says that the user doesn't want a title that they have.
func turnedDown(m store.Mark) bool { return m == store.Seen || m == store.NotInterested }

// all returns every row, with those for the genres.
func (f savedFeed) all() []feed.Row {
	out := slices.Clone(f.Rows)
	for _, g := range f.Genres {
		out = append(out, g.Rows...)
	}
	return out
}

func (s *Supervisor) savedFeed(ctx context.Context) (savedFeed, time.Time, error) {
	var saved savedFeed
	body, at, err := s.store.Feed(ctx)
	if err != nil || body == nil {
		return saved, at, err
	}
	err = json.Unmarshal(body, &saved)
	return saved, at, err
}

func (s *Supervisor) marked(ctx context.Context) (map[feed.Key]store.Marked, error) {
	marks, err := s.store.Marks(ctx)
	out := map[feed.Key]store.Marked{}
	for _, m := range marks {
		out[feed.Key{Kind: m.Kind, ID: m.ID}] = m
	}
	return out, err
}

// suggested returns a title of the latest feed and the row it's in. Only those can be added or skipped.
func (s *Supervisor) suggested(ctx context.Context, kind, id string) (feed.Pick, string, error) {
	saved, _, err := s.savedFeed(ctx)
	if err != nil {
		return feed.Pick{}, "", err
	}
	for _, row := range saved.all() {
		for _, p := range row.Picks {
			if p.Key == (feed.Key{Kind: kind, ID: id}) {
				return p, row.Heading, nil
			}
		}
	}
	return feed.Pick{}, "", ErrUnknownTitle
}

// AddSuggested puts a suggested title on the Plex watchlist, for the next pass to add.
func (s *Supervisor) AddSuggested(ctx context.Context, kind, id string) error {
	t, row, err := s.suggested(ctx, kind, id)
	if err != nil {
		return err
	}
	if s.limits().On {
		tmdb, tvdb, err := s.plexIDs(ctx, t.ID)
		if err != nil {
			return err
		}
		if ctx, err = s.picked(ctx, kind, arr.Details{Title: t.Name, TMDB: tmdb, TVDB: tvdb}); err != nil {
			return err
		}
	}
	if err := s.act(ctx, "request", kind, t.Name, "picked from For You", func() error { return s.plex.AddToWatchlist(ctx, t.ID) }); err != nil {
		return err
	}
	if s.cfg.DryRun {
		return ErrDryRun // it stays in the feed, as it isn't on the watchlist
	}
	if row == feed.WatchAgain && kind == kindShow {
		if _, tvdb, err := s.plexIDs(ctx, t.ID); err != nil {
			return err
		} else if err := s.store.SetSearched(ctx, restartKey(tvdb), s.now()); err != nil {
			return err
		}
	}
	return s.mark(ctx, t.Title, store.Added)
}

// Dismiss hides a suggested title for good. One that is NotInterested also counts against titles
// like it in the next feed. What was watched goes to SeeTitle.
func (s *Supervisor) Dismiss(ctx context.Context, kind, id string, why store.Mark) error {
	t, _, err := s.suggested(ctx, kind, id)
	if err != nil {
		return err
	}
	return s.mark(ctx, t.Title, why)
}

func (s *Supervisor) mark(ctx context.Context, t feed.Title, why store.Mark) error {
	return s.store.SetMark(ctx, store.Marked{Kind: t.Kind, ID: t.ID, Title: t.Name, Year: t.Year, Mark: why, At: s.now()})
}

// SuggestedPoster returns the poster of a suggested title.
func (s *Supervisor) SuggestedPoster(ctx context.Context, kind, id string) ([]byte, error) {
	t, _, err := s.suggested(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	return s.plex.Poster(ctx, t.Poster)
}

// KeepForYou makes a new feed every day until ctx ends. It runs beside the passes, so that neither
// waits for the other.
func (s *Supervisor) KeepForYou(ctx context.Context) {
	if !s.ForYouOn() {
		return
	}
	for {
		saved, at, err := s.savedFeed(ctx)
		if saved.Version < feedVersion {
			at = time.Time{}
		}
		wait := at.Add(feedEvery).Sub(s.now())
		if err == nil && wait <= 0 {
			wait = feedEvery
			err = s.RefreshForYou(ctx)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.log.Error("could not make a new For You feed", "err", err)
			wait = feedRetry
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// RefreshForYou makes a new feed. If anything can't be read the last one stays, as a feed that
// doesn't know everything would suggest what the user has seen.
func (s *Supervisor) RefreshForYou(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, feedTimeout)
	defer cancel()
	made, err := s.newFeed(ctx)
	if err == nil {
		var body []byte
		if body, err = json.Marshal(made); err == nil {
			err = s.store.SaveFeed(ctx, body, s.now())
		}
	}
	s.mu.Lock()
	s.feedErr = err
	s.mu.Unlock()
	if err == nil {
		s.log.Info("made a new For You feed", "rows", len(made.Rows))
	}
	return err
}

func (s *Supervisor) newFeed(ctx context.Context) (savedFeed, error) {
	var out savedFeed
	if err := s.store.DropCached(ctx, s.now().Add(-readAgain)); err != nil {
		return out, err
	}
	last, _, err := s.savedFeed(ctx)
	if err != nil {
		return out, err
	}
	marks, err := s.store.Marks(ctx)
	if err != nil {
		return out, err
	}
	l, err := s.newLearner(ctx, marks)
	if err != nil {
		return out, err
	}
	if err := l.learn(ctx); err != nil {
		return out, err
	}
	if err := l.fromAccount(ctx); err != nil {
		return out, err
	}
	if err := s.store.Remember(ctx, l.had()); err != nil {
		return out, err
	}
	l.noteHistory(ctx)
	in, err := l.input(ctx)
	if err != nil {
		return out, err
	}
	out.Shown = map[string]time.Time{}
	for key, at := range last.Shown {
		if s.now().Sub(at) < forgotten {
			out.Shown[key] = at
			kind, id, _ := strings.Cut(key, " ")
			in.Shown[feed.Key{Kind: kind, ID: id}] = at
		}
	}
	if err := l.again(ctx, &in); err != nil {
		return out, err
	}
	made, err := l.build(ctx, &in)
	if err != nil {
		return out, err
	}
	if made, err = l.withoutSeen(ctx, &in, made); err != nil {
		return out, err
	}
	out.Version, out.Rows, out.Genres = feedVersion, made.Rows, made.Genres
	for _, row := range out.all() {
		for i := range row.Picks {
			row.Picks[i].People = nil // only the ranking needs them
		}
	}
	for _, row := range out.Rows {
		for i, p := range row.Picks {
			key := p.Kind + " " + p.ID
			if _, ok := out.Shown[key]; !ok && i < feedSeen && !p.Released.After(s.now()) {
				out.Shown[key] = s.now()
			}
		}
	}
	return out, nil
}

// has reports whether there is an app for a kind of title.
func (s *Supervisor) has(kind string) bool {
	return kind == kindFilm && s.radarr != nil || kind == kindShow && s.sonarr != nil
}

// kindOf returns the kind of a type that Plex names.
func kindOf(plexType string) string {
	switch plexType {
	case plex.Movie:
		return kindFilm
	case plex.Show:
		return kindShow
	}
	return ""
}

// cached returns what was read under key in the last month, or reads it.
// retried reads something again after a moment if it fails. A feed takes hundreds of reads, and one
// that fails would lose them all.
func retried[T any](ctx context.Context, s *Supervisor, read func() (T, error)) (T, error) {
	out, err := read()
	for _, wait := range []time.Duration{2 * time.Second, 5 * time.Second} {
		var status *plex.StatusError
		refused := errors.As(err, &status) && status.Code < http.StatusInternalServerError && status.Code != http.StatusTooManyRequests
		if err == nil || refused || errors.Is(err, plex.ErrUnknown) || ctx.Err() != nil || s.sleep(ctx, wait) != nil {
			break
		}
		out, err = read()
	}
	return out, err
}

func cached[T any](ctx context.Context, s *Supervisor, key string, read func() (T, error)) (T, error) {
	return cachedFor(ctx, s, key, readAgain, read)
}

func cachedFor[T any](ctx context.Context, s *Supervisor, key string, long time.Duration, read func() (T, error)) (T, error) {
	var out T
	body, err := s.store.Cached(ctx, key, s.now().Add(-long))
	if err != nil {
		return out, err
	}
	if body != nil && json.Unmarshal(body, &out) == nil {
		return out, nil
	}
	if out, err = retried(ctx, s, read); err != nil {
		return out, err
	}
	if body, err = json.Marshal(out); err != nil {
		return out, err
	}
	return out, s.store.Cache(ctx, key, body, s.now())
}

// about reads about a title. One that plex.tv doesn't know has no name.
func (s *Supervisor) about(ctx context.Context, id string) (plex.About, error) {
	read := func() (plex.About, error) {
		a, err := s.catalogue.About(ctx, id)
		if errors.Is(err, plex.ErrUnknown) {
			err = nil
		}
		return a, err
	}
	long := readAgain
	if body, err := s.store.Cached(ctx, aboutKey(id), time.Time{}); err != nil {
		return plex.About{}, err
	} else if !bytes.Contains(body, []byte(`"contentRating"`)) {
		long = -time.Minute // never, as an older version kept it without who it's for
	}
	a, err := cachedFor(ctx, s, aboutKey(id), long, read)
	if err != nil || a.Date().Before(s.now().Add(-newlyOut)) {
		return a, err
	}
	// Its date and rating may still change.
	return cachedFor(ctx, s, aboutKey(id), readNew, read)
}

// owned is a title in Radarr or Sonarr, or in a library without Plex's own ID.
type owned struct {
	kind string
	id   int // TMDB's for a film and TVDB's for a show
}

// viewing is what is known about how much the user liked a title.
type viewing struct {
	name     string
	year     int
	at       time.Time
	episodes map[spot]bool // of a show, from the history
	done     map[spot]bool // and from the account, or marked as watched here
	viewed   int           // episodes, from the library
	views    int           // of a film
	all      bool          // every episode that the library has was watched
	out      int           // episodes, or 0 when that isn't known
	each     time.Duration // how long an episode is
	part     float64       // how far into a film that wasn't finished
	watched  bool
	played   bool // and not only ticked as watched
	marked   bool // as watched, here
	rating   float64
}

// like is how much watching or rating a title says that the user liked it, or 0 when it says nothing.
func (v viewing) like(kind string, now time.Time, taste config.ForYou) float64 {
	watched := v.depth(kind, now, taste)
	switch {
	case v.rating >= 8:
		return max(watched, 1) + 0.5
	case v.rating >= 6:
		return max(watched, 1)
	case v.rating >= 5:
		return 0.3
	case v.rating > 0:
		return -1
	}
	return watched
}

// depth goes by how much of a title was watched and how long that took, and not by whether it was played here or
// ticked as watched, which is for what was seen elsewhere.
func (v viewing) depth(kind string, now time.Time, taste config.ForYou) float64 {
	// Without a date nobody knows whether it was left.
	left := taste.DroppedAfterDays > 0 && !v.at.IsZero() && now.Sub(v.at) > time.Duration(taste.DroppedAfterDays)*24*time.Hour
	if kind == kindFilm {
		switch {
		case v.views > 1:
			return 1.3
		case v.watched || v.part == 0:
			return 1
		}
		return v.part * goneOn(v.part, left)
	}
	n := v.count()
	share, liked := 1.0, 1.0
	if v.out > 0 && !v.finished(v.out) {
		share = float64(n) / float64(v.out)
	}
	if share < 1 || v.out == 0 && !v.all {
		enough := taste.LikedAfter
		if v.out > 0 {
			enough = min(enough, (v.out+1)/2) // as a short show has few to go by
		}
		if liked = min(float64(n)/float64(enough), 1); liked < 1 && n <= episodesTried && left {
			return 0
		}
	}
	each := v.each
	if each <= 0 {
		each = usualEpisode
	}
	films := (time.Duration(n) * each).Hours() / filmHours
	effort := min(1+math.Log2(max(films, 1))/4, likedMost)
	return liked * goneOn(share, left) * effort
}

// goneOn is how much getting that far into a title says. Whoever still watches it may well finish it.
func goneOn(share float64, left bool) float64 {
	says := justStarted + (1-justStarted)*share
	if !left {
		says = (says + 1) / 2
	}
	return says
}

// learner gathers what the user watched, rated, has and wants.
type learner struct {
	*Supervisor
	marks  []store.Marked
	seen   map[feed.Key]*viewing
	wanted map[feed.Key]int  // the place of each title on the watchlist
	held   map[feed.Key]bool // what is in a library and can be played
	owned  map[owned]bool
	kept   map[feed.Key]bool // what is in a library for good
	// ids is what TMDB or TVDB calls each title, and apps what its app does.
	ids, apps map[feed.Key]int
	details   map[feed.Key]arr.Details
	unplayed  map[string]store.Unplayed
	// quick is for a page that somebody waits for, which reads nothing from plex.tv but has the history from the start.
	quick bool
}

func (s *Supervisor) newLearner(ctx context.Context, marks []store.Marked) (*learner, error) {
	unplayed, err := s.store.Unplayed(ctx)
	return &learner{
		Supervisor: s, marks: marks, seen: map[feed.Key]*viewing{}, wanted: map[feed.Key]int{}, held: map[feed.Key]bool{}, owned: map[owned]bool{},
		kept: map[feed.Key]bool{}, ids: map[feed.Key]int{}, apps: map[feed.Key]int{}, details: map[feed.Key]arr.Details{}, unplayed: unplayed,
	}, err
}

// taken is what was taken back of a title.
func (l *learner) taken(ctx context.Context, key feed.Key) (store.Unplayed, error) {
	if len(l.unplayed) == 0 {
		return nil, nil
	}
	id, err := l.idOf(ctx, key)
	return l.unplayed[playedAs(key.Kind, id, key.ID)], err
}

// idOf returns what TMDB calls a film or TVDB a show, or 0 when that isn't known.
func (l *learner) idOf(ctx context.Context, key feed.Key) (int, error) {
	if id, ok := l.ids[key]; ok {
		return id, nil
	}
	id, tvdb, err := l.knownIDs(ctx, key.ID)
	if key.Kind == kindShow {
		id = tvdb
	}
	if err == nil {
		l.ids[key] = id
	}
	return id, err
}

// playedAs is what a title is called when what was played of it is taken back.
func playedAs(kind string, id int, plexID string) string {
	if id == 0 {
		return kind + " plex " + plexID
	}
	return fmt.Sprintf("%s %d", kind, id)
}

func (l *learner) learn(ctx context.Context) error {
	if l.cfg.Plex.URL != "" {
		if err := l.fromServer(ctx); err != nil {
			return fmt.Errorf("read what was watched from Plex: %w", err)
		}
	}
	items, err := retried(ctx, l.Supervisor, func() ([]plex.Item, error) { return l.plex.Watchlist(ctx) })
	if err != nil {
		return fmt.Errorf("read the watchlist: %w", err)
	}
	for i, item := range items {
		if kind := kindOf(item.Type); kind != "" {
			l.view(kind, item.RatingKey, item.Title, item.Year)
			l.wanted[feed.Key{Kind: kind, ID: item.RatingKey}] = i
		}
	}
	// These include what the user deleted.
	if l.radarr != nil {
		movies, err := l.radarr.Movies(ctx)
		if err != nil {
			return fmt.Errorf("radarr: %w", err)
		}
		for _, m := range movies {
			l.owned[owned{kindFilm, m.TMDB}] = true
		}
	}
	if l.sonarr != nil {
		series, err := l.sonarr.Series(ctx)
		if err != nil {
			return fmt.Errorf("sonarr: %w", err)
		}
		for _, x := range series {
			l.owned[owned{kindShow, x.TVDB}] = true
		}
	}
	return nil
}

func (l *learner) view(kind, id, name string, year int) *viewing {
	key := feed.Key{Kind: kind, ID: id}
	if l.seen[key] == nil {
		l.seen[key] = &viewing{name: name, year: year, episodes: map[spot]bool{}, done: map[spot]bool{}}
	}
	return l.seen[key]
}

func (l *learner) fromServer(ctx context.Context) error {
	server := plex.New(l.cfg.Plex.URL, l.cfg.Plex.Token)
	libraries, err := retried(ctx, l.Supervisor, func() ([]plex.Library, error) { return server.Libraries(ctx) })
	if err != nil {
		return err
	}
	byKey := map[string]string{}
	shows := map[string]*viewing{} // by their key on the server
	for _, lib := range libraries {
		kind := kindOf(lib.Type)
		if kind == "" {
			continue
		}
		held, err := retried(ctx, l.Supervisor, func() ([]plex.Held, error) { return server.Contents(ctx, lib) })
		if err != nil {
			return err
		}
		for _, h := range held {
			tmdb, tvdb := h.IDs()
			if kind == kindShow {
				tmdb = tvdb
			}
			l.owned[owned{kind, tmdb}] = true
			id := h.PlexID()
			if id == "" {
				if id, err = l.named(ctx, kind, h.Title, h.Year); err != nil {
					return err
				}
			}
			if id == "" {
				continue
			}
			byKey[h.RatingKey] = id
			l.ids[feed.Key{Kind: kind, ID: id}] = tmdb
			taken, err := l.taken(ctx, feed.Key{Kind: kind, ID: id})
			if err != nil {
				return err
			}
			if kind == kindFilm && h.Views > 0 && !taken.Counts(store.Spot{}, time.Unix(h.LastViewed, 0)) {
				h.Views, h.LastViewed = 0, 0 // Plex is still to hear of it
			}
			if h.Playable() {
				l.held[feed.Key{Kind: kind, ID: id}] = true
				if !slices.ContainsFunc(l.cfg.Libraries.Temporary, func(x config.Library) bool { return x.Name == lib.Title }) {
					l.kept[feed.Key{Kind: kind, ID: id}] = true
				}
			}
			v := l.view(kind, id, h.Title, h.Year)
			v.views = max(v.views, h.Views)
			v.watched = v.watched || h.Views > 0 || h.Viewed > 0
			v.viewed = max(v.viewed, h.Viewed)
			v.part = max(v.part, h.Part())
			v.all = v.all || h.Episodes > 0 && h.Viewed >= h.Episodes
			v.rating = max(v.rating, h.Rating)
			if last := max(h.LastViewed, h.LastRated); last > 0 && time.Unix(last, 0).After(v.at) {
				v.at = time.Unix(last, 0)
			}
			if kind == kindShow && h.Viewed > 0 {
				shows[h.RatingKey] = v
			}
		}
	}
	since := l.now().Add(-learnFrom)
	if l.quick {
		since = time.Time{}
	}
	history, err := retried(ctx, l.Supervisor, func() ([]plex.Watched, error) { return server.History(ctx, since) })
	if err != nil {
		return err
	}
	for _, w := range history {
		kind := kindShow
		if w.Type == plex.Movie {
			kind = kindFilm
		}
		id := byKey[w.RatingKey]
		if id == "" {
			// Its file was deleted, so the server only has the name left.
			if id, err = l.named(ctx, kind, w.Title, w.Year); err != nil {
				return err
			}
		}
		if id == "" {
			if !l.quick {
				continue
			}
			id = nameless + plain(w.Title) + " " + strconv.Itoa(w.Year)
		}
		taken, err := l.taken(ctx, feed.Key{Kind: kind, ID: id})
		if err != nil {
			return err
		}
		if !taken.Counts(store.Spot{w.Season, w.Number}, w.At) {
			continue
		}
		v := l.view(kind, id, w.Title, w.Year)
		v.watched, v.played = true, true
		v.episodes[spot{w.Season, w.Number}] = true
		if w.At.After(v.at) {
			v.at = w.At
		}
	}
	l.date(ctx, server, shows)
	return nil
}

// date finds when shows were watched that have no date. Plex only dates the episodes of one that was ticked as a whole.
func (l *learner) date(ctx context.Context, server *plex.Client, shows map[string]*viewing) {
	for _, key := range slices.Sorted(maps.Keys(shows)) {
		v := shows[key]
		if l.quick || !v.at.IsZero() {
			continue
		}
		episodes, err := server.HeldEpisodes(ctx, key)
		if err != nil {
			// The others would most likely fail too, and the feed can do without.
			l.log.Warn("could not read when a show was watched", "err", err)
			return
		}
		for _, e := range episodes {
			if at := time.Unix(e.LastViewed, 0); e.LastViewed > 0 && at.After(v.at) {
				v.at = at
			}
		}
	}
}

// named returns the ID of a title by its name, which has to be the same, or "". A wrong match would
// teach the wrong taste.
func (l *learner) named(ctx context.Context, kind, name string, year int) (string, error) {
	same := func(other string, otherYear int) bool {
		return strings.EqualFold(other, name) && (year == 0 || otherYear == 0 || max(year-otherYear, otherYear-year) <= 1)
	}
	for _, m := range l.marks {
		if m.Kind == kind && same(m.Title, m.Year) {
			return m.ID, nil
		}
	}
	if name == "" {
		return "", nil
	}
	key := fmt.Sprintf("name %s %d %s", kind, year, strings.ToLower(name))
	if l.quick {
		var id string
		_, err := l.store.ReadCached(ctx, key, &id)
		return id, err
	}
	return cached(ctx, l.Supervisor, key, func() (string, error) {
		found, err := l.plex.Find(ctx, plexTypeOf(kind), name)
		for _, item := range found {
			if same(item.Title, item.Year) {
				return item.RatingKey, err
			}
		}
		return "", err
	})
}

func plexTypeOf(kind string) string {
	if kind == kindShow {
		return plex.Show
	}
	return plex.Movie
}

// had returns every title that was found, so that none is suggested once it's gone.
func (l *learner) had() []store.Marked {
	var out []store.Marked
	for key, v := range l.seen {
		out = append(out, store.Marked{Kind: key.Kind, ID: key.ID, Title: v.name, Year: v.year, Mark: store.Had, At: l.now()})
	}
	return out
}

// measure finds out how much there is of the shows that may say the most.
func (l *learner) measure(ctx context.Context) error {
	now := l.now()
	var shows []feed.Key
	likes := map[feed.Key]float64{}
	for key, v := range l.seen {
		if key.Kind == kindShow && v.watched {
			shows = append(shows, key)
			likes[key] = feed.Taste{Like: v.depth(key.Kind, now, l.cfg.ForYou), At: v.at}.Weight(now)
		}
	}
	slices.SortFunc(shows, func(a, b feed.Key) int { return cmp.Or(cmp.Compare(likes[b], likes[a]), cmp.Compare(a.ID, b.ID)) })
	for _, key := range shows[:min(len(shows), maxMeasured)] {
		a, err := l.about(ctx, key.ID)
		if err != nil {
			return err
		}
		v := l.seen[key]
		v.each = time.Duration(a.Duration) * time.Millisecond
		if v.out, err = l.outOf(ctx, key.ID); err != nil {
			return err
		}
	}
	return nil
}

// tastes returns the titles that say the most about what the user likes, and doesn't.
func (l *learner) tastes() []feed.Taste {
	now := l.now()
	var liked, listed, disliked []feed.Taste
	kept := map[string][]feed.Taste{}
	unwanted := map[feed.Key]bool{}
	for _, m := range l.marks {
		unwanted[feed.Key{Kind: m.Kind, ID: m.ID}] = turnedDown(m.Mark)
	}
	for key, v := range l.seen {
		t := feed.Taste{Title: feed.Title{Key: key, Name: v.name}, At: v.at, Like: v.like(key.Kind, now, l.cfg.ForYou)}
		switch _, wanted := l.wanted[key]; {
		case v.rating > 0:
			t.How = feed.Rated
		case v.watched || v.part > 0:
			t.How = feed.Watched
		case wanted:
			t.How, t.Like, t.At = feed.Listed, likeListed, now
			listed = append(listed, t)
			continue
		case l.kept[key] && !unwanted[key]:
			t.How, t.Like, t.At = feed.Kept, likeKept, now
			kept[key.Kind] = append(kept[key.Kind], t)
			continue
		default:
			continue
		}
		if t.Like > 0 {
			liked = append(liked, t)
		} else if t.Like < 0 {
			disliked = append(disliked, t)
		}
	}
	for _, m := range l.marks {
		// Not wanting to see it again says nothing about what it's like.
		v := l.seen[feed.Key{Kind: m.Kind, ID: m.ID}]
		if m.Mark == store.NotInterested && (v == nil || !v.watched) {
			disliked = append(disliked, feed.Taste{Title: feed.Title{Key: feed.Key{Kind: m.Kind, ID: m.ID}, Name: m.Title}, How: feed.TurnedDown, Like: -1, At: m.At})
		}
	}
	strongest := func(tastes []feed.Taste, most int) []feed.Taste {
		slices.SortFunc(tastes, func(a, b feed.Taste) int {
			return cmp.Or(cmp.Compare(math.Abs(b.Weight(now)), math.Abs(a.Weight(now))), cmp.Compare(l.wanted[a.Key], l.wanted[b.Key]), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
		})
		return tastes[:min(len(tastes), most)]
	}
	// The watchlist has its own share, so that a long one doesn't leave out what was watched.
	of := map[string][]feed.Taste{}
	for _, t := range liked {
		of[t.Kind] = append(of[t.Kind], t)
	}
	films, shows := of[kindFilm], of[kindShow]
	half := maxLiked / 2
	liked = strongest(slices.Concat(strongest(films, maxLiked-min(len(shows), half)), strongest(shows, maxLiked-min(len(films), half))), maxLiked)
	library := slices.Concat(strongest(kept[kindFilm], maxKept/2), strongest(kept[kindShow], maxKept/2))
	watched := 0.0
	for _, t := range liked {
		watched += t.Weight(now)
	}
	if most := keptShare * max(watched, fewWatched); float64(len(library))*likeKept > most {
		for i := range library {
			library[i].Like = most / float64(len(library))
		}
	}
	return slices.Concat(liked, strongest(listed, maxListed), library, strongest(disliked, maxDisliked))
}

// hidden returns what isn't to be suggested, as the user knows it.
func (l *learner) hidden() map[feed.Key]bool {
	out := map[feed.Key]bool{}
	for key := range l.seen {
		out[key] = true
	}
	for _, m := range l.marks {
		out[feed.Key{Kind: m.Kind, ID: m.ID}] = true
	}
	return out
}

// input reads about the tastes, about the titles that might be suggested, and about what is in the
// library to watch.
func (l *learner) input(ctx context.Context) (feed.Input, error) {
	in := feed.Input{
		Now: l.now(), Titles: map[feed.Key]feed.Title{}, Shown: map[feed.Key]time.Time{},
		Waiting: map[string]time.Time{}, Library: map[feed.Key]feed.Title{}, Listed: map[feed.Key]bool{},
		Found: map[string][]feed.Title{},
	}
	hidden := l.hidden()
	if err := l.measure(ctx); err != nil {
		return in, err
	}
	for _, t := range l.tastes() {
		a, err := l.about(ctx, t.ID)
		if err != nil {
			return in, err
		}
		if a.Title == "" {
			continue
		}
		t.Title = newTitle(t.Key, a)
		t.Leads = leads(a)
		in.Tastes = append(in.Tastes, t)
	}
	l.fromCredits(ctx, in.Tastes)
	if err := l.fromKnown(ctx, in.Tastes); err != nil {
		return in, err
	}
	shelves := l.discover(ctx)
	in.Popular = l.popular(ctx, shelves, hidden)
	for _, key := range slices.Concat(l.likely(in, hidden), in.Popular, l.toCome(ctx, shelves, hidden)) {
		if _, ok := in.Titles[key]; ok {
			continue
		}
		a, err := l.about(ctx, key.ID)
		if err != nil {
			return in, err
		}
		if a.Title != "" && l.suggestable(key, a) {
			in.Titles[key] = newTitle(key, a)
			leadBack(in.Tastes, key, a)
		}
	}
	return in, l.library(ctx, &in)
}

// leads returns the titles that one leads to as they are alike.
func leads(a plex.About) []feed.Lead {
	var out []feed.Lead
	for _, key := range similar(a) {
		out = append(out, feed.Lead{Key: key, Strength: 1})
	}
	return out
}

// fromKnown adds to the leads what lists a taste as similar, of the titles that were read about before.
func (l *learner) fromKnown(ctx context.Context, tastes []feed.Taste) error {
	return l.store.EachCached(ctx, aboutKey(""), func(key string, body []byte) error {
		var a plex.About
		// One that can't be read is asked for again when it's needed.
		if bad := json.Unmarshal(body, &a); bad == nil && kindOf(a.Type) != "" {
			leadBack(tastes, feed.Key{Kind: kindOf(a.Type), ID: strings.TrimPrefix(key, aboutKey(""))}, a)
		}
		return nil
	})
}

// leadBack adds a title to the leads of each taste that it lists as similar.
func leadBack(tastes []feed.Taste, key feed.Key, a plex.About) {
	to := similar(a)
	for i := range tastes {
		t := &tastes[i]
		if t.Key != key && slices.Contains(to, t.Key) && !slices.ContainsFunc(t.Leads, func(o feed.Lead) bool { return o.Key == key }) {
			t.Leads = append(t.Leads, feed.Lead{Key: key, Strength: backStrength})
		}
	}
}

// fromCredits adds the titles by the same people to the leads of the strongest tastes. The feed can
// do without, so a failure is only logged.
func (l *learner) fromCredits(ctx context.Context, tastes []feed.Taste) {
	kinds := map[string][]feed.Key{}
	at := map[feed.Key]int{}
	for i, t := range tastes { // the strongest come first
		if !t.How.Unseen() && t.Like > 0 {
			kinds[t.Kind] = append(kinds[t.Kind], t.Key)
			at[t.Key] = i
		}
	}
	ask := takeTurns([][]feed.Key{kinds[kindFilm], kinds[kindShow]})
	for _, key := range ask[:min(len(ask), maxAsked)] {
		found, err := cached(ctx, l.Supervisor, "credits "+key.ID, func() ([]feed.Key, error) {
			if err := l.sleep(ctx, creditPause); err != nil {
				return nil, err
			}
			items, err := l.plex.FromCredits(ctx, key.ID)
			out := []feed.Key{}
			for _, item := range items {
				if kind := kindOf(item.Type); kind != "" {
					out = append(out, feed.Key{Kind: kind, ID: item.RatingKey})
				}
			}
			return out, err
		})
		if err != nil {
			// The others would most likely fail too, after a long wait for each.
			l.log.Warn("could not read what else is by the same people", "err", err)
			return
		}
		t := &tastes[at[key]]
		for _, x := range found {
			if x != key && !slices.ContainsFunc(t.Leads, func(o feed.Lead) bool { return o.Key == x }) {
				t.Leads = append(t.Leads, feed.Lead{Key: x, Strength: creditStrength, Credits: true})
			}
		}
	}
}

// likely returns which of the titles that the tastes lead to are worth reading about.
func (l *learner) likely(in feed.Input, hidden map[feed.Key]bool) []feed.Key {
	led := map[feed.Key]float64{}
	liked := map[feed.Key]int{} // how many titles that were watched and liked lead to each
	var lists, credits [][]feed.Key
	for _, t := range in.Tastes {
		var keys, others []feed.Key
		for _, x := range t.Leads {
			if !l.has(x.Kind) || hidden[x.Key] {
				continue
			}
			led[x.Key] += t.Weight(in.Now) * x.Strength
			if x.Credits {
				others = append(others, x.Key)
				continue
			}
			keys = append(keys, x.Key)
			if !t.How.Unseen() && t.Like > 0 {
				liked[x.Key]++
			}
		}
		if t.Like > 0 {
			lists, credits = append(lists, keys), append(credits, others)
		}
	}
	maps.DeleteFunc(liked, func(_ feed.Key, n int) bool { return n < 2 })
	likely := slices.SortedFunc(maps.Keys(liked), func(a, b feed.Key) int {
		return cmp.Or(cmp.Compare(led[b], led[a]), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	// Half are for what several liked titles lead to. The tastes take turns for the rest, as the few
	// that count the most would otherwise leave out every title like the others.
	likely = takeTurns([][]feed.Key{slices.Concat(likely[:min(len(likely), maxLikely/2)], takeTurns(lists))})
	unliked := func(key feed.Key) bool { return led[key] <= 0 }
	likely = slices.DeleteFunc(likely, unliked)
	likely = likely[:min(len(likely), maxLikely)]
	others := slices.DeleteFunc(takeTurns(credits), func(key feed.Key) bool { return unliked(key) || slices.Contains(likely, key) })
	return append(likely, others[:min(len(others), maxFromCredits)]...)
}

// similar returns the titles that Plex lists as similar.
func similar(a plex.About) []feed.Key {
	var out []feed.Key
	for _, x := range a.Similar {
		if plexType, id := plex.SplitGUID(x.GUID); kindOf(plexType) != "" {
			out = append(out, feed.Key{Kind: kindOf(plexType), ID: id})
		}
	}
	return out
}

// suggestable reports whether Radarr or Sonarr could add a title, and doesn't have it.
func (l *learner) suggestable(key feed.Key, a plex.About) bool {
	id, tvdb := a.IDs()
	if key.Kind == kindShow {
		id = tvdb
	}
	return l.has(key.Kind) && id != 0 && !l.owned[owned{key.Kind, id}]
}

// library reads about what the user has and hasn't started, first what is on the watchlist.
func (l *learner) library(ctx context.Context, in *feed.Input) error {
	unwanted := map[feed.Key]bool{}
	for _, m := range l.marks {
		if turnedDown(m.Mark) {
			unwanted[feed.Key{Kind: m.Kind, ID: m.ID}] = true
		}
	}
	var keys []feed.Key
	for key := range l.held {
		if !l.seen[key].watched && !unwanted[key] {
			keys = append(keys, key)
		}
	}
	place := func(key feed.Key) int {
		if i, ok := l.wanted[key]; ok {
			return i
		}
		return math.MaxInt
	}
	slices.SortFunc(keys, func(a, b feed.Key) int {
		return cmp.Or(cmp.Compare(place(a), place(b)), cmp.Compare(l.seen[b].year, l.seen[a].year), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	for _, key := range keys[:min(len(keys), maxLibrary)] {
		a, err := l.about(ctx, key.ID)
		if err != nil {
			return err
		}
		if a.Title == "" {
			continue
		}
		t := newTitle(key, a)
		in.Library[key] = t
		_, in.Listed[key] = l.wanted[key]
		wait(in, t)
	}
	return nil
}

// wait notes a film that the user hasn't seen and won't be suggested, so that later ones of its
// series aren't either.
func wait(in *feed.Input, t feed.Title) {
	if t.Franchise == "" || t.Released.IsZero() || t.Released.After(in.Now) {
		return
	}
	if at, ok := in.Waiting[t.Franchise]; !ok || t.Released.Before(at) {
		in.Waiting[t.Franchise] = t.Released
	}
}

// build makes the rows. For each series in them it looks for the other films, to suggest the first
// that the user hasn't seen.
func (l *learner) build(ctx context.Context, in *feed.Input) (savedFeed, error) {
	hidden := l.hidden()
	done := map[string]bool{}
	var from []feed.Title
	for _, t := range in.Tastes {
		if !t.How.Unseen() && t.Like > 0 {
			from = append(from, t.Title)
		}
	}
	for range seriesRounds {
		for _, t := range from {
			if t.Franchise == "" || done[t.Franchise] {
				continue
			}
			done[t.Franchise] = true
			if err := l.sameSeries(ctx, in, t, hidden); err != nil {
				return savedFeed{}, err
			}
		}
		from = nil
		made := rowsOf(*in)
		genres := feed.TopGenres(*in)
		for _, g := range made.Genres {
			genres = append(genres, g.Name)
		}
		found, err := l.genres(ctx, in, genres, hidden)
		if err != nil {
			return savedFeed{}, err
		}
		if found {
			made = rowsOf(*in)
		}
		for _, row := range made.all() {
			for _, p := range row.Picks {
				from = append(from, p.Title)
			}
		}
	}
	return rowsOf(*in), nil
}

func rowsOf(in feed.Input) savedFeed {
	in.Longest = feedLongest
	return savedFeed{Rows: feed.Build(in, feedFirst), Genres: feed.Genres(in, feedFirst)}
}

// sameSeries adds the films of the series that t is in, from those that Plex lists as similar.
func (l *learner) sameSeries(ctx context.Context, in *feed.Input, t feed.Title, hidden map[feed.Key]bool) error {
	a, err := l.about(ctx, t.ID)
	if err != nil {
		return err
	}
	for _, key := range similar(a) {
		if _, ok := in.Titles[key]; ok || key.Kind != kindFilm {
			continue
		}
		a, err := l.about(ctx, key.ID)
		if err != nil {
			return err
		}
		film := newTitle(key, a)
		if film.Franchise != t.Franchise {
			continue
		}
		switch v := l.seen[key]; {
		case v != nil && !v.watched:
			wait(in, film)
		case hidden[key]: // seen, or turned down
		case l.suggestable(key, a):
			in.Titles[key] = film
		default:
			wait(in, film)
		}
	}
	return nil
}

// discover returns the shelves of Plex's own Discover page. The feed can do without, so a failure is only logged.
func (s *Supervisor) discover(ctx context.Context) []plex.Shelf {
	shelves, err := retried(ctx, s, func() ([]plex.Shelf, error) { return s.plex.Shelves(ctx) })
	if err != nil {
		s.log.Warn("could not read what is popular on Plex", "err", err)
	}
	return shelves
}

// genres looks on Plex for titles of the genres that it hasn't yet, and reports whether there were any.
func (l *learner) genres(ctx context.Context, in *feed.Input, genres []string, hidden map[feed.Key]bool) (bool, error) {
	found := false
	for _, g := range genres {
		if _, ok := in.Found[g]; ok {
			continue
		}
		in.Found[g] = nil
		shelves, err := retried(ctx, l.Supervisor, func() ([]plex.Shelf, error) { return l.plex.GenreShelves(ctx, g) })
		var status *plex.StatusError
		if errors.As(err, &status) && status.Code == http.StatusNotFound && !slices.Contains(feed.GenreNames, g) {
			continue // Plex has no page for every genre that a title can have
		}
		if err != nil {
			l.log.Warn("could not read what Plex has of a genre", "genre", g, "err", err)
			continue
		}
		shelves = slices.DeleteFunc(shelves, func(s plex.Shelf) bool { return slices.Contains(otherShelves, path.Base(s.Key)) })
		for _, key := range l.onShelves(ctx, shelves, perGenre, hidden) {
			a, err := l.about(ctx, key.ID)
			if err != nil {
				return false, err
			}
			if a.Title != "" && l.suggestable(key, a) {
				in.Found[g], found = append(in.Found[g], newTitle(key, a)), true
			}
		}
	}
	return found, nil
}

// otherShelves are those of a genre that say nothing about how good a title is: what Plex streams
// itself, and a few at random.
var otherShelves = []string{"on-plex", "random"}

// soonShelves are those of what isn't out yet, by how the last part of their keys starts.
var soonShelves = []string{"highly-anticipated-movies", "coming-soon"}

// toCome returns titles from there that aren't out yet.
func (s *Supervisor) toCome(ctx context.Context, shelves []plex.Shelf, hidden map[feed.Key]bool) []feed.Key {
	var out []feed.Key
	for _, shelf := range shelves {
		at, _, _ := strings.Cut(shelf.Key, "?")
		if !slices.ContainsFunc(soonShelves, func(name string) bool { return strings.HasPrefix(path.Base(at), name) }) {
			continue
		}
		items, err := retried(ctx, s, func() ([]plex.Item, error) { return s.plex.OnShelf(ctx, shelf, onList) })
		if err != nil {
			s.log.Warn("could not read what is coming to Plex", "shelf", shelf.Title, "err", err)
			continue
		}
		for _, item := range items {
			key, at := feed.Key{Kind: kindOf(item.Type), ID: item.RatingKey}, item.Date()
			// A new season is no title of its own.
			if s.has(key.Kind) && !hidden[key] && (at.IsZero() || at.After(s.now())) {
				out = append(out, key)
			}
		}
	}
	return out
}

// popular returns what is on the shelves of Plex's own Discover page. The feed can do without, so
// a failure is only logged.
func (s *Supervisor) popular(ctx context.Context, shelves []plex.Shelf, hidden map[feed.Key]bool) []feed.Key {
	// The others are for a season or a theme.
	others := slices.DeleteFunc(slices.Clone(shelves), trending)
	shelves = append(slices.DeleteFunc(shelves, func(s plex.Shelf) bool { return !trending(s) }), others...)
	return s.onShelves(ctx, shelves, perShelf, hidden)
}

// onShelves returns the first titles of each shelf, those that come first on any of them first.
func (s *Supervisor) onShelves(ctx context.Context, shelves []plex.Shelf, most int, hidden map[feed.Key]bool) []feed.Key {
	var lists [][]feed.Key
	for _, shelf := range shelves {
		if len(lists) == maxShelves {
			break
		}
		items, err := retried(ctx, s, func() ([]plex.Item, error) { return s.plex.OnShelf(ctx, shelf, most) })
		if err != nil {
			s.log.Warn("could not read what is popular on Plex", "shelf", shelf.Title, "err", err)
			continue
		}
		var keys []feed.Key
		for _, item := range items {
			if key := (feed.Key{Kind: kindOf(item.Type), ID: item.RatingKey}); s.has(key.Kind) && !hidden[key] {
				keys = append(keys, key)
			}
		}
		lists = append(lists, keys)
	}
	return takeTurns(lists)
}

// trending reports whether a shelf is of what many people watch or want now.
func trending(s plex.Shelf) bool {
	return strings.Contains(s.Key, "trend") || strings.Contains(s.Key, "top_")
}

// takeTurns merges lists by taking the first of each, then the second, and so on.
func takeTurns(lists [][]feed.Key) []feed.Key {
	var out []feed.Key
	for i, more := 0, true; more; i++ {
		more = false
		for _, l := range lists {
			if i < len(l) {
				more = true
				if !slices.Contains(out, l[i]) {
					out = append(out, l[i])
				}
			}
		}
	}
	return out
}

const (
	// smallPosters is where TMDB serves posters at about the size of a card on a phone.
	smallPosters = "https://image.tmdb.org/t/p/w342"
	tmdbPosters  = "https://image.tmdb.org/"
	// maxCast is how many of the cast people know a title for. Shows have many leading parts.
	maxCast = 10
	// leadCast is how many of those have the leading roles.
	leadCast = 5
)

func newTitle(key feed.Key, a plex.About) feed.Title {
	t := feed.Title{Key: key, Name: strings.TrimSuffix(a.Title, fmt.Sprintf(" (%d)", a.Year)), Year: a.Year, Released: a.Date(), Poster: a.Thumb, Score: a.TMDBScore(), Votes: a.Votes, Age: a.Age()}
	if len(a.Collections) > 0 {
		t.Franchise = a.Collections[0].GUID
	}
	if strings.HasPrefix(t.Poster, tmdbPosters) {
		t.Poster = smallPosters + t.Poster[strings.LastIndex(t.Poster, "/"):]
	}
	t.Genres = sameNames(a.GenreNames())
	// For a show Plex lists the director of every episode, whom few people know it for.
	if key.Kind == kindFilm {
		for _, p := range a.Makers {
			t.People = append(t.People, feed.Person{Name: p.Name, Maker: true})
		}
	}
	for i, p := range a.Cast[:min(len(a.Cast), maxCast)] {
		if !slices.ContainsFunc(t.People, func(x feed.Person) bool { return x.Name == p.Name }) {
			t.People = append(t.People, feed.Person{Name: p.Name, Minor: i >= leadCast})
		}
	}
	return t
}

// genreNames gives the genres of shows the names that films have, so that each says something about
// the other.
func genreNames(name string) []string {
	switch name {
	case "Action & Adventure", "Action/Adventure":
		return []string{"Action", "Adventure"}
	case "Sci-Fi & Fantasy":
		return []string{"Sci-Fi", "Fantasy"}
	case "Science Fiction":
		return []string{"Sci-Fi"}
	case "Kids":
		return []string{"Children"}
	case "Talk Show":
		return []string{"Talk"}
	case "War & Politics":
		return []string{"War"}
	}
	return []string{name}
}
