package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/lang"
)

const betterSchema = `
CREATE TABLE IF NOT EXISTS better (
	key  TEXT PRIMARY KEY,
	look TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS results (
	key      TEXT PRIMARY KEY,
	at       INTEGER NOT NULL,
	size     INTEGER NOT NULL,
	rules    TEXT NOT NULL,
	without  TEXT NOT NULL,
	releases BLOB NOT NULL
);`

// Better is the latest look for a better copy of a season, or of a film. Nothing is done with what it found.
type Better struct {
	At     time.Time
	Failed bool   // the search went wrong
	Fails  int    // how many times in a row
	Size   int64  // of what was there, by which it shows when that has changed
	Rules  string // that they were compared by, for the same
	Rated  string // how the app rated what was there, for the same

	// Without is the indexers that were switched off at the time, which may have something better.
	Without []string

	Found bool
	Title string // of the first release
	Parts int    // releases
	// What it is and what was there. The score is the lowest of its episodes', and the quality that of the first.
	Score, HadScore     int
	Weight              int // of the worst quality in it
	Quality, HadQuality string
	NewSize, OldSize    int64
	Episodes            int
	// Gain is how many more points it has, for the average episode.
	Gain int
	// Speaks is set when it's only listed for a language that it adds.
	Speaks bool
	// Guess is set when nothing tells which release a file is, so that its score may be too low.
	Guess bool
	// Languages is what it changes about those that are wanted.
	Languages []lang.Change `json:",omitempty"`

	// Wide is the best pack that this search found for several seasons, which are its Seasons. Its Size is of
	// what there was of all those.
	Wide    *Better `json:",omitempty"`
	Seasons []int   `json:",omitempty"`
}

// SetBetter saves a look in the place of the one before.
func (s *Store) SetBetter(ctx context.Context, key string, b Better) error {
	text, err := json.Marshal(b)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO better VALUES (?, ?)`, key, string(text))
	return err
}

// Better returns the latest look at everything, by key.
func (s *Store) Better(ctx context.Context) (map[string]Better, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, look FROM better`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Better{}
	for rows.Next() {
		var key, text string
		if err := rows.Scan(&key, &text); err != nil {
			return nil, err
		}
		var b Better
		if json.Unmarshal([]byte(text), &b) == nil { // it's looked for again otherwise
			out[key] = b
		}
	}
	return out, rows.Err()
}

// DropBetter forgets a look, and what its search found.
func (s *Store) DropBetter(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM better WHERE key = ?; DELETE FROM results WHERE key = ?`, key, key)
	return err
}

// Results is everything that the latest search for a better copy found.
type Results struct {
	At       time.Time
	Size     int64  // of what was there
	Rules    string // that decide what the app says of each, besides the scores
	Without  []string
	Releases []byte // packed
}

// SetResults saves what a search found in the place of the one before.
func (s *Store) SetResults(ctx context.Context, key string, r Results) error {
	without, err := json.Marshal(r.Without)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO results VALUES (?, ?, ?, ?, ?, ?)`, key, r.At.Unix(), r.Size, r.Rules, string(without), r.Releases)
	return err
}

// Results returns what the latest search found, which is empty without one.
func (s *Store) Results(ctx context.Context, key string) (Results, error) {
	var r Results
	var at int64
	var without string
	err := s.db.QueryRowContext(ctx, `SELECT at, size, rules, without, releases FROM results WHERE key = ?`, key).Scan(&at, &r.Size, &r.Rules, &without, &r.Releases)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	r.At = time.Unix(at, 0)
	return r, json.Unmarshal([]byte(without), &r.Without)
}
