package store

import (
	"context"
	"encoding/json"
	"time"
)

const removalsSchema = `
CREATE TABLE IF NOT EXISTS removals (
	key     TEXT PRIMARY KEY,
	removal TEXT NOT NULL
);`

// Removal is a title that the user had removed for good, from before anything is done about it.
type Removal struct {
	Kind   string // movie or series
	ID     int
	Known  int // its ID everywhere: TMDB's or TVDB's
	Title  string
	Theirs bool      // its app looked after it
	Off    time.Time // when it was off the watchlist
	Gone   time.Time // when its app had removed it, files and all
	// Torrents are those that can go once nothing uses them.
	Torrents []Brought
	// Back is set when the user asked for it again meanwhile.
	Back bool
}

// Brought is a torrent that was added for a title.
type Brought struct {
	Hash, Name string
	At         time.Time
}

// Done reports whether nothing is left to do.
func (r Removal) Done() bool { return !r.Gone.IsZero() && len(r.Torrents) == 0 }

// SetRemoval saves one in the place of the one before.
func (s *Store) SetRemoval(ctx context.Context, key string, r Removal) error {
	text, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO removals VALUES (?, ?)`, key, string(text))
	return err
}

// Removals returns all of them, by key.
func (s *Store) Removals(ctx context.Context) (map[string]Removal, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, removal FROM removals`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Removal{}
	for rows.Next() {
		var key, text string
		if err := rows.Scan(&key, &text); err != nil {
			return nil, err
		}
		var r Removal
		if err := json.Unmarshal([]byte(text), &r); err != nil {
			return nil, err
		}
		out[key] = r
	}
	return out, rows.Err()
}

// DropRemoval forgets one.
func (s *Store) DropRemoval(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM removals WHERE key = ?`, key)
	return err
}
