package supervisor

import (
	"context"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
)

// A title that is deleted in Radarr or Sonarr itself takes its history along, and looks like one that was never
// added. So what they had of the watchlist is remembered, until it leaves that or the user asks for it.

// offFor is how long a doubtful watchlist has to leave a title out before that is believed.
const offFor = time.Hour

// noteKnown remembers the titles on the watchlist that the apps have. Not those that are being removed.
func (s *Supervisor) noteKnown(ctx context.Context, titles []title, lib *library, removed removals) error {
	known, err := s.store.Known(ctx)
	if err != nil {
		return err
	}
	there := lib.known()
	for _, t := range titles {
		key := store.TitleKey{Kind: kindOf(t.Type), ID: t.id}
		if k, ok := known[key]; !there[key] || removed.has(key) || ok && k == (store.Known{}) {
			continue
		}
		if err := s.store.SetKnown(ctx, key, store.Known{}); err != nil {
			return err
		}
	}
	return nil
}

// deleted returns the titles on the watchlist that were deleted in their app, and so aren't added again. An app that
// leaves out titles that it has looks the same, and those are fine once it lists them again.
func (s *Supervisor) deleted(ctx context.Context, titles []title, lib *library, removed removals) (map[store.TitleKey]bool, error) {
	known, err := s.store.Known(ctx)
	if err != nil {
		return nil, err
	}
	there, listed, doubtful := lib.known(), map[store.TitleKey]string{}, len(titles) == 0
	for _, t := range titles {
		listed[store.TitleKey{Kind: kindOf(t.Type), ID: t.id}] = t.Title
		doubtful = doubtful || t.id == 0
	}
	off := 0
	gone, untold := map[store.TitleKey]bool{}, []store.TitleKey{}
	for key, k := range known {
		if _, on := listed[key]; !on {
			off++
		} else if !there[key] && !removed.has(key) {
			gone[key] = true
			if !k.Told {
				untold = append(untold, key)
			}
		}
	}
	doubtful = doubtful || off > maxRemovals
	for key, k := range known {
		_, on := listed[key]
		now := k
		switch now.Gone = gone[key]; {
		case on:
			now.Off = time.Time{}
		case !doubtful || !k.Off.IsZero() && s.now().Sub(k.Off) >= offFor:
			if err := s.store.ForgetKnown(ctx, key); err != nil {
				return nil, err
			}
			continue
		case k.Off.IsZero():
			now.Off = s.now()
		}
		// Only at a second look, as it may just have been left out of one answer.
		if tell := k.Gone && now.Gone && !k.Told; tell && len(untold) <= maxRemovals {
			ctx := s.forID(ctx, key.Kind, key.ID, listed[key])
			if err := s.act(ctx, "not add", key.Kind, listed[key], "take it off your watchlist and put it back, or search for it here, to have it again", nil); err != nil {
				return nil, err
			}
			now.Told = true
		} else if tell {
			s.warnOnce("not adding titles again that Radarr or Sonarr had, as many are gone at once. Take one off the watchlist and put it back to have it again", "titles", len(untold))
		}
		if !now.Gone {
			now.Told = false
		}
		if now != k {
			if err := s.store.ChangeKnown(ctx, key, now); err != nil {
				return nil, err
			}
		}
	}
	return gone, nil
}

// known is every title that the apps have, by its ID everywhere.
func (l *library) known() map[store.TitleKey]bool {
	out := map[store.TitleKey]bool{}
	for _, m := range l.movies {
		out[store.TitleKey{Kind: kindFilm, ID: m.TMDB}] = true
	}
	for _, sh := range l.series {
		out[store.TitleKey{Kind: kindShow, ID: sh.TVDB}] = true
	}
	delete(out, store.TitleKey{Kind: kindFilm})
	delete(out, store.TitleKey{Kind: kindShow})
	return out
}
