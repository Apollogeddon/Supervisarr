package supervisor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// What the user watched or marked as watched is done: it isn't fetched again, whether its file is there or not.
// Plex is asked both on the server and on the account, which remembers after a file is deleted.

// accountEvery is how often plex.tv is asked about the same title.
const accountEvery = 10 * time.Minute

// spot is where an episode is in its show.
type spot struct{ season, number int }

// viewed is what plex.tv last said of a title.
type viewed struct {
	at       time.Time
	count    int
	episodes map[spot]plex.Episode // of a show
	film     time.Time             // when it was watched, or zero
}

// leaves is what the server last said of a show, and how much of it was watched then.
type leaves struct {
	has, seen int
	last      int64
	episodes  []plex.Episode
}

// seen returns the episodes of a show that are done, by their IDs.
func (s *Supervisor) seen(ctx context.Context, series int) (map[int]bool, error) {
	return s.store.SeenEpisodes(ctx, s.key(ctx, kindShow, series), strings.TrimSuffix(s.key(ctx, "episode", 0), "0"))
}

// filmSeen reports whether a film is done. One that was watched before it was added isn't, as it was added to
// watch it again.
func (s *Supervisor) filmSeen(ctx context.Context, m arr.Movie) (bool, error) {
	key := s.key(ctx, kindFilm, m.ID)
	ticks, err := s.store.Ticks(ctx, key)
	if err != nil || !ticks[0].Seen || ticks[0].At.Before(m.Added) {
		return false, err
	}
	again, err := s.store.WantedAgain(ctx, key)
	return !ticks[0].At.Before(again), err
}

// followWatched brings what is known of what the user watched up to date with Plex.
func (s *Supervisor) followWatched(ctx context.Context, lib *library, titles []title) {
	// What was known before still holds after an error.
	const failed = "could not read what you watched from Plex"
	var told map[string]bool
	held, err := s.heldNow(ctx, lib)
	if err != nil {
		s.log.Warn(failed, "err", err)
	} else {
		// First, as Plex would say otherwise until then.
		if told, err = s.tellPlex(ctx, lib, titles, held); err != nil {
			s.log.Warn("could not mark in Plex what you marked as watched, trying again in the next pass", "err", err)
		}
		if err := s.followProgress(ctx, lib, held[kindShow]); err != nil {
			s.log.Warn(failed, "err", err)
		}
	}
	if err := s.followTicks(ctx, lib, titles, held, told); err != nil {
		s.log.Warn(failed, "err", err)
	}
	if err := s.tellSeen(ctx, held); err != nil {
		s.log.Warn("could not mark in Plex what you marked as watched, trying again in the next pass", "err", err)
	}
	if err := s.startAgain(ctx, lib); err != nil {
		s.log.Warn("could not start a show again, trying again in the next pass", "err", err)
	}
}

// heldNow returns what the Plex server has now, of the kinds that there are titles of, or nil without a server.
func (s *Supervisor) heldNow(ctx context.Context, lib *library) (map[string][]plex.Held, error) {
	if s.cfg.Plex.URL == "" {
		return nil, nil
	}
	wants := map[string]bool{
		plex.Movie: slices.ContainsFunc(lib.movies, func(m arr.Movie) bool { return managed(m.Tags, lib.forMovies.Tag) }),
		plex.Show:  slices.ContainsFunc(lib.series, func(sh arr.Series) bool { return managed(sh.Tags, lib.forTV.Tag) }),
	}
	if !wants[plex.Movie] && !wants[plex.Show] {
		return nil, nil
	}
	server := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token)
	libraries, err := server.Libraries(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]plex.Held{}
	for _, l := range libraries {
		if !wants[l.Type] {
			continue
		}
		held, err := server.Contents(ctx, l)
		if err != nil {
			return nil, err
		}
		out[kindOf(l.Type)] = append(out[kindOf(l.Type)], held...)
	}
	return out, nil
}

// inPlexAs is what Plex calls a title: every entry on the server, and the ID that plex.tv has it by, or "".
func inPlexAs(kind string, id int, titles []title, held map[string][]plex.Held) (on []plex.Held, account string) {
	for _, t := range titles {
		if kindOf(t.Type) == kind && t.id == id && id != 0 {
			account = t.RatingKey
		}
	}
	for _, h := range held[kind] {
		tmdb, tvdb := h.IDs()
		if id == 0 || kind == kindFilm && tmdb != id || kind == kindShow && tvdb != id {
			continue
		}
		on = append(on, h)
		if account == "" {
			account = h.PlexID()
		}
	}
	return on, account
}

// followTicks notes what Plex has as watched of the titles on the watchlist. What it can't say stays as it was,
// and so do those that it was just told of, as held is from before that.
func (s *Supervisor) followTicks(ctx context.Context, lib *library, titles []title, held map[string][]plex.Held, told map[string]bool) error {
	var films []arr.Movie
	for _, m := range lib.movies {
		if managed(m.Tags, lib.forMovies.Tag) && !told[s.key(s.forTitle(ctx, kindFilm, m.Details), kindFilm, m.ID)] {
			films = append(films, m)
		}
	}
	var shows []arr.Series
	for _, sh := range lib.series {
		if managed(sh.Tags, lib.forTV.Tag) && !told[s.key(s.forTitle(ctx, kindShow, sh.Details), kindShow, sh.ID)] {
			shows = append(shows, sh)
		}
	}
	var mu sync.Mutex
	var problems []error
	missed := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		problems = append(problems, err)
	}
	_ = together(len(films), func(i int) error {
		on, account := inPlexAs(kindFilm, films[i].TMDB, titles, held)
		if err := s.filmTick(s.forTitle(ctx, kindFilm, films[i].Details), films[i], on, account); err != nil {
			missed(err)
		}
		return ctx.Err()
	})
	_ = together(len(shows), func(i int) error {
		on, account := inPlexAs(kindShow, shows[i].TVDB, titles, held)
		if err := s.showTicks(s.forTitle(ctx, kindShow, shows[i].Details), shows[i], on, account); err != nil {
			missed(err)
		}
		return ctx.Err()
	})
	if len(problems) == 0 {
		return ctx.Err()
	}
	return fmt.Errorf("%d titles, the first: %w", len(problems), problems[0])
}

func (s *Supervisor) filmTick(ctx context.Context, m arr.Movie, on []plex.Held, account string) error {
	key := s.key(ctx, kindFilm, m.ID)
	var last int64
	for _, h := range on {
		if h.Views > 0 {
			last = max(last, h.LastViewed, 1)
		}
	}
	known, err := s.store.Ticks(ctx, key)
	if err != nil {
		return err
	}
	// The account is only asked when the server can't tell: there is no file, or its mark is gone.
	if last == 0 && (!m.HasFile || known[0].Seen) {
		v, err := s.askAccount(ctx, kindFilm, account)
		if err != nil {
			return err
		}
		if !v.film.IsZero() {
			last = v.film.Unix()
		} else if len(on) > 0 && known[0].Seen && account != "" {
			return s.store.ForgetTick(ctx, key, 0)
		}
	}
	if at := time.Unix(last, 0); last > 0 && at.After(known[0].At) {
		return s.store.SetTicks(ctx, key, map[int]store.Tick{0: {Seen: true, Told: true, At: at}})
	}
	return nil
}

func (s *Supervisor) showTicks(ctx context.Context, sh arr.Series, on []plex.Held, account string) error {
	key := s.key(ctx, kindShow, sh.ID)
	known, err := s.store.Ticks(ctx, key)
	if err != nil {
		return err
	}
	ticked, bare := map[spot]int64{}, map[spot]bool{}
	for _, h := range on {
		if h.Viewed == 0 && len(known) == 0 {
			continue
		}
		episodes, err := s.leavesOf(ctx, h)
		if err != nil {
			return err
		}
		for _, e := range episodes {
			if at := (spot{e.Season, e.Number}); e.Views > 0 {
				ticked[at] = max(ticked[at], e.LastViewed, 1)
			} else {
				bare[at] = true
			}
		}
	}
	// What the server says counts even when plex.tv doesn't answer.
	v, accountErr := s.askAccount(ctx, kindShow, account)
	for at, e := range v.episodes {
		if e.Views > 0 {
			ticked[at] = max(ticked[at], e.LastViewed, 1)
		}
	}
	if len(ticked) == 0 && len(known) == 0 {
		return accountErr
	}
	episodes, err := s.sonarr.Episodes(ctx, sh.ID)
	if err != nil {
		return err
	}
	fresh := map[int]store.Tick{}
	for _, e := range episodes {
		at := spot{e.Season, e.Number}
		switch last := ticked[at]; {
		case e.Season == 0:
		case last > 0:
			if t := time.Unix(last, 0); t.After(known[e.ID].At) {
				fresh[e.ID] = store.Tick{Seen: true, Told: true, At: t}
			}
		// Its mark was taken away in Plex, on the server and the account.
		case bare[at] && known[e.ID].Seen && account != "" && accountErr == nil:
			if err := s.store.ForgetTick(ctx, key, e.ID); err != nil {
				return err
			}
		}
	}
	return errors.Join(s.store.SetTicks(ctx, key, fresh), accountErr)
}

// leavesOf returns the episodes that the server has of a show, and only asks when what it says of the show changed.
func (s *Supervisor) leavesOf(ctx context.Context, h plex.Held) ([]plex.Episode, error) {
	s.mu.Lock()
	last, ok := s.leaves[h.RatingKey]
	s.mu.Unlock()
	if ok && last.has == h.Episodes && last.seen == h.Viewed && last.last == h.LastViewed {
		return last.episodes, nil
	}
	episodes, err := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token).HeldEpisodes(ctx, h.RatingKey)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leaves[h.RatingKey] = leaves{h.Episodes, h.Viewed, h.LastViewed, episodes}
	return episodes, nil
}

// askAccount returns what plex.tv has as watched of a title. The number of episodes says whether to ask for them.
func (s *Supervisor) askAccount(ctx context.Context, kind, id string) (viewed, error) {
	if id == "" {
		return viewed{}, nil
	}
	s.mu.Lock()
	last, ok := s.viewed[id]
	s.mu.Unlock()
	if ok && s.now().Sub(last.at) < accountEvery {
		return last, nil
	}
	v, err := s.plex.Viewed(ctx, id)
	if err != nil {
		return last, err
	}
	now := viewed{at: s.now(), count: v.Episodes}
	switch {
	case kind == kindFilm && v.Views > 0:
		now.film = time.Unix(max(v.LastViewed, 1), 0)
	case kind == kindShow && ok && last.count == v.Episodes:
		now.episodes = last.episodes
	case kind == kindShow && v.Episodes > 0:
		episodes, err := s.plex.ViewedEpisodes(ctx, id)
		if err != nil {
			return last, err
		}
		now.episodes = byPlace(episodes)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.viewed[id] = now
	return now, nil
}

func byPlace(episodes []plex.Episode) map[spot]plex.Episode {
	out := map[spot]plex.Episode{}
	for _, e := range episodes {
		out[spot{e.Season, e.Number}] = e
	}
	return out
}

// tellPlex marks in Plex what the user marked here, and returns the titles that it was told of. What fails is
// tried again in the next pass.
func (s *Supervisor) tellPlex(ctx context.Context, lib *library, titles []title, held map[string][]plex.Held) (map[string]bool, error) {
	untold, err := s.store.Untold(ctx)
	if err != nil || len(untold) == 0 {
		return nil, err
	}
	told := map[string]bool{}
	var problems []error
	for _, m := range lib.movies {
		ctx := s.forTitle(ctx, kindFilm, m.Details)
		if ticks := untold[s.key(ctx, kindFilm, m.ID)]; len(ticks) > 0 && !s.dry(ctx) {
			told[s.key(ctx, kindFilm, m.ID)] = true
			on, account := inPlexAs(kindFilm, m.TMDB, titles, held)
			var keys []string
			for _, h := range on {
				keys = append(keys, h.RatingKey)
			}
			problems = append(problems, s.tell(ctx, s.key(ctx, kindFilm, m.ID), 0, ticks[0], keys, account))
			s.forgetViewed(account)
		}
	}
	for _, sh := range lib.series {
		ctx := s.forTitle(ctx, kindShow, sh.Details)
		if ticks := untold[s.key(ctx, kindShow, sh.ID)]; len(ticks) > 0 && !s.dry(ctx) {
			told[s.key(ctx, kindShow, sh.ID)] = true
			on, account := inPlexAs(kindShow, sh.TVDB, titles, held)
			problems = append(problems, s.tellShow(ctx, sh, ticks, on, account))
			s.forgetViewed(account)
		}
	}
	return told, errors.Join(problems...)
}

func (s *Supervisor) tellShow(ctx context.Context, sh arr.Series, ticks map[int]store.Tick, on []plex.Held, account string) error {
	episodes, err := s.sonarr.Episodes(ctx, sh.ID)
	if err != nil {
		return err
	}
	there := map[spot][]string{}
	for _, h := range on {
		has, err := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token).HeldEpisodes(ctx, h.RatingKey)
		if err != nil {
			return err
		}
		for _, e := range has {
			there[spot{e.Season, e.Number}] = append(there[spot{e.Season, e.Number}], e.RatingKey)
		}
	}
	var elsewhere map[spot]plex.Episode
	for _, e := range episodes {
		t, ok := ticks[e.ID]
		if !ok {
			continue
		}
		at := spot{e.Season, e.Number}
		if len(there[at]) == 0 && elsewhere == nil && account != "" {
			all, err := s.plex.ViewedEpisodes(ctx, account)
			if err != nil {
				return err
			}
			elsewhere = byPlace(all)
		}
		if err := s.tell(ctx, s.key(ctx, kindShow, sh.ID), e.ID, t, there[at], elsewhere[at].RatingKey); err != nil {
			return err
		}
	}
	return nil
}

// tell marks one film or episode, on the server when that has it and on the account otherwise. Plex may know neither.
func (s *Supervisor) tell(ctx context.Context, key string, episode int, t store.Tick, on []string, account string) error {
	server := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token)
	for _, one := range on {
		if err := server.MarkHeld(ctx, one, t.Seen); err != nil {
			return err
		}
	}
	if len(on) == 0 && account != "" {
		if err := s.catalogue.MarkViewed(ctx, account, t.Seen); err != nil {
			return err
		}
	}
	return s.store.ToldPlex(ctx, key, episode, t)
}

// forgetViewed has plex.tv asked about a title again, as what it said is out of date.
func (s *Supervisor) forgetViewed(account string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.viewed, account)
}

// Stretch is a part of a title to mark as watched: all of it when it's zero.
type Stretch struct {
	Season  int // or 0
	Episode int // the ID of an episode, or 0
	// Along takes what comes before the episode as well, or after it when unmarking.
	Along bool
	// Some are the IDs of the episodes, when it's not one of those.
	Some []int
}

// covers reports whether an episode is in the stretch, where from is that of Episode.
func (p Stretch) covers(e, from arr.Episode, watched bool) bool {
	switch {
	case len(p.Some) > 0:
		return slices.Contains(p.Some, e.ID)
	case p.Season != 0:
		return e.Season == p.Season
	case p.Episode == 0:
		return true
	case !p.Along:
		return e.ID == p.Episode
	case watched:
		return inOrder(e, from) <= 0
	}
	return inOrder(e, from) >= 0
}

// named is the stretch in the words of a log.
func (p Stretch) named(from arr.Episode, watched bool) string {
	at := fmt.Sprintf("S%02d E%02d", from.Season, from.Number)
	switch {
	case len(p.Some) > 0:
		return countOf(len(p.Some), "episode")
	case p.Season != 0:
		return fmt.Sprintf("season %d", p.Season)
	case p.Episode == 0:
		return "all of it"
	case !p.Along:
		return at
	case watched:
		return "up to " + at
	}
	return "from " + at
}

// MarkWatched marks a title, or some episodes that are out, as watched or not. It deletes nothing, and what was
// deleted stays that way. The next pass tells Plex.
func (s *Supervisor) MarkWatched(ctx context.Context, kind string, id int, part Stretch, watched bool) error {
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	action := map[bool]string{true: "mark watched", false: "mark unwatched"}[watched]
	now := store.Tick{Seen: watched, At: s.now()}
	if kind == kindFilm && s.radarr != nil {
		films, err := s.radarr.Movies(ctx)
		i := slices.IndexFunc(films, func(m arr.Movie) bool { return m.ID == id })
		if err != nil || i < 0 {
			return errors.Join(err, unknownIf(err == nil))
		}
		if err := s.store.SetTicks(ctx, s.key(ctx, kind, id), map[int]store.Tick{0: now}); err != nil {
			return err
		}
		if err := s.unplay(ctx, kind, films[i].TMDB, watched, []store.Spot{{}}); err != nil {
			return err
		}
		return s.act(ctx, action, kind, films[i].Title, "you asked to", nil)
	}
	if kind != kindShow || s.sonarr == nil {
		return ErrUnknownTitle
	}
	shows, err := s.sonarr.Series(ctx)
	i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == id })
	if err != nil || i < 0 {
		return errors.Join(err, unknownIf(err == nil))
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		return err
	}
	var from arr.Episode
	if part.Episode != 0 {
		j := slices.IndexFunc(episodes, func(e arr.Episode) bool { return e.ID == part.Episode })
		if j < 0 {
			return ErrUnknownTitle
		}
		from = episodes[j]
	}
	episodes = slices.DeleteFunc(episodes, func(e arr.Episode) bool { return e.Season == 0 || !s.isOut(e) })
	ticks := map[int]store.Tick{}
	var spots []store.Spot
	for _, e := range episodes {
		if part.covers(e, from, watched) {
			ticks[e.ID] = now
			spots = append(spots, store.Spot{e.Season, e.Number})
		}
	}
	if len(ticks) == 0 {
		return ErrNoSeason
	}
	if len(spots) == len(episodes) {
		spots = []store.Spot{{}} // and the specials
	}
	if !watched {
		if err := s.stepBack(ctx, id, episodes, ticks); err != nil {
			return err
		}
	}
	if err := s.store.SetTicks(ctx, s.key(ctx, kind, id), ticks); err != nil {
		return err
	}
	if err := s.unplay(ctx, kind, shows[i].TVDB, watched, spots); err != nil {
		return err
	}
	s.forShow(ctx, shows[i])
	return s.act(ctx, action, kind, shows[i].Title, "you asked to: "+part.named(from, watched), nil)
}

// unplay has what was played of a title in an app not count any more, if it was marked as unwatched.
func (s *Supervisor) unplay(ctx context.Context, kind string, id int, watched bool, spots []store.Spot) error {
	s.forgetHistory()
	if watched || s.dry(ctx) {
		return nil
	}
	return s.store.Unplay(ctx, playedAs(kind, id, ""), spots, s.now())
}

func unknownIf(unknown bool) error {
	if unknown {
		return ErrUnknownTitle
	}
	return nil
}

// stepBack moves where the user is up to in front of the episodes that aren't watched after all. The others that
// come before it stay done.
func (s *Supervisor) stepBack(ctx context.Context, series int, episodes []arr.Episode, not map[int]store.Tick) error {
	from, err := s.upTo(ctx, series)
	if err != nil {
		return err
	}
	var first *arr.Episode
	done := map[int]store.Tick{}
	for _, e := range episodes {
		if !from.Past(e.Season, e.Number) {
			continue
		}
		if _, ok := not[e.ID]; !ok {
			done[e.ID] = store.Tick{Seen: true, Told: true, At: s.now()}
		} else if first == nil || inOrder(e, *first) < 0 {
			first = &e
		}
	}
	if first == nil {
		return nil
	}
	maps.DeleteFunc(done, func(id int, _ store.Tick) bool {
		return slices.ContainsFunc(episodes, func(e arr.Episode) bool { return e.ID == id && inOrder(e, *first) < 0 })
	})
	if err := s.store.SetTicks(ctx, s.key(ctx, kindShow, series), done); err != nil {
		return err
	}
	return s.store.SetPlace(ctx, s.key(ctx, kindShow, series), store.Place{Season: first.Season, Episode: first.Number, At: s.now()})
}

// addSeen marks what is done in the seasons of a show that its app looks after. Plex is asked now, as no pass does.
func (s *Supervisor) addSeen(ctx context.Context, out *Details) {
	key := s.key(ctx, out.Kind, out.ID)
	known, err := s.store.Ticks(ctx, key)
	if err != nil {
		s.log.Warn("could not read what was watched", "title", out.Title, "err", err)
		return
	}
	on, _ := inPlexAs(out.Kind, appID(out.Kind, out.About), nil, s.contents(ctx))
	if out.Kind == kindFilm {
		out.Seen = filmDone(known[0], on)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, plexTakes)
	defer cancel()
	ticked, err := s.tickedIn(ctx, on)
	if err != nil {
		s.log.Warn("could not read what you watched from Plex", "title", out.Title, "err", err)
	}
	for i, season := range out.Seasons {
		for j, e := range season.Episodes {
			at, ok := ticked[spot{season.Number, e.Number}]
			out.Seasons[i].Episodes[j].Seen = known[e.ID].Seen || ok && !at.Before(known[e.ID].At)
		}
	}
}

// filmDone reports whether a film was watched, by what was marked here and what the server says.
func filmDone(known store.Tick, on []plex.Held) bool {
	return known.Seen || slices.ContainsFunc(on, func(h plex.Held) bool {
		return h.Views > 0 && !time.Unix(h.LastViewed, 0).Before(known.At)
	})
}

// tickedIn returns when each episode of a show was watched, by what the server says.
func (s *Supervisor) tickedIn(ctx context.Context, on []plex.Held) (map[spot]time.Time, error) {
	ticked := map[spot]time.Time{}
	var errs []error
	for _, h := range on {
		if h.Viewed == 0 {
			continue
		}
		episodes, err := s.leavesOf(ctx, h)
		errs = append(errs, err)
		for _, e := range episodes {
			if e.Views > 0 {
				ticked[spot{e.Season, e.Number}] = time.Unix(e.LastViewed, 0)
			}
		}
	}
	return ticked, errors.Join(errs...)
}

// done is whether the latest episode of a show was watched, and what that was worked out from.
type done struct {
	is           bool
	viewed, seen int       // episodes, on the server and by the marks made here
	last         int64     // when one was last watched
	marked       time.Time // when one was last marked
	next         time.Time // when another airs
}

func (s *Supervisor) isDone(series int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done[series].is
}

// readDone works out which of the shows that are kept the user has finished.
func (s *Supervisor) readDone(ctx context.Context, lib *library) {
	for _, sh := range lib.series {
		if ctx.Err() != nil {
			return
		}
		if !managed(sh.Tags, lib.forTV.Tag) {
			s.forShow(ctx, sh)
		}
	}
}

// forShow works out whether the user has finished a show, and only asks for its episodes when something changed.
func (s *Supervisor) forShow(ctx context.Context, sh arr.Series) {
	is, err := s.doneWith(ctx, sh)
	if err != nil { // the next pass tries again
		s.log.Warn("could not read what was watched", "title", sh.Title, "err", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done[sh.ID] = is
}

func (s *Supervisor) doneWith(ctx context.Context, sh arr.Series) (done, error) {
	known, err := s.store.Ticks(ctx, s.key(ctx, kindShow, sh.ID))
	if err != nil {
		return done{}, err
	}
	on, _ := inPlexAs(kindShow, appID(kindShow, sh.Details), nil, s.contents(ctx))
	var now done
	for _, h := range on {
		now.viewed, now.last = now.viewed+h.Viewed, max(now.last, h.LastViewed)
	}
	for _, t := range known {
		if t.Seen {
			now.seen++
		}
		if t.At.After(now.marked) {
			now.marked = t.At
		}
	}
	if sh.NextAiring != nil {
		now.next = *sh.NextAiring
	}
	if now.viewed+now.seen == 0 {
		return now, nil
	}
	s.mu.Lock()
	last := s.done[sh.ID]
	s.mu.Unlock()
	if now.is = last.is; now == last {
		return last, nil
	}
	episodes, err := s.sonarr.Episodes(ctx, sh.ID)
	if err != nil {
		return done{}, err
	}
	ticked, err := s.tickedIn(ctx, on)
	if err != nil {
		return done{}, err
	}
	episodes = slices.DeleteFunc(episodes, func(e arr.Episode) bool { return e.Season == 0 || !s.isOut(e) })
	if now.is = false; len(episodes) > 0 {
		e := slices.MaxFunc(episodes, inOrder)
		at, ok := ticked[spot{e.Season, e.Number}]
		now.is = known[e.ID].Seen || ok && !at.Before(known[e.ID].At)
	}
	return now, nil
}
