package supervisor

import (
	"context"
	"time"
)

// A title that leaves the watchlist with files stays in its app, for the user to go on watching it, remove it or put
// it back. It has the tag still, as its files are what they were, but nothing more is fetched for it.

// letGoAgain is how old the note of one gets before it's made again, so that it's never pruned.
const letGoAgain = 24 * time.Hour

// letGoKey is where it's noted that a title was let go.
func (s *Supervisor) letGoKey(ctx context.Context, kind string, id int) string {
	return s.key(ctx, "let-go/"+kind, id)
}

func (s *Supervisor) isLetGo(ctx context.Context, kind string, id int) (bool, error) {
	at, err := s.store.LastSearch(ctx, s.letGoKey(ctx, kind, id))
	return !at.IsZero(), err
}

// noteLetGo notes that a title is let go, unless that was noted lately.
func (s *Supervisor) noteLetGo(ctx context.Context, kind string, id int) error {
	key := s.letGoKey(ctx, kind, id)
	at, err := s.store.LastSearch(ctx, key)
	if err != nil || s.now().Sub(at) < letGoAgain {
		return err
	}
	return s.store.SetSearched(ctx, key, s.now())
}
