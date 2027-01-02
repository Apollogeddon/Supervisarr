package supervisor

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

const (
	// pausedFor is how long what was last read of the paused indexers holds, as a whole season asks for each episode.
	pausedFor = time.Minute
	// warnAgain is the least time between two warnings about the same thing, as some is tried every few seconds.
	warnAgain = 10 * time.Minute
)

// pausedSet is the indexers that an app was going without at some time.
type pausedSet struct {
	at    time.Time
	names []string
	until map[string]time.Time // of those that Prowlarr says it of
	err   error
}

// partly is a search that came to nothing without some indexers.
type partly struct {
	kind    string
	without []string
}

// readPaused returns the indexers that a search for a kind of title goes without, which the app's answer doesn't say.
func (s *Supervisor) readPaused(ctx context.Context, kind string) ([]string, error) {
	app := s.apps()[kind]
	if app == nil {
		return nil, nil
	}
	off, err := app.Off(ctx)
	var until map[string]time.Time
	if err == nil && s.prowlarr != nil {
		off, until, err = s.addPaused(ctx, app, off)
	}
	slices.Sort(off)
	s.pausedLock.Lock()
	defer s.pausedLock.Unlock()
	s.paused[kind] = pausedSet{s.now(), off, until, err}
	return off, err
}

// addPaused adds those that Prowlarr answers nothing for, which an app finds out by asking and only says later.
func (s *Supervisor) addPaused(ctx context.Context, app *arr.Client, off []string) (all []string, until map[string]time.Time, err error) {
	paused, err := s.prowlarr.Paused(ctx)
	if err != nil {
		s.log.Debug("could not ask Prowlarr what it has paused", "err", err)
		return off, nil, nil // the app's own word is still worth having
	}
	if len(paused) == 0 {
		return off, nil, nil
	}
	indexers, err := app.Indexers(ctx)
	if err != nil {
		return off, nil, err
	}
	until = map[string]time.Time{}
	for _, i := range indexers {
		at := paused[ownName(i.Name)]
		if !i.CanSearch() || !at.After(s.now()) {
			continue
		}
		if until[i.Name] = at; !slices.Contains(off, i.Name) {
			off = append(off, i.Name)
		}
	}
	return off, until, nil
}

// ownName is what an indexer is called in Prowlarr, which adds its own name to those that it puts in an app.
func ownName(name string) string { return strings.TrimSuffix(name, " (Prowlarr)") }

// Paused is the indexers that a search went without.
type Paused struct {
	Without []string // as the app calls them
	Names   []string // those that it's about, for the user
	// Back is whether all of them are in use again. Until is when that is about to be, or zero when nobody knows.
	Back  bool
	Until time.Time
}

// PausedStill returns how it is now with the indexers that a search went without. It searches nothing.
func (s *Supervisor) PausedStill(ctx context.Context, kind string, without []string) Paused {
	out := Paused{Without: without}
	off, err := s.lately(ctx, kind)
	s.pausedLock.Lock()
	until := s.paused[kind].until
	s.pausedLock.Unlock()
	still := slices.DeleteFunc(slices.Clone(without), func(name string) bool { return err == nil && !slices.Contains(off, name) })
	about := still
	if out.Back = len(still) == 0; out.Back {
		about = without
	}
	known := true
	for _, name := range about {
		out.Names = append(out.Names, ownName(name))
		at, ok := until[name]
		if known = known && ok; at.After(out.Until) {
			out.Until = at
		}
	}
	if !known {
		out.Until = time.Time{}
	}
	return out
}

// lately is readPaused for what asks often.
func (s *Supervisor) lately(ctx context.Context, kind string) ([]string, error) {
	s.pausedLock.Lock()
	last, ok := s.paused[kind]
	s.pausedLock.Unlock()
	if ok && s.now().Sub(last.at) < pausedFor {
		return last.names, last.err
	}
	return s.readPaused(ctx, kind)
}

// back reports whether every indexer that a search went without is in use again.
func (s *Supervisor) back(ctx context.Context, kind string, without []string) bool {
	off, err := s.lately(ctx, kind)
	return err == nil && !slices.ContainsFunc(without, func(name string) bool { return slices.Contains(off, name) })
}

// noteWithout remembers that a search came to nothing without some indexers, so that it's due once they are back.
// A restart forgets, and the search then waits as long as any other.
func (s *Supervisor) noteWithout(key, kind string, without []string) {
	s.pausedLock.Lock()
	defer s.pausedLock.Unlock()
	delete(s.partly, key)
	if len(without) > 0 {
		s.partly[key] = partly{kind, without}
	}
}

// waitsFor returns the indexers that a search is to be done again for.
func (s *Supervisor) waitsFor(key string) (p partly, ok bool) {
	s.pausedLock.Lock()
	defer s.pausedLock.Unlock()
	p, ok = s.partly[key]
	return p, ok
}

// recheck has the apps look at themselves again while one says that an indexer is paused, as it may go on saying so for
// hours after that is over.
func (s *Supervisor) recheck(ctx context.Context) {
	if s.dry(ctx) {
		return
	}
	for _, app := range s.apps() {
		messages, err := app.Messages(ctx)
		if err == nil && slices.ContainsFunc(messages, arr.Message.AboutIndexers) {
			err = app.Recheck(ctx)
		}
		if err != nil {
			s.log.Debug("could not have an app check itself", "err", err)
		}
	}
}

// warnEvery is a warning about something that is tried again and again. what tells it from others with the same message.
func (s *Supervisor) warnEvery(msg, what string, args ...any) {
	key := msg + "\n" + what
	s.mu.Lock()
	last, told := s.warned[key]
	again := !told || s.now().Sub(last) >= warnAgain
	if again {
		s.warned[key] = s.now()
	}
	s.mu.Unlock()
	if again {
		s.log.Warn(msg, args...)
	}
}

func union(a, b []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(slices.Concat(a, b))))
}
