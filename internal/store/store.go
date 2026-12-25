// Package store keeps what supervisarr can't read back from Plex, Radarr or Sonarr.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" driver, in pure Go
)

const schema = `
CREATE TABLE IF NOT EXISTS plex_ids (
	rating_key TEXT PRIMARY KEY,
	tmdb       INTEGER NOT NULL,
	tvdb       INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS searches (
	key TEXT PRIMARY KEY,
	at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS against (
	key TEXT PRIMARY KEY,
	at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS decisions (
	id      INTEGER PRIMARY KEY,
	at      INTEGER NOT NULL,
	dry_run INTEGER NOT NULL,
	action  TEXT NOT NULL,
	title   TEXT NOT NULL,
	reason  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS decisions_at ON decisions (at);` + metricsSchema

// Store is a SQLite database.
type Store struct{ db *sql.DB }

// Decision is something supervisarr did, or in dry-run mode would have done, and why.
type Decision struct {
	At     time.Time
	DryRun bool
	Action string
	Title  string
	Reason string
}

// Open opens the database in dir, creating it if needed.
func Open(ctx context.Context, dir string) (*Store, error) {
	db, err := sql.Open("sqlite", filepath.Join(dir, "supervisarr.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// SQLite takes one writer at a time.
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, errors.Join(fmt.Errorf("prepare database in %s: %w", dir, err), db.Close())
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// PlexIDs returns the IDs saved for a Plex title.
func (s *Store) PlexIDs(ctx context.Context, ratingKey string) (tmdb, tvdb int, ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT tmdb, tvdb FROM plex_ids WHERE rating_key = ?`, ratingKey).Scan(&tmdb, &tvdb)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	return tmdb, tvdb, err == nil, err
}

// SavePlexIDs saves the IDs of a Plex title.
func (s *Store) SavePlexIDs(ctx context.Context, ratingKey string, tmdb, tvdb int) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO plex_ids VALUES (?, ?, ?)`, ratingKey, tmdb, tvdb)
	return err
}

// LastSearch is when key was last searched for, or the zero time.
func (s *Store) LastSearch(ctx context.Context, key string) (time.Time, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT at FROM searches WHERE key = ?`, key).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return time.Unix(at, 0), err
}

// SetSearched records a search for key.
func (s *Store) SetSearched(ctx context.Context, key string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO searches VALUES (?, ?)`, key, at.Unix())
	return err
}

// ForgetSearches makes every key due for a search again.
func (s *Store) ForgetSearches(ctx context.Context, keys ...string) error {
	for _, key := range keys {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM searches WHERE key = ?`, key); err != nil {
			return err
		}
	}
	return nil
}

// WantedAgain is when the user last asked for a deleted title back, or the zero time.
func (s *Store) WantedAgain(ctx context.Context, key string) (time.Time, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT at FROM against WHERE key = ?`, key).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return time.Unix(at, 0), err
}

// WantAgain records that the user asked for a deleted title back.
func (s *Store) WantAgain(ctx context.Context, key string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO against VALUES (?, ?)`, key, at.Unix())
	return err
}

// Record saves a decision.
func (s *Store) Record(ctx context.Context, d Decision) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO decisions (at, dry_run, action, title, reason) VALUES (?, ?, ?, ?, ?)`,
		d.At.Unix(), d.DryRun, d.Action, d.Title, d.Reason)
	return err
}

// Decisions returns the latest decisions, newest first.
func (s *Store) Decisions(ctx context.Context, limit int) ([]Decision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, dry_run, action, title, reason FROM decisions ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Decision
	for rows.Next() {
		var d Decision
		var at int64
		if err := rows.Scan(&at, &d.DryRun, &d.Action, &d.Title, &d.Reason); err != nil {
			return nil, err
		}
		d.At = time.Unix(at, 0)
		out = append(out, d)
	}
	return out, rows.Err()
}

// Prune drops decisions and searches from before t, and metrics from before metrics.
func (s *Store) Prune(ctx context.Context, t, metrics time.Time) error {
	for _, d := range []struct {
		query  string
		before time.Time
	}{
		{`DELETE FROM decisions WHERE at < ?`, t},
		{`DELETE FROM searches WHERE at < ?`, t},
		{`DELETE FROM search_log WHERE at < ?`, metrics},
		{`DELETE FROM grabs WHERE at < ?`, metrics},
		{`DELETE FROM waits WHERE ready < ?`, metrics},
	} {
		if _, err := s.db.ExecContext(ctx, d.query, d.before.Unix()); err != nil {
			return err
		}
	}
	return nil
}
