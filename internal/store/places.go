package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"time"
)

const placesSchema = `
CREATE TABLE IF NOT EXISTS places (
	key     TEXT PRIMARY KEY,
	season  INTEGER NOT NULL,
	episode INTEGER NOT NULL,
	seen    INTEGER NOT NULL,
	at      INTEGER NOT NULL
);`

// Place is where the user is up to in a show. The zero Place is before the first episode.
type Place struct {
	Season, Episode int
	Seen            bool // the episode was watched, rather than picked to start from
	At              time.Time
}

// Past reports whether an episode comes before what the user is to watch next.
func (p Place) Past(season, episode int) bool {
	c := cmp.Or(cmp.Compare(season, p.Season), cmp.Compare(episode, p.Episode))
	return c < 0 || c == 0 && p.Seen
}

// Place returns where the user is up to in a show.
func (s *Store) Place(ctx context.Context, key string) (Place, error) {
	var p Place
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT season, episode, seen, at FROM places WHERE key = ?`, key).Scan(&p.Season, &p.Episode, &p.Seen, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Place{}, nil
	}
	p.At = time.Unix(at, 0)
	return p, err
}

// SetPlace saves where the user is up to in a show, unless something newer is known.
func (s *Store) SetPlace(ctx context.Context, key string, p Place) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO places VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET season = excluded.season, episode = excluded.episode, seen = excluded.seen, at = excluded.at
		WHERE excluded.at >= places.at`, key, p.Season, p.Episode, p.Seen, p.At.Unix())
	return err
}
