package store

import (
	"context"
	"database/sql"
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

// GrabbedReleases returns the names of the releases that were grabbed for a title.
func (s *Store) GrabbedReleases(ctx context.Context, kind string, id int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT release FROM grabs WHERE kind = ? AND title_id = ?`, kind, id)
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

// TitleKey names a title in Radarr or Sonarr.
type TitleKey struct {
	Kind string
	ID   int
}

// LatestGrabs returns the latest grab for each title.
func (s *Store) LatestGrabs(ctx context.Context) (map[TitleKey]Grab, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, title_id, title, at, release, quality, seeders FROM grabs
		WHERE id IN (SELECT MAX(id) FROM grabs GROUP BY kind, title_id)`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[TitleKey]Grab{}
	for rows.Next() {
		var g Grab
		var at int64
		if err := rows.Scan(&g.Kind, &g.ID, &g.Title, &at, &g.Release, &g.Quality, &g.Seeders); err != nil {
			return nil, err
		}
		g.At = time.Unix(at, 0)
		out[TitleKey{g.Kind, g.ID}] = g
	}
	return out, rows.Err()
}

// LatestRejections returns why each title's latest search turned most releases down.
func (s *Store) LatestRejections(ctx context.Context) (map[TitleKey]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, title_id, reason FROM search_log
		WHERE id IN (SELECT MAX(id) FROM search_log GROUP BY kind, title_id)`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[TitleKey]string{}
	for rows.Next() {
		var key TitleKey
		var reason string
		if err := rows.Scan(&key.Kind, &key.ID, &reason); err != nil {
			return nil, err
		}
		out[key] = reason
	}
	return out, rows.Err()
}

// Took returns how long each title that arrived after t took.
func (s *Store) Took(ctx context.Context, t time.Time) ([]time.Duration, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ready - since FROM waits WHERE ready > ?`, t.Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []time.Duration
	for rows.Next() {
		var seconds int64
		if err := rows.Scan(&seconds); err != nil {
			return nil, err
		}
		out = append(out, time.Duration(seconds)*time.Second)
	}
	return out, rows.Err()
}

// Wait is how long a title has been waited for. Ready is zero until it's over.
type Wait struct{ Since, Ready time.Time }

// Waits returns every wait that is recorded.
func (s *Store) Waits(ctx context.Context) (map[string]Wait, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, since, ready FROM waits`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Wait{}
	for rows.Next() {
		var key string
		var since int64
		var ready sql.NullInt64
		if err := rows.Scan(&key, &since, &ready); err != nil {
			return nil, err
		}
		w := Wait{Since: time.Unix(since, 0)}
		if ready.Valid {
			w.Ready = time.Unix(ready.Int64, 0)
		}
		out[key] = w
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
