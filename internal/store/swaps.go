package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const swapsSchema = `
CREATE TABLE IF NOT EXISTS swapped (
	key     TEXT NOT NULL,
	release TEXT NOT NULL,
	at      INTEGER NOT NULL,
	PRIMARY KEY (key, release)
);
CREATE TABLE IF NOT EXISTS progress (
	key       TEXT PRIMARY KEY,
	remaining INTEGER NOT NULL,
	since     INTEGER NOT NULL,
	seen      INTEGER NOT NULL
);`

// SwapOut records a release that must not be chosen for a title again.
func (s *Store) SwapOut(ctx context.Context, key, release string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO swapped VALUES (?, ?, ?)`, key, release, at.Unix())
	return err
}

// SwappedOut returns the releases that must not be chosen for a title.
func (s *Store) SwappedOut(ctx context.Context, key string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT release FROM swapped WHERE key = ?`, key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// SeeProgress records how much of a download remains, and returns since when that hasn't changed.
// It starts over when the download was last seen longer than gap ago, as nobody was watching.
func (s *Store) SeeProgress(ctx context.Context, key string, remaining int64, now time.Time, gap time.Duration) (time.Time, error) {
	var before, since, seen int64
	err := s.db.QueryRowContext(ctx, `SELECT remaining, since, seen FROM progress WHERE key = ?`, key).Scan(&before, &since, &seen)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return now, err
	}
	if err != nil || before != remaining || now.Sub(time.Unix(seen, 0)) > gap {
		since = now.Unix()
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO progress VALUES (?, ?, ?, ?)`, key, remaining, since, now.Unix())
	return time.Unix(since, 0), err
}
