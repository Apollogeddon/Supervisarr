package store

import (
	"context"
	"time"
)

const keepsSchema = `
CREATE TABLE IF NOT EXISTS keeps (
	key  TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	id   INTEGER NOT NULL,
	at   INTEGER NOT NULL
);`

// Keep is a title that the user asked to keep, until all of that is done.
type Keep struct {
	Kind string // movie or series
	ID   int
	At   time.Time
}

// AddKeep notes that the user asked to keep a title.
func (s *Store) AddKeep(ctx context.Context, key string, k Keep) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO keeps VALUES (?, ?, ?, ?)`, key, k.Kind, k.ID, k.At.Unix())
	return err
}

// Keeps returns what is still to be done, by key.
func (s *Store) Keeps(ctx context.Context) (map[string]Keep, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, kind, id, at FROM keeps`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Keep{}
	for rows.Next() {
		var key string
		var k Keep
		var at int64
		if err := rows.Scan(&key, &k.Kind, &k.ID, &at); err != nil {
			return nil, err
		}
		k.At = time.Unix(at, 0)
		out[key] = k
	}
	return out, rows.Err()
}

// DropKeep forgets one, as it's done.
func (s *Store) DropKeep(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM keeps WHERE key = ?`, key)
	return err
}
