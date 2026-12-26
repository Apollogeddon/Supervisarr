package store

import (
	"context"
	"time"
)

const asksSchema = `
CREATE TABLE IF NOT EXISTS asks (
	show    TEXT NOT NULL,
	episode INTEGER NOT NULL,
	at      INTEGER NOT NULL,
	PRIMARY KEY (show, episode)
);`

// Ask records that the user wants an episode of a show, wherever they are up to in it.
func (s *Store) Ask(ctx context.Context, show string, episode int, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO asks VALUES (?, ?, ?)`, show, episode, at.Unix())
	return err
}

// Asks returns when the user asked for each episode of a show, by its ID.
func (s *Store) Asks(ctx context.Context, show string) (map[int]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT episode, at FROM asks WHERE show = ?`, show)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int]time.Time{}
	for rows.Next() {
		var episode int
		var at int64
		if err := rows.Scan(&episode, &at); err != nil {
			return nil, err
		}
		out[episode] = time.Unix(at, 0)
	}
	return out, rows.Err()
}
