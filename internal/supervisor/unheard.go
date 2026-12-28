package supervisor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

// errUnheard means that the answer to a grab was lost, so that a release may be on its way.
var errUnheard = errors.New("no answer to a grab, looking for its download later")

const (
	// unheardTries is how many seconds a grab gets to turn up after its answer was lost.
	unheardTries = 5
	// unheardFor is how long a grab whose answer was lost is looked for before the same release is sent again.
	unheardFor = 24 * time.Hour
)

// unheardKey is where the releases are kept whose grab had no answer.
func (s *Supervisor) unheardKey(ctx context.Context, kind string, id int) string {
	return s.key(ctx, "unheard/"+kind, id)
}

// grabOnce sends a release to an app. When the answer is lost it looks whether the app has it, and returns errUnheard
// if it doesn't know. By the next try the queue has it, unless it wasn't grabbed after all.
func (s *Supervisor) grabOnce(ctx context.Context, kind string, id int, r arr.Release, send func() error) error {
	key := s.unheardKey(ctx, kind, id)
	before, err := s.store.SwappedOut(ctx, key)
	if err != nil {
		return err
	}
	if slices.Contains(before, r.Title) {
		if there, err := s.onItsWayAs(ctx, kind, id, r.Title, s.now().Add(-unheardFor)); err != nil || there {
			return err
		}
	}
	at := s.now()
	if err = send(); err == nil || !mayHaveGrabbed(err) {
		return err
	}
	lost := fmt.Errorf("%w: %w", errUnheard, err)
	// So that its files are checked once it turns up.
	if err := s.store.SwapOut(context.WithoutCancel(ctx), key, r.Title, at); err != nil {
		return errors.Join(lost, err)
	}
	for range unheardTries {
		if there, err := s.onItsWayAs(ctx, kind, id, r.Title, at.Add(-time.Minute)); there || err != nil {
			if there {
				return nil
			}
			return lost
		}
		if err := s.sleep(ctx, time.Second); err != nil {
			return lost
		}
	}
	return lost
}

// onItsWayAs reports whether an app grabbed a release since then, and still has it in its queue.
func (s *Supervisor) onItsWayAs(ctx context.Context, kind string, id int, release string, since time.Time) (bool, error) {
	past, err := s.pastOf(ctx, kind, id)
	if err != nil {
		return false, err
	}
	hash := past.GrabbedAs(release, since)
	if hash == "" {
		return false, nil
	}
	queued, err := s.client(kind).Queued(ctx)
	return slices.ContainsFunc(queued, func(q arr.Queued) bool { return strings.EqualFold(q.Hash, hash) }), err
}
