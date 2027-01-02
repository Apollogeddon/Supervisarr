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
	if err == nil && s.prowlarr != nil {
		off, err = s.addPaused(ctx, app, off)
	}
	slices.Sort(off)
	s.pausedLock.Lock()
	defer s.pausedLock.Unlock()
	s.paused[kind] = pausedSet{s.now(), off, err}
	return off, err
}

// addPaused adds those that Prowlarr answers nothing for, which an app finds out by asking and only says later.
func (s *Supervisor) addPaused(ctx context.Context, app *arr.Client, off []string) ([]string, error) {
	until, err := s.prowlarr.Paused(ctx)
	if err != nil {
		s.log.Debug("could not ask Prowlarr what it has paused", "err", err)
		return off, nil // the app's own word is still worth having
	}
	if len(until) == 0 {
		return off, nil
	}
	indexers, err := app.Indexers(ctx)
	if err != nil {
		return off, err
	}
	for _, i := range indexers {
		// Prowlarr adds its own name to those that it puts in an app.
		at := until[strings.TrimSuffix(i.Name, " (Prowlarr)")]
		if i.CanSearch() && at.After(s.now()) && !slices.Contains(off, i.Name) {
			off = append(off, i.Name)
		}
	}
	return off, nil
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
