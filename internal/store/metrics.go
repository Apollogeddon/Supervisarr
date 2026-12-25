package store

import (
	"context"
	"time"
)

// Times are Unix seconds. Season and episode are 0 when the search or grab wasn't for one.
const metricsSchema = `
CREATE TABLE IF NOT EXISTS search_log (
	id       INTEGER PRIMARY KEY,
	at       INTEGER NOT NULL,
	kind     TEXT NOT NULL,
	title_id INTEGER NOT NULL,
	title    TEXT NOT NULL,
	season   INTEGER NOT NULL,
	episode  INTEGER NOT NULL,
	found    INTEGER NOT NULL,
	approved INTEGER NOT NULL,
	outcome  TEXT NOT NULL,
	reason   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS search_log_at ON search_log (at);
CREATE TABLE IF NOT EXISTS grabs (
	id           INTEGER PRIMARY KEY,
	at           INTEGER NOT NULL,
	kind         TEXT NOT NULL,
	title_id     INTEGER NOT NULL,
	title        TEXT NOT NULL,
	season       INTEGER NOT NULL,
	episode      INTEGER NOT NULL,
	release      TEXT NOT NULL,
	quality      TEXT NOT NULL,
	indexer      TEXT NOT NULL,
	seeders      INTEGER NOT NULL,
	enough_seeds INTEGER NOT NULL,
	pack         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS grabs_at ON grabs (at);
CREATE TABLE IF NOT EXISTS waits (
	key   TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	since INTEGER NOT NULL,
	ready INTEGER
);`

// Target is what a search or grab was for.
type Target struct {
	Kind    string // movie or series
	ID      int
	Title   string
	Season  int
	Episode int
}

// Outcome is how a search ended.
type Outcome string

// The outcomes.
const (
	Grabbed  Outcome = "grabbed"
	Empty    Outcome = "empty"    // no releases at all
	Rejected Outcome = "rejected" // every release was turned down by the quality profile or another rule
	Unwanted Outcome = "unwanted" // the approved releases didn't fit the episodes wanted
	Refused  Outcome = "refused"  // the releases tried could not be grabbed
	Broken   Outcome = "broken"   // the search itself failed
)

// Search is a finished search.
type Search struct {
	Target
	At              time.Time
	Found, Approved int
	Outcome         Outcome
	Reason          string // the most common reason for turning releases down
}

// LogSearch saves a finished search.
func (s *Store) LogSearch(ctx context.Context, e Search) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO search_log (at, kind, title_id, title, season, episode, found, approved, outcome, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.At.Unix(), e.Kind, e.ID, e.Title, e.Season, e.Episode, e.Found, e.Approved, e.Outcome, e.Reason)
	return err
}

// Grab is a release that was sent to the download client.
type Grab struct {
	Target
	At                        time.Time
	Release, Quality, Indexer string
	Seeders                   int
	EnoughSeeds, Pack         bool
}

// LogGrab saves a grab.
func (s *Store) LogGrab(ctx context.Context, g Grab) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO grabs (at, kind, title_id, title, season, episode, release, quality, indexer, seeders, enough_seeds, pack)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.At.Unix(), g.Kind, g.ID, g.Title, g.Season, g.Episode, g.Release, g.Quality, g.Indexer, g.Seeders, g.EnoughSeeds, g.Pack)
	return err
}

// Waits returns every title whose wait is recorded, and whether it's over.
func (s *Store) Waits(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, ready IS NOT NULL FROM waits`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var key string
		var over bool
		if err := rows.Scan(&key, &over); err != nil {
			return nil, err
		}
		out[key] = over
	}
	return out, rows.Err()
}

// StartWait records that a title has been wanted, and out, since then.
func (s *Store) StartWait(ctx context.Context, key, title string, since time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO waits (key, title, since) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET since = excluded.since WHERE ready IS NULL`, key, title, since.Unix())
	return err
}

// EndWait records when a title could first be watched.
func (s *Store) EndWait(ctx context.Context, key string, ready time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE waits SET ready = MAX(since, ?) WHERE key = ? AND ready IS NULL`, ready.Unix(), key)
	return err
}
