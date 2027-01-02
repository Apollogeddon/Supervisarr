package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const feedSchema = `
CREATE TABLE IF NOT EXISTS feed (
	id   INTEGER PRIMARY KEY CHECK (id = 1),
	at   INTEGER NOT NULL,
	body BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS feed_marks (
	kind  TEXT NOT NULL,
	id    TEXT NOT NULL,
	title TEXT NOT NULL,
	year  INTEGER NOT NULL,
	mark  TEXT NOT NULL,
	at    INTEGER NOT NULL,
	PRIMARY KEY (kind, id)
);
CREATE TABLE IF NOT EXISTS feed_cache (
	key  TEXT PRIMARY KEY,
	at   INTEGER NOT NULL,
	body BLOB NOT NULL
);`

// Mark is why a title isn't suggested.
type Mark string

// The marks.
const (
	Had           Mark = "had" // it was in a library or on the watchlist once, or was watched
	Added         Mark = "added"
	Seen          Mark = "seen"
	NotInterested Mark = "not interested"
)

// Marked is a title that isn't suggested.
type Marked struct {
	Kind  string // movie or series
	ID    string // Plex's
	Title string
	Year  int // or 0
	Mark  Mark
	At    time.Time
}

// Feed returns the last feed that was saved, or nil and the zero time.
func (s *Store) Feed(ctx context.Context) ([]byte, time.Time, error) {
	var body []byte
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT body, at FROM feed`).Scan(&body, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	return body, time.Unix(at, 0), err
}

// SaveFeed replaces the feed.
func (s *Store) SaveFeed(ctx context.Context, body []byte, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO feed VALUES (1, ?, ?)`, at.Unix(), body)
	return err
}

// Marks returns every title that isn't to be suggested, newest first.
func (s *Store) Marks(ctx context.Context) ([]Marked, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, id, title, year, mark, at FROM feed_marks ORDER BY at DESC, kind, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Marked
	for rows.Next() {
		var m Marked
		var at int64
		if err := rows.Scan(&m.Kind, &m.ID, &m.Title, &m.Year, &m.Mark, &at); err != nil {
			return nil, err
		}
		m.At = time.Unix(at, 0)
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetMark marks a title, whatever its mark was.
func (s *Store) SetMark(ctx context.Context, m Marked) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO feed_marks (kind, id, title, year, mark, at) VALUES (?, ?, ?, ?, ?, ?)`,
		m.Kind, m.ID, m.Title, m.Year, m.Mark, m.At.Unix())
	return err
}

// Remember marks the titles that have no mark yet.
func (s *Store) Remember(ctx context.Context, titles []Marked) error {
	return s.together(ctx, func(tx *sql.Tx) error {
		for _, m := range titles {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO feed_marks (kind, id, title, year, mark, at) VALUES (?, ?, ?, ?, ?, ?)`,
				m.Kind, m.ID, m.Title, m.Year, m.Mark, m.At.Unix()); err != nil {
				return err
			}
		}
		return nil
	})
}

// Cached returns what Cache kept under key since then, or nil.
func (s *Store) Cached(ctx context.Context, key string, since time.Time) ([]byte, error) {
	var body []byte
	err := s.db.QueryRowContext(ctx, `SELECT body FROM feed_cache WHERE key = ? AND at >= ?`, key, since.Unix()).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return body, err
}

// ReadCached reads what Cache kept under key into out, however old it is, and reports whether there was any.
func (s *Store) ReadCached(ctx context.Context, key string, out any) (bool, error) {
	body, err := s.Cached(ctx, key, time.Time{})
	if err != nil || len(body) == 0 {
		return false, err
	}
	return true, json.Unmarshal(body, out)
}

// EachCached goes through what was cached under the keys that start with prefix, in their order.
func (s *Store) EachCached(ctx context.Context, prefix string, do func(key string, body []byte) error) error {
	rows, err := s.db.QueryContext(ctx, `SELECT key, body FROM feed_cache WHERE substr(key, 1, length(?)) = ? ORDER BY key`, prefix, prefix)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var body []byte
		if err := rows.Scan(&key, &body); err != nil {
			return err
		}
		if err := do(key, body); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Cache keeps something that was read online for the feed.
func (s *Store) Cache(ctx context.Context, key string, body []byte, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO feed_cache VALUES (?, ?, ?)`, key, at.Unix(), body)
	return err
}

// DropCached forgets what was cached before then.
func (s *Store) DropCached(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM feed_cache WHERE at < ?`, before.Unix())
	return err
}

// together makes many changes at once, which is far quicker than one by one.
func (s *Store) together(ctx context.Context, change func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := change(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}
