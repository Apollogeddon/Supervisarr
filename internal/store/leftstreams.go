package store

import (
	"context"
	"encoding/json"
	"time"
)

const leftStreamsSchema = `
CREATE TABLE IF NOT EXISTS leftstreams (
	key     TEXT PRIMARY KEY,
	streams TEXT NOT NULL
);`

// LeftStreams are the streams of a title that is kept since, which go once a kept copy is in their place.
type LeftStreams struct {
	Kind   string // movie or series
	ID     int
	Title  string
	Known  int // its ID everywhere: TMDB's or TVDB's
	At     time.Time
	Folder string // that they are in
	Files  []LeftStream
}

// LeftStream is one file of them.
type LeftStream struct {
	Path     string // all of it
	File     int    // its ID, when its app had it
	Episodes []int  // or 0 for a film
	Hash     string // the torrent that it's from
}

// SetLeftStreams saves those of a title in the place of the ones before.
func (s *Store) SetLeftStreams(ctx context.Context, key string, l LeftStreams) error {
	text, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO leftstreams VALUES (?, ?)`, key, string(text))
	return err
}

// LeftStreams returns all of them, by key.
func (s *Store) LeftStreams(ctx context.Context) (map[string]LeftStreams, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, streams FROM leftstreams`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]LeftStreams{}
	for rows.Next() {
		var key, text string
		if err := rows.Scan(&key, &text); err != nil {
			return nil, err
		}
		var l LeftStreams
		if err := json.Unmarshal([]byte(text), &l); err != nil {
			return nil, err
		}
		out[key] = l
	}
	return out, rows.Err()
}

// DropLeftStreams forgets those of a title.
func (s *Store) DropLeftStreams(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM leftstreams WHERE key = ?`, key)
	return err
}
