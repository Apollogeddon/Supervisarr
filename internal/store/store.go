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
CREATE INDEX IF NOT EXISTS decisions_at ON decisions (at);` + metricsSchema + swapsSchema + eventsSchema + feedSchema + placesSchema + packsSchema + keepsSchema + asksSchema + replacingSchema + betterSchema + followsSchema + removalsSchema + keepOffsSchema + savingsSchema + knownSchema + leftStreamsSchema + leftTorrentsSchema + watchedSchema + findsSchema

// Store is a SQLite database.
type Store struct{ db *sql.DB }

// Decision is something supervisarr did, or in dry-run mode would have done, and why.
type Decision struct {
	At     time.Time
	DryRun bool
	Action string
	Kind   string // movie or series, or empty when it's neither or from before this was kept
	Title  string
	Reason string
}

// Open opens the database in dir, creating it if needed. A test can pass "synchronous(OFF)" to not wait for the disk.
func Open(ctx context.Context, dir string, pragmas ...string) (*Store, error) {
	file := filepath.Join(dir, "supervisarr.db") + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	for _, p := range pragmas {
		file += "&_pragma=" + p
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// SQLite takes one writer at a time.
	db.SetMaxOpenConns(1)
	// Together, as each on its own waits for the disk.
	if _, err := db.ExecContext(ctx, "BEGIN;"+schema+";COMMIT;"); err != nil {
		return nil, errors.Join(fmt.Errorf("prepare database in %s: %w", dir, err), db.Close())
	}
	if err := upgrade(ctx, db); err != nil {
		return nil, errors.Join(fmt.Errorf("upgrade database in %s: %w", dir, err), db.Close())
	}
	return &Store{db: db}, nil
}

// upgrade changes the tables of a database from an older version.
func upgrade(ctx context.Context, db *sql.DB) error {
	there, err := hasColumn(ctx, db, "decisions", "kind")
	if err != nil {
		return err
	}
	if !there {
		if _, err := db.ExecContext(ctx, `ALTER TABLE decisions ADD COLUMN kind TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// Until 0.20 these had suggestions that were fetched for rows in Plex.
	_, err = db.ExecContext(ctx, `DROP TABLE IF EXISTS picks; DROP TABLE IF EXISTS pick_rows`)
	return err
}

func hasColumn(ctx context.Context, db *sql.DB, table, column string) (there bool, err error) {
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&there)
	return there, err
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

// when reads a time by its key, or the zero time if there is none.
func (s *Store) when(ctx context.Context, query, key string) (time.Time, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, query, key).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return time.Unix(at, 0), err
}

// LastSearch is when key was last searched for, or the zero time.
func (s *Store) LastSearch(ctx context.Context, key string) (time.Time, error) {
	return s.when(ctx, `SELECT at FROM searches WHERE key = ?`, key)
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
	return s.when(ctx, `SELECT at FROM against WHERE key = ?`, key)
}

// WantAgain records that the user asked for a deleted title back.
func (s *Store) WantAgain(ctx context.Context, key string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO against VALUES (?, ?)`, key, at.Unix())
	return err
}

// Record saves a decision.
func (s *Store) Record(ctx context.Context, d Decision) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO decisions (at, dry_run, action, kind, title, reason) VALUES (?, ?, ?, ?, ?, ?)`,
		d.At.Unix(), d.DryRun, d.Action, d.Kind, d.Title, d.Reason)
	return err
}

const selectDecisions = `SELECT at, dry_run, action, kind, title, reason FROM decisions `

// Decisions returns the latest decisions, newest first.
func (s *Store) Decisions(ctx context.Context, limit int) ([]Decision, error) {
	return s.decisions(ctx, selectDecisions+`ORDER BY id DESC LIMIT ?`, limit)
}

// DecisionsAbout returns the latest decisions about a title and, for a show, its episodes, which
// are named after it. Newest first.
func (s *Store) DecisionsAbout(ctx context.Context, kind, title string, limit int) ([]Decision, error) {
	return s.decisions(ctx, selectDecisions+`WHERE kind IN (?1, '') AND (title = ?2 OR ?1 = 'series' AND substr(title, 1, length(?2)) = ?2
		AND substr(title, length(?2) + 1) GLOB ' S[0-9]*E[0-9]*') ORDER BY id DESC LIMIT ?3`, kind, title, limit)
}

func (s *Store) decisions(ctx context.Context, query string, args ...any) ([]Decision, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Decision
	for rows.Next() {
		var d Decision
		var at int64
		if err := rows.Scan(&at, &d.DryRun, &d.Action, &d.Kind, &d.Title, &d.Reason); err != nil {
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
		{`DELETE FROM searches WHERE at < ? AND key NOT LIKE 'torrent/%'`, t},
		{`DELETE FROM searches WHERE at < ?`, metrics}, // whether a torrent may go is needed for as long as a file from it
		{`DELETE FROM progress WHERE seen < ?`, t},
		{`DELETE FROM swapped WHERE at < ?`, metrics},
		{`DELETE FROM search_log WHERE at < ?`, metrics},
		{`DELETE FROM grabs WHERE at < ?`, metrics},
		{`DELETE FROM events WHERE at < ?`, metrics},
		{`DELETE FROM waits WHERE ready < ?`, metrics},
	} {
		if _, err := s.db.ExecContext(ctx, d.query, d.before.Unix()); err != nil {
			return err
		}
	}
	return nil
}
