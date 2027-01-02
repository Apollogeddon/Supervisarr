package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// What the user saw elsewhere, or so long ago that no app has it, is marked as watched on For You or in a
// search. That goes to the Plex account, teaches the next suggestions, and is where the two rows of titles that
// the user knows come from, with what the account has as watched itself.

const (
	// A show can be picked up again after enoughSeen episodes, once it was left for leftFor.
	enoughSeen = 4
	leftFor    = 60 * 24 * time.Hour
	// longAgo is when a title can be watched again.
	longAgo = 365 * 24 * time.Hour
	// maxAgain is how many of them are read about for each of the two rows.
	maxAgain = 40
	// pickRounds is how often the titles that the account turns out to have as watched make way for others.
	pickRounds = 3
)

// Part is how much of a show was watched: all of it when it's zero, a season, or everything up to an episode.
type Part struct{ Season, Episode int }

func (p Part) has(e plex.Episode) bool {
	switch {
	case p.Season == 0:
		return true
	case p.Episode == 0:
		return e.Season == p.Season
	}
	return e.Season < p.Season || e.Season == p.Season && e.Number <= p.Episode
}

func (p Part) named() string {
	switch {
	case p.Season == 0:
		return "all of it"
	case p.Episode == 0:
		return fmt.Sprintf("season %d", p.Season)
	}
	return fmt.Sprintf("up to S%02d E%02d", p.Season, p.Episode)
}

// SeeTitle marks a title that plex.tv knows as watched, and the next pass tells Plex. Nothing is added.
func (s *Supervisor) SeeTitle(ctx context.Context, kind, id string, part Part) error {
	a, err := s.about(ctx, id)
	if err != nil {
		return err
	}
	if a.Title == "" || kindOf(strings.ToLower(a.Type)) != kind {
		return ErrUnknownTitle
	}
	parts := []store.SeenPart{{Plex: id}}
	what := "you asked to"
	if kind == kindShow {
		if parts, err = s.partsOf(ctx, id, part); err != nil {
			return err
		}
		what += ": " + part.named()
	}
	t := newTitle(feed.Key{Kind: kind, ID: id}, a)
	if s.limits().On {
		tmdb, tvdb := a.IDs()
		if ctx, err = s.picked(ctx, kind, arr.Details{Title: t.Name, TMDB: tmdb, TVDB: tvdb}); err != nil {
			return err
		}
	}
	if s.cfg.DryRun { // nothing is kept, or Plex would be told once the dry run is over
		return errors.Join(s.act(ctx, "mark watched", kind, t.Name, what, nil), ErrDryRun)
	}
	defer s.forgetHistory()
	if err := s.store.SetSeen(ctx, store.Marked{Kind: kind, ID: id, Title: t.Name, Year: t.Year, At: s.now()}, parts); err != nil {
		return err
	}
	return s.act(ctx, "mark watched", kind, t.Name, what, nil)
}

// UnseeTitle takes that back.
func (s *Supervisor) UnseeTitle(ctx context.Context, kind, id string) error {
	marks, err := s.marked(ctx)
	if err != nil {
		return err
	}
	m, ok := marks[feed.Key{Kind: kind, ID: id}]
	if !ok || m.Mark != store.Seen {
		return ErrUnknownTitle
	}
	defer s.forgetHistory()
	if err := s.store.Unsee(ctx, kind, id); err != nil {
		return err
	}
	tmdb, tvdb, err := s.knownIDs(ctx, id)
	if err != nil {
		return err
	}
	ctx = s.forTitle(ctx, kind, arr.Details{Title: m.Title, TMDB: tmdb, TVDB: tvdb})
	return s.act(ctx, "mark unwatched", kind, m.Title, "you asked to", nil)
}

// partsOf returns the episodes of a show that are out and in a part of it, with what Plex has of them.
func (s *Supervisor) partsOf(ctx context.Context, id string, part Part) ([]store.SeenPart, error) {
	episodes, err := s.plex.ViewedEpisodes(ctx, id)
	if err != nil {
		return nil, err
	}
	var out []store.SeenPart
	for _, e := range s.airedOf(episodes) {
		if !part.has(e) {
			continue
		}
		p := store.SeenPart{Season: e.Season, Episode: e.Number, Plex: e.RatingKey}
		if e.Views > 0 {
			p.State = store.SeenBefore
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, ErrNoSeason
	}
	return out, nil
}

// airedOf leaves out specials and what isn't out yet.
func (s *Supervisor) airedOf(episodes []plex.Episode) []plex.Episode {
	return slices.DeleteFunc(slices.Clone(episodes), func(e plex.Episode) bool {
		return e.Season < 1 || e.Number < 1 || e.Date().IsZero() || e.Date().After(s.now())
	})
}

// tellSeen tells Plex of what was marked, and of what was taken back: the account, and the server for what that
// has. What fails is tried again in the next pass.
func (s *Supervisor) tellSeen(ctx context.Context, held map[string][]plex.Held) error {
	seen, err := s.store.Seen(ctx, true)
	if err != nil {
		return err
	}
	marks, err := s.store.Marks(ctx)
	if err != nil {
		return err
	}
	for _, m := range marks {
		of := store.Marked{Kind: m.Kind, ID: m.ID}
		if m.Mark != store.Seen || len(seen[of]) > 0 {
			continue
		}
		// From before 0.42, which kept no more than that.
		parts := []store.SeenPart{{Plex: m.ID}}
		if m.Kind == kindShow {
			if parts, err = s.partsOf(ctx, m.ID, Part{}); errors.Is(err, ErrNoSeason) {
				continue
			} else if err != nil {
				return err
			}
		}
		if err := s.store.SetSeen(ctx, m, parts); err != nil {
			return err
		}
		seen[of] = parts
	}
	for of, parts := range seen {
		left := slices.DeleteFunc(parts, func(p store.SeenPart) bool { return p.State == store.SeenTold || p.State == store.SeenBefore })
		if len(left) == 0 {
			continue
		}
		tmdb, tvdb, err := s.knownIDs(ctx, of.ID)
		if err != nil {
			return err
		}
		if ctx := s.forTitle(ctx, of.Kind, arr.Details{TMDB: tmdb, TVDB: tvdb}); s.leftOut(ctx) || s.dry(ctx) {
			continue
		}
		there, err := s.heldAs(ctx, of, held[of.Kind])
		if err != nil {
			return err
		}
		for _, p := range left {
			for _, key := range there[spot{p.Season, p.Episode}] {
				if err := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token).MarkHeld(ctx, key, p.State == store.SeenHere); err != nil {
					return err
				}
			}
			if err := s.catalogue.MarkViewed(ctx, p.Plex, p.State == store.SeenHere); err != nil {
				return err
			}
			if err := s.store.ToldSeen(ctx, of.Kind, of.ID, p); err != nil {
				return err
			}
		}
		s.forgetViewed(of.ID)
		if err := s.store.Outdate(ctx, accountKey(of.ID)); err != nil {
			return err
		}
	}
	return nil
}

// heldAs returns what the server has a title by, or each of its episodes.
func (s *Supervisor) heldAs(ctx context.Context, of store.Marked, held []plex.Held) (map[spot][]string, error) {
	out := map[spot][]string{}
	for _, h := range held {
		switch {
		case h.PlexID() != of.ID:
		case of.Kind == kindFilm:
			out[spot{}] = append(out[spot{}], h.RatingKey)
		default:
			episodes, err := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token).HeldEpisodes(ctx, h.RatingKey)
			if err != nil {
				return nil, err
			}
			for _, e := range episodes {
				out[spot{e.Season, e.Number}] = append(out[spot{e.Season, e.Number}], e.RatingKey)
			}
		}
	}
	return out, nil
}

// onAccount is what the Plex account has as watched of a title.
type onAccount struct {
	Last     int64
	Episodes [][2]int // the season and number of each, of a show
}

// leaveOut leaves out what was taken back since this was read.
func (o *onAccount) leaveOut(taken store.Unplayed) {
	at := time.Unix(o.Last, 0)
	if len(taken) == 0 || o.Last == 0 {
		return
	}
	had := len(o.Episodes)
	o.Episodes = slices.DeleteFunc(o.Episodes, func(e [2]int) bool { return !taken.Counts(e, at) })
	if !taken.Counts(store.Spot{}, at) || had > 0 && len(o.Episodes) == 0 {
		*o = onAccount{}
	}
}

func accountKey(id string) string { return "account " + id }

func (l *learner) onAccount(ctx context.Context, kind, id string, long time.Duration) (onAccount, error) {
	return cachedFor(ctx, l.Supervisor, accountKey(id), long, func() (onAccount, error) {
		var out onAccount
		if err := l.sleep(ctx, creditPause); err != nil {
			return out, err
		}
		v, err := l.plex.Viewed(ctx, id)
		if err != nil || v.Views == 0 && v.Episodes == 0 {
			return out, err
		}
		out.Last = max(v.LastViewed, 1)
		if kind != kindShow {
			return out, nil
		}
		episodes, err := l.plex.ViewedEpisodes(ctx, id)
		for _, e := range episodes {
			if e.Views > 0 && e.Season > 0 {
				out.Episodes = append(out.Episodes, [2]int{e.Season, e.Number})
			}
		}
		return out, err
	})
}

// fromAccount adds what the user marked as watched, and what the account has of the titles that the server
// doesn't. The feed can do without the latter, so a failure is only logged.
func (l *learner) fromAccount(ctx context.Context) error {
	seen, err := l.store.Seen(ctx, false)
	if err != nil {
		return err
	}
	var down error
	kept := l.marks[:0:0]
	for _, m := range l.marks {
		key, parts := feed.Key{Kind: m.Kind, ID: m.ID}, seen[store.Marked{Kind: m.Kind, ID: m.ID}]
		if m.Mark != store.Seen && (m.Mark == store.NotInterested || l.held[key]) {
			kept = append(kept, m)
			continue
		}
		long := readNew
		if m.Mark == store.Seen {
			long = feedRetry
		}
		var on onAccount
		if l.quick {
			if _, err := l.store.ReadCached(ctx, accountKey(m.ID), &on); err != nil {
				return err
			}
		} else if down == nil {
			on, down = l.onAccount(ctx, m.Kind, m.ID, long)
		}
		taken, err := l.taken(ctx, key)
		if err != nil {
			return err
		}
		on.leaveOut(taken)
		if m.Mark == store.Seen && down == nil && !l.quick {
			if parts, err = l.stillSeen(ctx, m, parts, on); err != nil {
				return err
			}
			if parts == nil && len(seen[store.Marked{Kind: m.Kind, ID: m.ID}]) > 0 {
				continue // it was unticked in Plex
			}
		}
		kept = append(kept, m)
		if m.Mark != store.Seen && on.Last == 0 {
			continue
		}
		v := l.view(m.Kind, m.ID, m.Title, m.Year)
		v.watched = true
		for _, p := range parts {
			v.done[spot{p.Season, p.Episode}] = true
		}
		for _, e := range on.Episodes {
			v.done[spot{e[0], e[1]}] = true
		}
		switch at := time.Unix(on.Last, 0); {
		case m.Mark == store.Seen && !v.played:
			v.marked, v.at = true, m.At
		case at.After(v.at):
			v.at = at
		}
	}
	l.marks = kept
	if down != nil {
		l.log.Warn("could not read what your Plex account has as watched", "err", down)
	}
	return nil
}

// stillSeen returns what was marked of a title, without what Plex was told of and doesn't have any more.
func (l *learner) stillSeen(ctx context.Context, m store.Marked, parts []store.SeenPart, on onAccount) ([]store.SeenPart, error) {
	var left, gone []store.SeenPart
	for _, p := range parts {
		there := on.Last > 0 && (m.Kind == kindFilm || slices.Contains(on.Episodes, [2]int{p.Season, p.Episode}))
		if p.State == store.SeenHere || there {
			left = append(left, p)
		} else {
			gone = append(gone, p)
		}
	}
	if len(gone) == 0 {
		return left, nil
	}
	return left, l.store.DropSeen(ctx, m.Kind, m.ID, gone)
}

// again fills the two rows of titles that the user knows: shows they stopped partway, and what they finished
// long ago. These are suggested whether a library has them or not.
func (l *learner) again(ctx context.Context, in *feed.Input) error {
	in.PickUp, in.Rewatch = map[feed.Key]feed.Again{}, map[feed.Key]feed.Again{}
	not := map[feed.Key]bool{}
	for _, m := range l.marks {
		not[feed.Key{Kind: m.Kind, ID: m.ID}] = m.Mark == store.NotInterested
	}
	type candidate struct {
		feed.Key
		*viewing
		like float64
	}
	var stopped, done []candidate
	for key, v := range l.seen {
		_, wanted := l.wanted[key]
		like := v.like(key.Kind, l.now(), l.cfg.ForYou)
		if !v.watched || wanted || not[key] || !l.has(key.Kind) || like <= 0 || v.rating > 0 && v.rating < 6 {
			continue
		}
		left := l.now().Sub(v.at)
		// Those that are known to be finished, or not, would only take the places of others.
		known, finished := key.Kind == kindShow && v.out > 0, v.finished(v.out)
		if key.Kind == kindShow && (!known || !finished) && v.count() >= enoughSeen && (left > leftFor || v.marked) {
			stopped = append(stopped, candidate{key, v, like})
		}
		if left > longAgo && (!known || finished) {
			done = append(done, candidate{key, v, like})
		}
	}
	most := func(all []candidate) []candidate {
		slices.SortFunc(all, func(a, b candidate) int {
			return cmp.Or(cmp.Compare(b.like, a.like), b.at.Compare(a.at), cmp.Compare(a.ID, b.ID))
		})
		return all[:min(len(all), maxAgain)]
	}
	add := func(to map[feed.Key]feed.Again, c candidate, value float64, reason string) error {
		a, err := l.about(ctx, c.ID)
		if err != nil || a.Title == "" {
			return err
		}
		t := newTitle(c.Key, a)
		to[c.Key] = feed.Again{Title: t, Reason: reason, Value: c.like + value + t.Score/5, Ready: l.held[c.Key]}
		return nil
	}
	for _, c := range most(stopped) {
		out, err := l.outOf(ctx, c.ID)
		if err != nil {
			return err
		}
		if out == 0 || c.finished(out) {
			continue
		}
		how := fmt.Sprintf("You stopped %s in", countOf(c.count(), "episode"))
		if c.played {
			how = fmt.Sprintf("You stopped %s ago, %s in", roughly(l.now().Sub(c.at)), countOf(c.count(), "episode"))
		}
		years := l.now().Sub(c.at).Hours() / longAgo.Hours()
		if err := add(in.PickUp, c, float64(c.count())/float64(out)+1/(1+years), how); err != nil {
			return err
		}
	}
	for _, c := range most(done) {
		if c.Kind == kindShow {
			if out, err := l.outOf(ctx, c.ID); err != nil {
				return err
			} else if out == 0 || !c.finished(out) {
				continue
			}
		}
		if err := add(in.Rewatch, c, 0, "You finished it a while ago"); err != nil {
			return err
		}
	}
	return nil
}

// outOf returns how many episodes of a show are out.
func (l *learner) outOf(ctx context.Context, id string) (int, error) {
	episodes, err := cachedFor(ctx, l.Supervisor, "episodes "+id, readNew, func() ([]plex.Episode, error) { return l.catalogue.Episodes(ctx, id) })
	return len(l.airedOf(episodes)), err
}

// count is how many episodes of a show were watched, by whichever knows of the most.
func (v viewing) count() int {
	all := map[spot]bool{}
	for e := range v.episodes {
		all[e] = true
	}
	for e := range v.done {
		all[e] = true
	}
	return max(len(all), v.viewed)
}

// finished allows for a few episodes that Plex counts otherwise than the server.
func (v viewing) finished(out int) bool { return v.count() >= out-out/50 }

// roughly says how long something took, in months or years.
func roughly(d time.Duration) string {
	months := int(math.Round(d.Hours() / 24 / 30.4))
	if months < 24 {
		return countOf(max(months, 1), "month")
	}
	return countOf(months/12, "year")
}

// withoutSeen makes the rows again without the suggestions that the account has as watched, as there are too
// many candidates to ask about them all.
func (l *learner) withoutSeen(ctx context.Context, in *feed.Input, made savedFeed) (savedFeed, error) {
	for range pickRounds {
		var found []store.Marked
		for _, row := range made.Rows {
			for _, p := range row.Picks {
				if p.Again || p.Ready || p.Released.After(l.now()) {
					continue
				}
				on, err := l.onAccount(ctx, p.Kind, p.ID, readNew)
				if err != nil {
					l.log.Warn("could not read whether your Plex account has the suggestions as watched", "err", err)
					return made, nil
				}
				if on.Last > 0 {
					found = append(found, store.Marked{Kind: p.Kind, ID: p.ID, Title: p.Name, Year: p.Year, Mark: store.Had, At: l.now()})
				}
			}
		}
		if len(found) == 0 {
			return made, nil
		}
		if err := l.store.Remember(ctx, found); err != nil {
			return made, err
		}
		for _, m := range found {
			key := feed.Key{Kind: m.Kind, ID: m.ID}
			delete(in.Titles, key)
			for g, titles := range in.Found {
				in.Found[g] = slices.DeleteFunc(titles, func(t feed.Title) bool { return t.Key == key })
			}
		}
		var err error
		if made, err = l.build(ctx, in); err != nil {
			return made, err
		}
	}
	return made, nil
}

// restartKey is for a show that was picked to watch again.
func restartKey(tvdb int) string { return fmt.Sprintf("restart %d", tvdb) }

// startAgain has the shows that were picked to watch again fetched from their first episode, as what was
// watched isn't otherwise.
func (s *Supervisor) startAgain(ctx context.Context, lib *library) error {
	for _, sh := range lib.series {
		at, err := s.store.LastSearch(ctx, restartKey(sh.TVDB))
		if err != nil {
			return err
		}
		if at.IsZero() || !managed(sh.Tags, lib.forTV.Tag) || s.dry(s.forTitle(ctx, kindShow, sh.Details)) {
			continue
		}
		episodes, err := s.sonarr.Episodes(ctx, sh.ID)
		if err != nil {
			return err
		}
		episodes = slices.DeleteFunc(episodes, func(e arr.Episode) bool { return e.Season == 0 })
		if len(episodes) == 0 {
			continue // Sonarr is still reading about it
		}
		if err := s.StartFrom(ctx, kindShow, sh.ID, slices.MinFunc(episodes, inOrder).ID); err != nil {
			return err
		}
		if err := s.store.ForgetSearches(ctx, restartKey(sh.TVDB)); err != nil {
			return err
		}
	}
	return nil
}
