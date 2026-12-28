package supervisor

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// With watchlist.only set, supervisarr is live for a few titles and in a dry run for the rest. What
// is done for a title carries that in its context, and whatever doesn't say is a dry run. So a
// change that forgets to say can only do too little.

// ErrNotLive refuses to act on a title that watchlist.only leaves out.
var ErrNotLive = errors.New("the title isn't in watchlist.only")

type liveKey struct{}

// dry reports whether nothing may change, for the title that ctx is for.
func (s *Supervisor) dry(ctx context.Context) bool {
	if preview, _ := ctx.Value(previewKey{}).(bool); s.cfg.DryRun || preview {
		return true
	}
	live, _ := ctx.Value(liveKey{}).(bool)
	return len(s.cfg.Watchlist.Only) > 0 && !live
}

// leftOut reports whether the title that ctx is for is one that watchlist.only leaves out.
func (s *Supervisor) leftOut(ctx context.Context) bool { return s.limits().On && s.dry(ctx) }

// mayWrite stops every change to an app in a dry run, in case it wasn't stopped before.
func (s *Supervisor) mayWrite(ctx context.Context) error {
	if s.dry(ctx) {
		return ErrDryRun
	}
	return nil
}

// serverWide is for settings that aren't about one title, which the live ones rely on.
func serverWide(ctx context.Context) context.Context { return context.WithValue(ctx, liveKey{}, true) }

// forTitle returns the context for what is done about a title.
func (s *Supervisor) forTitle(ctx context.Context, kind string, d arr.Details) context.Context {
	return s.forID(ctx, kind, appID(kind, d), d.Title)
}

func (s *Supervisor) forID(ctx context.Context, kind string, id int, name string) context.Context {
	return context.WithValue(ctx, liveKey{}, s.isLive(kind, id, name))
}

// appID is the ID that a title has everywhere: TMDB's for a movie, and TVDB's for a show.
func appID(kind string, d arr.Details) int {
	if kind == kindFilm {
		return d.TMDB
	}
	return d.TVDB
}

// idIn returns the title that an entry of watchlist.only names by its ID.
func idIn(entry string) (titleKey, bool) {
	entry = strings.TrimSpace(entry)
	for prefix, kind := range map[string]string{"tmdb:": kindFilm, "tvdb:": kindShow} {
		if len(entry) > len(prefix) && strings.EqualFold(entry[:len(prefix)], prefix) {
			id, err := strconv.Atoi(strings.TrimSpace(entry[len(prefix):]))
			return titleKey{kind, id}, err == nil
		}
	}
	return titleKey{}, false
}

func sameName(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

// isLive reports whether supervisarr really acts on a title.
func (s *Supervisor) isLive(kind string, id int, name string) bool {
	if s.cfg.DryRun || len(s.cfg.Watchlist.Only) == 0 {
		return !s.cfg.DryRun
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.cfg.Watchlist.Only, func(entry string) bool {
		if key, ok := idIn(entry); ok {
			return id != 0 && key == titleKey{kind, id}
		}
		if s.unsure[entry] {
			return false
		}
		// Radarr and Sonarr may call it something else than Plex, or have another by that name.
		if found := s.named[entry]; len(found) > 0 {
			return found[titleKey{kind, id}]
		}
		return sameName(entry, name)
	})
}

// findLive looks up which titles on the watchlist are the ones in watchlist.only. One that leaves
// the watchlist later is still the same title. A name that could be more than one makes none of them live,
// as the wrong one would be acted on.
func (s *Supervisor) findLive(titles []title, lib *library) {
	if s.cfg.DryRun || len(s.cfg.Watchlist.Only) == 0 {
		return
	}
	live := map[titleKey]bool{}
	for _, entry := range s.cfg.Watchlist.Only {
		found, unknown := false, false
		want, byID := idIn(entry)
		for _, t := range titles {
			key := titleKey{kindFilm, t.id}
			if t.Type == plex.Show {
				key.kind = kindShow
			}
			if byID && key != want || !byID && !sameName(entry, t.Title) {
				continue
			}
			found = true
			if t.id == 0 {
				unknown = true
				continue
			}
			if byID {
				live[key] = true
				continue
			}
			s.mu.Lock()
			if s.named[entry] == nil {
				s.named[entry] = map[titleKey]bool{}
			}
			s.named[entry][key] = true
			s.mu.Unlock()
		}
		if !byID {
			s.mu.Lock()
			named := slices.Collect(maps.Keys(s.named[entry]))
			unsure := unknown || len(named) > 1 || len(named) == 0 && lib.called(entry) > 1
			s.unsure[entry] = unsure
			s.mu.Unlock()
			switch {
			case unknown:
				s.warnOnce("Plex has no ID for "+strconv.Quote(entry)+" yet, which is in watchlist.only, so it isn't live: use tmdb:ID or tvdb:ID instead", "entry", entry)
			case unsure:
				s.warnOnce(strconv.Quote(entry)+" in watchlist.only could be more than one title, so it makes none live: use tmdb:ID or tvdb:ID instead", "entry", entry)
			case found:
				live[named[0]] = true
			}
		}
		if !found {
			s.warnOnce("nothing on the watchlist is called "+strconv.Quote(entry)+", which is in watchlist.only", "entry", entry)
		}
	}
	s.mu.Lock()
	s.live, s.liveKnown = len(live), true
	s.mu.Unlock()
}

// called is how many of the titles that supervisarr manages have a name.
func (l *library) called(name string) int {
	n := 0
	for _, m := range l.movies {
		if managed(m.Tags, l.forMovies.Tag) && sameName(m.Title, name) {
			n++
		}
	}
	for _, sh := range l.series {
		if managed(sh.Tags, l.forTV.Tag) && sameName(sh.Title, name) {
			n++
		}
	}
	return n
}

// Limits says how much of the watchlist supervisarr is live for.
type Limits struct {
	On     bool // whether it's only some titles
	Known  bool // whether Titles is, which takes a pass
	Titles int
}

func (s *Supervisor) limits() Limits {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Limits{On: !s.cfg.DryRun && len(s.cfg.Watchlist.Only) > 0, Known: s.liveKnown, Titles: s.live}
}

// pressed returns the context for a button on a title, and refuses for one that isn't live: a button that
// seems to work and does nothing would be worse, and one that works would not be a trial any more.
func (s *Supervisor) pressed(ctx context.Context, kind string, id int) (context.Context, error) {
	if !s.limits().On {
		return ctx, nil
	}
	var titles []arr.Details
	switch {
	case kind == kindFilm && s.radarr != nil:
		movies, err := s.radarr.Movies(ctx)
		if err != nil {
			return ctx, err
		}
		for _, m := range movies {
			if m.ID == id {
				titles = append(titles, m.Details)
			}
		}
	case kind == kindShow && s.sonarr != nil:
		shows, err := s.sonarr.Series(ctx)
		if err != nil {
			return ctx, err
		}
		for _, sh := range shows {
			if sh.ID == id {
				titles = append(titles, sh.Details)
			}
		}
	}
	if len(titles) == 0 {
		return ctx, ErrUnknownTitle
	}
	return s.picked(ctx, kind, titles[0])
}

// picked is like pressed, for a title that supervisarr may not have yet.
func (s *Supervisor) picked(ctx context.Context, kind string, d arr.Details) (context.Context, error) {
	if ctx = s.forTitle(ctx, kind, d); s.leftOut(ctx) {
		return ctx, ErrNotLive
	}
	return ctx, nil
}
