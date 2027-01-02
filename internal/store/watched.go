package store

import (
	"context"
	"time"
)

// episode is Sonarr's ID of an episode, and 0 for a film.
const watchedSchema = `
CREATE TABLE IF NOT EXISTS watched (
	key     TEXT NOT NULL,
	episode INTEGER NOT NULL,
	seen    INTEGER NOT NULL,
	told    INTEGER NOT NULL,
	at      INTEGER NOT NULL,
	PRIMARY KEY (key, episode)
);`

// Tick says whether a film or episode was watched, as of some time.
type Tick struct {
	Seen bool
	Told bool // whether Plex knows
	At   time.Time
}

// Ticks returns what is known of a title, by episode.
func (s *Store) Ticks(ctx context.Context, key string) (map[int]Tick, error) {
	all, err := s.ticks(ctx, `SELECT key, episode, seen, told, at FROM watched WHERE key = ?`, key)
	return all[key], err
}

// EveryTick returns the ticks of every title, by episode.
func (s *Store) EveryTick(ctx context.Context) (map[string]map[int]Tick, error) {
	return s.ticks(ctx, `SELECT key, episode, seen, told, at FROM watched`)
}

// Untold returns the ticks that Plex is still to hear of, by title and episode.
func (s *Store) Untold(ctx context.Context) (map[string]map[int]Tick, error) {
	return s.ticks(ctx, `SELECT key, episode, seen, told, at FROM watched WHERE NOT told`)
}

func (s *Store) ticks(ctx context.Context, query string, args ...any) (map[string]map[int]Tick, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[int]Tick{}
	for rows.Next() {
		var key string
		var episode int
		var t Tick
		var at int64
		if err := rows.Scan(&key, &episode, &t.Seen, &t.Told, &at); err != nil {
			return nil, err
		}
		if out[key] == nil {
			out[key] = map[int]Tick{}
		}
		t.At = time.Unix(at, 0)
		out[key][episode] = t
	}
	return out, rows.Err()
}

// SeenEpisodes returns the episodes of a show that were watched, without those that were asked for again since,
// which WantAgain has by each followed by the ID of the episode.
func (s *Store) SeenEpisodes(ctx context.Context, key, each string) (map[int]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT w.episode FROM watched w LEFT JOIN against a ON a.key = ? || w.episode
		WHERE w.key = ? AND w.seen AND (a.at IS NULL OR w.at >= a.at)`, each, key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int]bool{}
	for rows.Next() {
		var episode int
		if err := rows.Scan(&episode); err != nil {
			return nil, err
		}
		out[episode] = true
	}
	return out, rows.Err()
}

// SetTicks saves ticks of a title by episode, except where something newer is known.
func (s *Store) SetTicks(ctx context.Context, key string, ticks map[int]Tick) error {
	if len(ticks) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for episode, t := range ticks {
		if _, err := tx.ExecContext(ctx, `INSERT INTO watched VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (key, episode) DO UPDATE SET seen = excluded.seen, told = excluded.told, at = excluded.at
			WHERE excluded.at >= watched.at`, key, episode, t.Seen, t.Told, t.At.Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ToldPlex notes that Plex has heard of a tick, unless it changed meanwhile.
func (s *Store) ToldPlex(ctx context.Context, key string, episode int, t Tick) error {
	_, err := s.db.ExecContext(ctx, `UPDATE watched SET told = 1 WHERE key = ? AND episode = ? AND seen = ? AND at = ?`, key, episode, t.Seen, t.At.Unix())
	return err
}

// ForgetTick forgets what is known of an episode, unless Plex is still to hear of it.
func (s *Store) ForgetTick(ctx context.Context, key string, episode int) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM watched WHERE key = ? AND episode = ? AND told`, key, episode)
	return err
}
