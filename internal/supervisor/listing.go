package supervisor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Whether each title is on the watchlist, for its button. It goes by what the latest pass read, as Plex can take a
// while to answer, and by what was pressed since.

// Listing is whether a title is on the watchlist. It's empty when that isn't known, or can't be changed.
type Listing string

// What a Listing can be.
const (
	OnList  Listing = "on"
	OffList Listing = "off"
)

// listings is what the watchlist had at some time.
type listings struct {
	at time.Time
	on map[store.TitleKey]bool
	// changed is what was put on it or taken off since. Plex may leave that out for a while.
	changed map[store.TitleKey]relisted
}

type relisted struct {
	on bool
	at time.Time
}

// noteListed remembers what a pass read.
func (s *Supervisor) noteListed(titles []title, readAt time.Time) {
	on := map[store.TitleKey]bool{}
	for _, t := range titles {
		if t.id != 0 {
			on[store.TitleKey{Kind: kindOf(t.Type), ID: t.id}] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onList.at, s.onList.on = readAt, on
	for key, c := range s.onList.changed {
		if readAt.After(c.at.Add(plexLag)) {
			delete(s.onList.changed, key)
		}
	}
}

// relist remembers that a title was put on the watchlist, or taken off it.
func (s *Supervisor) relist(kind string, d arr.Details, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.onList.changed == nil {
		s.onList.changed = map[store.TitleKey]relisted{}
	}
	s.onList.changed[store.TitleKey{Kind: kind, ID: appID(kind, d)}] = relisted{on, s.now()}
}

// listing returns whether a title is on the watchlist.
func (s *Supervisor) listing(ctx context.Context, kind string, d arr.Details) Listing {
	key := store.TitleKey{Kind: kind, ID: appID(kind, d)}
	if key.ID == 0 || s.leftOut(s.forTitle(ctx, kind, d)) {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	on := s.onList.on[key]
	if c, ok := s.onList.changed[key]; ok {
		on = c.on
	} else if s.onList.at.IsZero() {
		return ""
	}
	if on {
		return OnList
	}
	return OffList
}

// List puts a title that Radarr or Sonarr has on the Plex watchlist.
func (s *Supervisor) List(ctx context.Context, kind string, id int) error {
	if s.client(kind) == nil || id <= 0 {
		return ErrUnknownTitle
	}
	t, err := s.subject(ctx, kind, id)
	if err != nil {
		return err
	}
	if ctx, err = s.picked(ctx, kind, t.Details); err != nil {
		return err
	}
	key, err := s.onPlex(ctx, Found{Kind: kind, Details: t.Details})
	if err != nil {
		return err
	}
	if err := s.act(ctx, "request", kind, t.Title, "you added it to your watchlist", func() error { return s.plex.AddToWatchlist(ctx, key) }); err != nil {
		return err
	}
	if s.dry(ctx) {
		return ErrDryRun
	}
	s.relist(kind, t.Details, true)
	// One that was unfollowed is followed again, as when it's put back in Plex.
	follow := s.key(ctx, kind, id)
	follows, err := s.store.Follows(ctx)
	if err != nil || !follows[follow].Stopped {
		return err
	}
	return s.store.DropFollow(ctx, follow)
}

// Unlist takes a title off the Plex watchlist, and stops following it. Its files stay. One without files has
// nothing left to be there for: it leaves its app as well, and gone is true.
func (s *Supervisor) Unlist(ctx context.Context, kind string, id int) (gone bool, err error) {
	if s.client(kind) == nil || id <= 0 {
		return false, ErrUnknownTitle
	}
	t, err := s.subject(ctx, kind, id)
	if err != nil {
		return false, err
	}
	if ctx, err = s.picked(ctx, kind, t.Details); err != nil {
		return false, err
	}
	files := t.hasFile
	if kind == kindShow {
		episodes, err := s.sonarr.Episodes(ctx, id)
		if err != nil {
			return false, err
		}
		files = slices.ContainsFunc(episodes, func(e arr.Episode) bool { return e.HasFile })
	}
	if !files {
		err := s.Remove(ctx, kind, id)
		return err == nil, err
	}
	if _, err := s.offWatchlist(ctx, kind, t.Details, "you took it off your watchlist; files kept"); err != nil {
		return false, fmt.Errorf("%w: %w", ErrNoPlex, err)
	}
	if s.dry(ctx) {
		return false, ErrDryRun
	}
	if err := s.StopFollowing(ctx, kind, id); err != nil && !errors.Is(err, ErrNotFollowed) && !errors.Is(err, ErrUnknownTitle) {
		s.log.Warn("could not stop following a title yet, trying again in the next pass", "title", t.Title, "err", err)
	}
	return false, nil
}
