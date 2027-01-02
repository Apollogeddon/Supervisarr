package supervisor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

const (
	// historyFor is how long the watch history that was read lasts, as somebody looks through it.
	historyFor = time.Minute
	// nameless starts the ID of a title that only has a name left.
	nameless = "name "
	// inApp starts the ID of one that only its app and the marks know.
	inApp = "app "
	// historyKey is what only the feed has the time to find out is cached under.
	historyKey = "history"
)

// Viewed is a title of which something was watched.
type Viewed struct {
	Kind, ID string // as plex.tv knows it
	App      int    // as Radarr or Sonarr knows it, or 0
	Title    string
	Year     int
	Genre    string
	Score    float64 // out of 10, or 0
	Seen     int     // episodes
	Of       int     // the episodes that are out, or 0 when that isn't known
	Ticked   bool
	Gone     bool // no library has it, and nor does an app
	Kept     bool // a library has it for good
	Streamed bool // it's only in a library for the watchlist
	CanUndo  bool
	At       time.Time // or zero
	played   string    // what it's called when what was played of it is taken back
}

// aboutHistory is how many episodes of each show are out, and when those were watched that have no date.
type aboutHistory struct {
	Out map[string]int
	At  map[string]int64
}

// noteHistory finds out what the watch history page shows but has no time to read. The feed can do without.
func (l *learner) noteHistory(ctx context.Context) {
	about := aboutHistory{map[string]int{}, map[string]int64{}}
	for key, v := range l.seen {
		if v.watched && key.Kind == kindShow && v.at.Unix() > 1 {
			about.At[key.ID] = v.at.Unix()
		}
	}
	all, err := l.readHistory(ctx)
	for _, v := range all {
		if err != nil {
			break
		}
		err = l.lookUp(ctx, v, about.Out)
	}
	if err == nil {
		var body []byte
		if body, err = json.Marshal(about); err == nil {
			err = l.store.Cache(ctx, historyKey, body, l.now())
		}
	}
	l.forgetHistory()
	if err != nil {
		l.log.Warn("could not read about everything that was watched", "err", err)
	}
}

// lookUp reads about a title from longer ago than the feed learns from, and how many episodes of a show are out.
func (l *learner) lookUp(ctx context.Context, v Viewed, out map[string]int) error {
	id := v.ID
	if strings.HasPrefix(id, nameless) {
		var err error
		if id, err = l.named(ctx, v.Kind, v.Title, v.Year); err != nil || id == "" {
			return err
		}
	}
	if !strings.HasPrefix(id, inApp) {
		if _, err := l.about(ctx, id); err != nil {
			return err
		}
	}
	var err error
	switch {
	case v.Kind != kindShow:
	case v.App == 0:
		out[id], err = l.outOf(ctx, id)
	default: // which Sonarr knows without asking plex.tv
		out[id], err = cachedFor(ctx, l.Supervisor, "out "+id, readNew, func() (int, error) {
			episodes, err := l.sonarr.Episodes(ctx, v.App)
			return len(slices.DeleteFunc(episodes, func(e arr.Episode) bool { return e.Season == 0 || !l.isOut(e) })), err
		})
	}
	return err
}

// findApps finds what Radarr and Sonarr have of the titles that were watched, and adds what was marked of others.
func (l *learner) findApps(ctx context.Context) error {
	ctx = arr.Recent(ctx)
	ticks, err := l.store.EveryTick(ctx)
	if err != nil {
		return err
	}
	byID := map[owned]feed.Key{}
	for key := range l.seen {
		id, err := l.idOf(ctx, key)
		if err != nil {
			return err
		}
		if id != 0 {
			byID[owned{key.Kind, id}] = key
		}
	}
	add := func(kind string, id, app int, d arr.Details) {
		marked := ticks[l.key(l.forTitle(ctx, kind, d), kind, app)]
		key, ok := byID[owned{kind, id}]
		if !ok {
			if !slices.ContainsFunc(slices.Collect(maps.Values(marked)), func(t store.Tick) bool { return t.Seen }) {
				return
			}
			key = feed.Key{Kind: kind, ID: inApp + strconv.Itoa(app)}
		}
		l.apps[key] = app
		l.details[key] = d
		l.withTicks(l.view(kind, key.ID, d.Title, d.Year), kind, marked)
	}
	if l.radarr != nil {
		movies, err := l.radarr.Movies(ctx)
		if err != nil {
			return err
		}
		for _, m := range movies {
			add(kindFilm, m.TMDB, m.ID, m.Details)
		}
	}
	if l.sonarr != nil {
		series, err := l.sonarr.Series(ctx)
		if err != nil {
			return err
		}
		for _, sh := range series {
			add(kindShow, sh.TVDB, sh.ID, sh.Details)
		}
	}
	return nil
}

// withTicks adds what was marked of a title in an app, some of which Plex may still have to hear of.
func (l *learner) withTicks(v *viewing, kind string, ticks map[int]store.Tick) {
	seen, back := 0, 0
	var at time.Time
	for _, t := range ticks {
		switch {
		case t.Seen:
			if seen++; t.At.After(at) {
				at = t.At
			}
		case !t.Told:
			back++
		}
	}
	if kind == kindShow {
		v.viewed = max(v.viewed-back, seen, 0)
	}
	if seen > 0 && !v.watched {
		v.watched, v.at = true, at
	}
}

// History returns every title that something was watched of, the latest first, from where For You learns. What was
// played before something was taken back is left out.
func (s *Supervisor) History(ctx context.Context) ([]Viewed, error) {
	s.historyLock.Lock()
	defer s.historyLock.Unlock()
	s.mu.Lock()
	last, at := s.history, s.historyAt
	s.mu.Unlock()
	if !at.IsZero() && s.now().Sub(at) < historyFor {
		return slices.Clone(last), nil
	}
	began := s.now()
	out, err := s.readHistory(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	// Something may have been marked while it was read.
	if s.historyAt.Equal(at) {
		s.history, s.historyAt = out, began
	}
	s.mu.Unlock()
	return slices.Clone(out), nil
}

// forgetHistory has it read again, as something was marked.
func (s *Supervisor) forgetHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history, s.historyAt = nil, time.Time{}
}

func (s *Supervisor) readHistory(ctx context.Context) ([]Viewed, error) {
	marks, err := s.store.Marks(ctx)
	if err != nil {
		return nil, err
	}
	l, err := s.newLearner(ctx, marks)
	if err != nil {
		return nil, err
	}
	l.quick = true
	if s.cfg.Plex.URL != "" {
		if err := l.fromServer(ctx); err != nil {
			return nil, err
		}
	}
	if err := l.fromAccount(ctx); err != nil {
		return nil, err
	}
	if err := l.findApps(ctx); err != nil {
		return nil, err
	}
	var about aboutHistory
	if _, err := s.store.ReadCached(ctx, historyKey, &about); err != nil {
		return nil, err
	}
	// What Plex is still to hear of, of titles that no app has.
	pending, err := s.store.Seen(ctx, true)
	if err != nil {
		return nil, err
	}
	marked := map[feed.Key]bool{}
	for _, m := range marks {
		marked[feed.Key{Kind: m.Kind, ID: m.ID}] = m.Mark == store.Seen
	}
	var out []Viewed
	for key, v := range l.seen {
		for _, p := range pending[store.Marked{Kind: key.Kind, ID: key.ID}] {
			if p.State == store.SeenUndone {
				v.viewed--
			}
		}
		if !v.watched || key.Kind == kindShow && v.count() <= 0 {
			continue
		}
		one := Viewed{Kind: key.Kind, ID: key.ID, App: l.apps[key], Title: v.name, Year: v.year, Ticked: !v.played, At: v.at, played: playedAs(key.Kind, l.ids[key], key.ID)}
		real := !strings.HasPrefix(key.ID, nameless) && !strings.HasPrefix(key.ID, inApp)
		one.Gone = one.App == 0 && !l.held[key]
		one.Kept, one.Streamed = l.kept[key], l.held[key] && !l.kept[key]
		one.CanUndo = one.App != 0 || real && (!one.Gone || marked[key])
		if one.At.Unix() <= 1 { // which is how Plex says that it doesn't know
			one.At = time.Time{}
			if at := about.At[key.ID]; at != 0 {
				one.At = time.Unix(at, 0)
			}
		}
		if key.Kind == kindShow {
			one.Seen, one.Of = v.count(), about.Out[key.ID]
			if one.Of > 0 && v.finished(one.Of) {
				one.Seen = one.Of
			}
		}
		if err := l.describe(ctx, key, &one); err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	slices.SortFunc(out, func(a, b Viewed) int {
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(a.Title, b.Title), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// describe adds the genre and the score, from the app or what was read of it earlier.
func (l *learner) describe(ctx context.Context, key feed.Key, one *Viewed) error {
	genres := l.details[key].Genres
	one.Score = float64(l.details[key].Score)
	var a plex.About
	if _, err := l.store.ReadCached(ctx, aboutKey(key.ID), &a); err != nil {
		return err
	}
	if len(genres) == 0 {
		genres = a.GenreNames()
	}
	if genres = sameNames(genres); len(genres) > 0 {
		one.Genre = genres[0]
	}
	one.Score, one.Year = cmp.Or(one.Score, a.TMDBScore()), cmp.Or(one.Year, a.Year)
	return nil
}

func (s *Supervisor) viewedTitle(ctx context.Context, kind, id string) (Viewed, error) {
	all, err := s.History(ctx)
	if err != nil {
		return Viewed{}, err
	}
	i := slices.IndexFunc(all, func(v Viewed) bool { return v.Kind == kind && v.ID == id })
	if i < 0 {
		return Viewed{}, ErrUnknownTitle
	}
	return all[i], nil
}

// HistoryPoster returns the poster of a title in the watch history.
func (s *Supervisor) HistoryPoster(ctx context.Context, kind, id string) ([]byte, error) {
	v, err := s.viewedTitle(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	if v.App != 0 {
		return s.Poster(ctx, kind, v.App)
	}
	if strings.HasPrefix(id, nameless) {
		return nil, ErrUnknownTitle
	}
	a, err := s.about(ctx, id)
	if err != nil {
		return nil, err
	}
	poster := newTitle(feed.Key{Kind: kind, ID: id}, a).Poster
	if poster == "" {
		return nil, ErrUnknownTitle
	}
	return s.plex.Poster(ctx, poster)
}

// HistoryEpisodes returns a show in the watch history, with the episodes of it that are out.
func (s *Supervisor) HistoryEpisodes(ctx context.Context, id string) (Viewed, []Part, error) {
	v, err := s.viewedTitle(ctx, kindShow, id)
	if err != nil {
		return v, nil, err
	}
	var out []Part
	if v.App != 0 {
		episodes, err := s.sonarr.Episodes(ctx, v.App)
		if err != nil {
			return v, nil, err
		}
		for _, e := range episodes {
			if e.Season > 0 && s.isOut(e) {
				out = append(out, Part{e.Season, e.Number})
			}
		}
	} else {
		episodes, err := cachedFor(ctx, s, "episodes "+id, readNew, func() ([]plex.Episode, error) { return s.catalogue.Episodes(ctx, id) })
		if err != nil {
			return v, nil, err
		}
		for _, e := range s.airedOf(episodes) {
			out = append(out, Part{e.Season, e.Number})
		}
	}
	slices.SortFunc(out, Part.compare)
	return v, out, nil
}

func (p Part) compare(o Part) int {
	return cmp.Or(cmp.Compare(p.Season, o.Season), cmp.Compare(p.Episode, o.Episode))
}

// Unwatch takes back that a title in the watch history was watched: all of it, a season, or everything from an
// episode on. The next pass tells Plex, and For You no longer learns from it. No file is deleted.
func (s *Supervisor) Unwatch(ctx context.Context, kind, id string, part Part) error {
	v, err := s.viewedTitle(ctx, kind, id)
	if err != nil {
		return err
	}
	if !v.CanUndo {
		return ErrUnknownTitle
	}
	if v.App != 0 {
		stretch := Stretch{Season: part.Season}
		if part.Episode != 0 {
			episodes, err := s.sonarr.Episodes(ctx, v.App)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(episodes, func(e arr.Episode) bool { return e.Season == part.Season && e.Number == part.Episode })
			if i < 0 {
				return ErrNoSeason
			}
			stretch = Stretch{Episode: episodes[i].ID, Along: true}
		}
		if err := s.MarkWatched(ctx, kind, v.App, stretch, false); err != nil {
			return err
		}
		if s.cfg.DryRun {
			return ErrDryRun
		}
		if strings.HasPrefix(id, inApp) {
			return nil
		}
		// It may have been marked here before the app had it, which would bring it back.
		seen, err := s.store.Seen(ctx, false)
		if err != nil {
			return err
		}
		return s.store.DropSeen(ctx, kind, id, part.back(seen[store.Marked{Kind: kind, ID: id}]))
	}
	if s.limits().On {
		tmdb, tvdb, err := s.knownIDs(ctx, id)
		if err != nil {
			return err
		}
		if ctx, err = s.picked(ctx, kind, arr.Details{Title: v.Title, TMDB: tmdb, TVDB: tvdb}); err != nil {
			return err
		}
	}
	what := "you asked to"
	if kind == kindShow {
		what += ": " + part.backNamed()
	}
	if s.cfg.DryRun {
		return errors.Join(s.act(ctx, "mark unwatched", kind, v.Title, what, nil), ErrDryRun)
	}
	parts := []store.SeenPart{{Plex: id}}
	if kind == kindShow {
		if parts, err = s.partsOf(ctx, id, Part{}); err != nil {
			return err
		}
		if parts = part.back(parts); len(parts) == 0 {
			return ErrNoSeason
		}
	}
	spots := []store.Spot{{}}
	if part != (Part{}) {
		spots = nil
		for _, p := range parts {
			spots = append(spots, store.Spot{p.Season, p.Episode})
		}
	}
	defer s.forgetHistory()
	if err := errors.Join(s.store.Unplay(ctx, v.played, spots, s.now()), s.store.TakeBack(ctx, kind, id, parts)); err != nil {
		return err
	}
	return s.act(ctx, "mark unwatched", kind, v.Title, what, nil)
}

// back returns what is taken back with a part of a show, where an episode stands for what comes after it too.
func (p Part) back(parts []store.SeenPart) []store.SeenPart {
	return slices.DeleteFunc(slices.Clone(parts), func(o store.SeenPart) bool {
		switch {
		case p.Season == 0:
			return false
		case p.Episode == 0:
			return o.Season != p.Season
		}
		return Part{o.Season, o.Episode}.compare(p) < 0
	})
}

func (p Part) backNamed() string {
	if p.Episode == 0 {
		return p.named()
	}
	return fmt.Sprintf("from S%02d E%02d", p.Season, p.Episode)
}
