package supervisor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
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
	feedTimeout = 15 * time.Minute
	// readAgain is when what was read about a title is out of date.
	readAgain = 30 * 24 * time.Hour
	// learnFrom is how far back watch history says something about taste.
	learnFrom = 2 * 365 * 24 * time.Hour
	// Reading about a title takes a request, so only the ones that count the most are read about.
	maxLiked    = 40
	maxDisliked = 20
	// episodesLiked is how many episodes of a show someone watches once they like it.
	episodesLiked = 6
	// Candidates are read about too: the likeliest, and those on Plex's own shelves.
	maxLikely  = 200
	maxShelves = 12
	perShelf   = 15
)

// Titles beyond those shown take the place of the ones that a button hides, until the next feed.
var (
	feedShown = feed.Sizes{Top: 20, Row: 12}
	feedKept  = feed.Sizes{Top: 30, Row: 18}
)

// ForYou is the feed of suggestions.
type ForYou struct {
	DryRun  bool
	Limits  Limits
	Streams bool // whether titles are streamed, and not downloaded
	Rows    []feed.Row
	NotLive map[feed.Key]bool // the suggestions that watchlist.only leaves out
	At      time.Time         // zero until there is one
	Err     error             // why the latest try at a new one failed
}

type savedFeed struct{ Rows []feed.Row }

// ForYouOn reports whether there is a feed at all.
func (s *Supervisor) ForYouOn() bool { return s.cfg.ForYou }

// ForYou returns the latest feed, without what was marked since. It reads only the database.
func (s *Supervisor) ForYou(ctx context.Context) (ForYou, error) {
	out := ForYou{DryRun: s.cfg.DryRun, Limits: s.limits(), Streams: s.cfg.Watchlist.Mode == config.Stream}
	s.mu.Lock()
	out.Err = s.feedErr
	s.mu.Unlock()
	rows, at, err := s.savedFeed(ctx)
	if err != nil {
		return out, err
	}
	out.At = at
	marked, err := s.marked(ctx)
	if err != nil {
		return out, err
	}
	out.NotLive = map[feed.Key]bool{}
	for i, row := range rows {
		row.Picks = slices.DeleteFunc(row.Picks, func(p feed.Pick) bool { return marked[p.Key] })
		most := feedShown.Row
		if i == 0 {
			most = feedShown.Top
		}
		row.Picks = row.Picks[:min(len(row.Picks), most)]
		if len(row.Picks) > 0 {
			out.Rows = append(out.Rows, row)
		}
		for _, p := range row.Picks {
			if !out.Limits.On {
				break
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

func (s *Supervisor) savedFeed(ctx context.Context) ([]feed.Row, time.Time, error) {
	body, at, err := s.store.Feed(ctx)
	if err != nil || body == nil {
		return nil, at, err
	}
	var saved savedFeed
	return saved.Rows, at, json.Unmarshal(body, &saved)
}

func (s *Supervisor) marked(ctx context.Context) (map[feed.Key]bool, error) {
	marks, err := s.store.Marks(ctx)
	out := map[feed.Key]bool{}
	for _, m := range marks {
		out[feed.Key{Kind: m.Kind, ID: m.ID}] = true
	}
	return out, err
}

// suggested returns a title of the latest feed. Only those can be acted on.
func (s *Supervisor) suggested(ctx context.Context, kind, id string) (feed.Title, error) {
	rows, _, err := s.savedFeed(ctx)
	if err != nil {
		return feed.Title{}, err
	}
	for _, row := range rows {
		for _, p := range row.Picks {
			if p.Key == (feed.Key{Kind: kind, ID: id}) {
				return p.Title, nil
			}
		}
	}
	return feed.Title{}, ErrUnknownTitle
}

// AddSuggested puts a suggested title on the Plex watchlist, for the next pass to add.
func (s *Supervisor) AddSuggested(ctx context.Context, kind, id string) error {
	t, err := s.suggested(ctx, kind, id)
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
	return s.mark(ctx, t, store.Added)
}

// Dismiss hides a suggested title for good. One that is NotInterested also counts against titles
// like it in the next feed.
func (s *Supervisor) Dismiss(ctx context.Context, kind, id string, why store.Mark) error {
	t, err := s.suggested(ctx, kind, id)
	if err != nil {
		return err
	}
	return s.mark(ctx, t, why)
}

func (s *Supervisor) mark(ctx context.Context, t feed.Title, why store.Mark) error {
	return s.store.SetMark(ctx, store.Marked{Kind: t.Kind, ID: t.ID, Title: t.Name, Year: t.Year, Mark: why, At: s.now()})
}

// SuggestedPoster returns the poster of a suggested title.
func (s *Supervisor) SuggestedPoster(ctx context.Context, kind, id string) ([]byte, error) {
	t, err := s.suggested(ctx, kind, id)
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
		_, at, err := s.store.Feed(ctx)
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
	rows, err := s.newFeed(ctx)
	if err == nil {
		var body []byte
		if body, err = json.Marshal(savedFeed{rows}); err == nil {
			err = s.store.SaveFeed(ctx, body, s.now())
		}
	}
	s.mu.Lock()
	s.feedErr = err
	s.mu.Unlock()
	if err == nil {
		s.log.Info("made a new For You feed", "rows", len(rows))
	}
	return err
}

func (s *Supervisor) newFeed(ctx context.Context) ([]feed.Row, error) {
	if err := s.store.DropCached(ctx, s.now().Add(-readAgain)); err != nil {
		return nil, err
	}
	marks, err := s.store.Marks(ctx)
	if err != nil {
		return nil, err
	}
	l := &learner{Supervisor: s, marks: marks, seen: map[feed.Key]*viewing{}, wanted: map[feed.Key]bool{}, owned: map[owned]bool{}}
	if err := l.learn(ctx); err != nil {
		return nil, err
	}
	if err := s.store.Remember(ctx, l.had()); err != nil {
		return nil, err
	}
	hidden := map[feed.Key]bool{}
	for key := range l.seen {
		hidden[key] = true
	}
	for _, m := range marks {
		hidden[feed.Key{Kind: m.Kind, ID: m.ID}] = true
	}
	in, err := s.candidates(ctx, l.tastes(), hidden, l.owned)
	if err != nil {
		return nil, err
	}
	rows := feed.Build(in, feedKept)
	for _, row := range rows {
		for i := range row.Picks {
			row.Picks[i].People = nil // only the ranking needs them
		}
	}
	return rows, nil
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
func cached[T any](ctx context.Context, s *Supervisor, key string, read func() (T, error)) (T, error) {
	var out T
	body, err := s.store.Cached(ctx, key, s.now().Add(-readAgain))
	if err != nil {
		return out, err
	}
	if body != nil && json.Unmarshal(body, &out) == nil {
		return out, nil
	}
	if out, err = read(); err != nil {
		return out, err
	}
	if body, err = json.Marshal(out); err != nil {
		return out, err
	}
	return out, s.store.Cache(ctx, key, body, s.now())
}

// about reads about a title. One that plex.tv doesn't know has no name.
func (s *Supervisor) about(ctx context.Context, id string) (plex.About, error) {
	return cached(ctx, s, aboutKey(id), func() (plex.About, error) {
		a, err := s.catalogue.About(ctx, id)
		if errors.Is(err, plex.ErrUnknown) {
			err = nil
		}
		return a, err
	})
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
	episodes map[string]bool // of a show, from the history
	viewed   int             // episodes, from the library
	all      bool            // every episode was watched
	watched  bool
	rating   float64
}

// like is how much watching or rating a title says that the user liked it.
func (v viewing) like(kind string) float64 {
	switch {
	case v.rating >= 8:
		return 1.5
	case v.rating >= 6:
		return 1
	case v.rating >= 5:
		return 0.3
	case v.rating > 0:
		return -1
	case kind == kindFilm || v.all:
		return 1
	}
	return min(float64(max(len(v.episodes), v.viewed))/episodesLiked, 1)
}

// learner gathers what the user watched, rated, has and wants.
type learner struct {
	*Supervisor
	marks  []store.Marked
	seen   map[feed.Key]*viewing
	wanted map[feed.Key]bool // the watchlist
	owned  map[owned]bool
}

func (l *learner) learn(ctx context.Context) error {
	if l.cfg.Plex.URL != "" {
		if err := l.fromServer(ctx); err != nil {
			return fmt.Errorf("read what was watched from Plex: %w", err)
		}
	}
	items, err := l.plex.Watchlist(ctx)
	if err != nil {
		return fmt.Errorf("read the watchlist: %w", err)
	}
	for _, item := range items {
		if kind := kindOf(item.Type); kind != "" {
			l.view(kind, item.RatingKey, item.Title, item.Year)
			l.wanted[feed.Key{Kind: kind, ID: item.RatingKey}] = true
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
		l.seen[key] = &viewing{name: name, year: year, episodes: map[string]bool{}}
	}
	return l.seen[key]
}

func (l *learner) fromServer(ctx context.Context) error {
	server := plex.New(l.cfg.Plex.URL, l.cfg.Plex.Token)
	libraries, err := server.Libraries(ctx)
	if err != nil {
		return err
	}
	byKey := map[string]string{}
	for _, lib := range libraries {
		kind := kindOf(lib.Type)
		if kind == "" {
			continue
		}
		held, err := server.Contents(ctx, lib)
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
			v := l.view(kind, id, h.Title, h.Year)
			v.watched = v.watched || h.Views > 0 || h.Viewed > 0
			v.viewed = max(v.viewed, h.Viewed)
			v.all = v.all || h.Episodes > 0 && h.Viewed >= h.Episodes
			v.rating = max(v.rating, h.Rating)
			if at := time.Unix(max(h.LastViewed, h.LastRated), 0); at.After(v.at) {
				v.at = at
			}
		}
	}
	history, err := server.History(ctx, l.now().Add(-learnFrom))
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
			continue
		}
		v := l.view(kind, id, w.Title, w.Year)
		v.watched = true
		v.episodes[fmt.Sprintf("%dx%d", w.Season, w.Number)] = true
		if w.At.After(v.at) {
			v.at = w.At
		}
	}
	return nil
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
	return cached(ctx, l.Supervisor, fmt.Sprintf("name %s %d %s", kind, year, strings.ToLower(name)), func() (string, error) {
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

// tastes returns the titles that say the most about what the user likes, and doesn't.
func (l *learner) tastes() []feed.Taste {
	now := l.now()
	var liked, disliked []feed.Taste
	add := func(t feed.Taste) {
		if t.Like > 0 {
			liked = append(liked, t)
		} else {
			disliked = append(disliked, t)
		}
	}
	for key, v := range l.seen {
		t := feed.Taste{Title: feed.Title{Key: key, Name: v.name}, At: v.at}
		switch {
		case v.rating > 0:
			t.How, t.Like = feed.Rated, v.like(key.Kind)
		case v.watched:
			t.How, t.Like = feed.Watched, v.like(key.Kind)
		case l.wanted[key]:
			t.How, t.Like, t.At = feed.Listed, 0.4, now
		default:
			continue
		}
		add(t)
	}
	for _, m := range l.marks {
		if m.Mark == store.NotInterested {
			add(feed.Taste{Title: feed.Title{Key: feed.Key{Kind: m.Kind, ID: m.ID}, Name: m.Title}, How: feed.TurnedDown, Like: -1, At: m.At})
		}
	}
	strongest := func(tastes []feed.Taste, most int) []feed.Taste {
		slices.SortFunc(tastes, func(a, b feed.Taste) int {
			return cmp.Or(cmp.Compare(math.Abs(b.Weight(now)), math.Abs(a.Weight(now))), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
		})
		return tastes[:min(len(tastes), most)]
	}
	return slices.Concat(strongest(liked, maxLiked), strongest(disliked, maxDisliked))
}

// candidates reads about the tastes, and about the titles that might be suggested.
func (s *Supervisor) candidates(ctx context.Context, tastes []feed.Taste, hidden map[feed.Key]bool, have map[owned]bool) (feed.Input, error) {
	in := feed.Input{Now: s.now(), Titles: map[feed.Key]feed.Title{}}
	led := map[feed.Key]float64{}
	for _, t := range tastes {
		a, err := s.about(ctx, t.ID)
		if err != nil {
			return in, err
		}
		if a.Title == "" {
			continue
		}
		t.Title = newTitle(t.Key, a)
		for _, x := range a.Similar {
			plexType, id := plex.SplitGUID(x.GUID)
			key := feed.Key{Kind: kindOf(plexType), ID: id}
			if s.has(key.Kind) && !hidden[key] {
				t.Leads = append(t.Leads, feed.Lead{Key: key, Strength: 1})
				led[key] += t.Weight(in.Now)
			}
		}
		in.Tastes = append(in.Tastes, t)
	}
	maps.DeleteFunc(led, func(_ feed.Key, weight float64) bool { return weight <= 0 })
	likely := slices.SortedFunc(maps.Keys(led), func(a, b feed.Key) int {
		return cmp.Or(cmp.Compare(led[b], led[a]), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	in.Popular = s.popular(ctx, hidden)
	for _, key := range slices.Concat(likely[:min(len(likely), maxLikely)], in.Popular) {
		if _, ok := in.Titles[key]; ok {
			continue
		}
		a, err := s.about(ctx, key.ID)
		if err != nil {
			return in, err
		}
		tmdb, tvdb := a.IDs()
		if key.Kind == kindShow {
			tmdb = tvdb
		}
		if a.Title != "" && tmdb != 0 && !have[owned{key.Kind, tmdb}] {
			in.Titles[key] = newTitle(key, a)
		}
	}
	return in, nil
}

// popular returns what is on the shelves of Plex's own Discover page. The feed can do without, so
// a failure is only logged.
func (s *Supervisor) popular(ctx context.Context, hidden map[feed.Key]bool) []feed.Key {
	shelves, err := s.plex.Shelves(ctx)
	if err != nil {
		s.log.Warn("could not read what is popular on Plex", "err", err)
		return nil
	}
	var lists [][]feed.Key
	// The others are for a season or a theme.
	others := slices.DeleteFunc(slices.Clone(shelves), trending)
	shelves = append(slices.DeleteFunc(shelves, func(s plex.Shelf) bool { return !trending(s) }), others...)
	for _, shelf := range shelves {
		if len(lists) == maxShelves {
			break
		}
		items, err := s.plex.OnShelf(ctx, shelf, perShelf)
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
	// maxCast is how many of the cast people know a title for.
	maxCast = 5
)

func newTitle(key feed.Key, a plex.About) feed.Title {
	t := feed.Title{Key: key, Name: strings.TrimSuffix(a.Title, fmt.Sprintf(" (%d)", a.Year)), Year: a.Year, Released: a.Date(), Poster: a.Thumb, Score: a.TMDBScore(), Votes: a.Votes}
	if len(a.Collections) > 0 {
		t.Franchise = a.Collections[0].GUID
	}
	if strings.HasPrefix(t.Poster, tmdbPosters) {
		t.Poster = smallPosters + t.Poster[strings.LastIndex(t.Poster, "/"):]
	}
	for _, g := range a.Genres {
		for _, name := range genreNames(g.Name) {
			// Plex gives a show both Fantasy and Sci-Fi & Fantasy.
			if !slices.Contains(t.Genres, name) {
				t.Genres = append(t.Genres, name)
			}
		}
	}
	for _, p := range a.Makers {
		t.People = append(t.People, feed.Person{Name: p.Name, Maker: true})
	}
	for _, p := range a.Cast[:min(len(a.Cast), maxCast)] {
		if !slices.ContainsFunc(t.People, func(x feed.Person) bool { return x.Name == p.Name }) {
			t.People = append(t.People, feed.Person{Name: p.Name})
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
		return []string{"Science Fiction", "Fantasy"}
	case "War & Politics":
		return []string{"War"}
	}
	return []string{name}
}
