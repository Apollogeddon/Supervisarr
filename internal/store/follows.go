package store

import (
	"context"
	"encoding/json"
	"time"
)

const followsSchema = `
CREATE TABLE IF NOT EXISTS follows (
	key    TEXT PRIMARY KEY,
	follow TEXT NOT NULL
);`

// Follow is a download that was seen on the watchlist, so that its app is to go on with it.
type Follow struct {
	Kind string // movie or series
	ID   int
	At   time.Time
	// Finished is set when it left the watchlist after all of it was watched, which doesn't end it.
	Finished bool
	// Stopped is set when the user ended it while it's on the watchlist.
	Stopped bool
	// Picked is set for a film whose copy the user picked, which its app is to leave alone.
	Picked bool
	// Asked is the missing episodes that its app looks for because of this, by their IDs in Sonarr.
	Asked []int
}

// SetFollow saves one in the place of the one before.
func (s *Store) SetFollow(ctx context.Context, key string, f Follow) error {
	text, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO follows VALUES (?, ?)`, key, string(text))
	return err
}

// Follows returns all of them, by key.
func (s *Store) Follows(ctx context.Context) (map[string]Follow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, follow FROM follows`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Follow{}
	for rows.Next() {
		var key, text string
		if err := rows.Scan(&key, &text); err != nil {
			return nil, err
		}
		var f Follow
		if err := json.Unmarshal([]byte(text), &f); err != nil {
			return nil, err
		}
		out[key] = f
	}
	return out, rows.Err()
}

// DropFollow forgets one.
func (s *Store) DropFollow(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM follows WHERE key = ?`, key)
	return err
}
