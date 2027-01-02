package store

import (
	"context"
	"database/sql"
	"time"
)

// A film is season 0, episode 0. What it's about is in feed_marks.
const seenSchema = `
CREATE TABLE IF NOT EXISTS feed_seen (
	kind    TEXT NOT NULL,
	id      TEXT NOT NULL,
	season  INTEGER NOT NULL,
	episode INTEGER NOT NULL,
	plex    TEXT NOT NULL,
	state   INTEGER NOT NULL,
	PRIMARY KEY (kind, id, season, episode)
);`

// SeenState is what Plex knows of an episode that the user marked.
type SeenState int

// The states.
const (
	SeenHere   SeenState = iota // Plex is still to be told
	SeenTold                    // Plex was told
	SeenBefore                  // Plex had it already, so it isn't taken back with the mark
	SeenUndone                  // Plex is still to be told that it wasn't watched after all
)

// SeenPart is a film or an episode that the user marked as watched, of a title that no app has.
type SeenPart struct {
	Season, Episode int
	Plex            string // what Plex has it by
	State           SeenState
}

// SetSeen marks a title as watched, with the parts of it that were.
func (s *Store) SetSeen(ctx context.Context, m Marked, parts []SeenPart) error {
	return s.together(ctx, func(tx *sql.Tx) error {
		for _, p := range parts {
			if _, err := tx.ExecContext(ctx, `INSERT INTO feed_seen VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (kind, id, season, episode)
				DO UPDATE SET state = ? WHERE state = ?`, m.Kind, m.ID, p.Season, p.Episode, p.Plex, p.State, SeenTold, SeenUndone); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO feed_marks (kind, id, title, year, mark, at) VALUES (?, ?, ?, ?, ?, ?)`,
			m.Kind, m.ID, m.Title, m.Year, Seen, m.At.Unix())
		return err
	})
}

// Seen returns what the user marked of each title, without what they took back unless that's asked for.
func (s *Store) Seen(ctx context.Context, undone bool) (map[Marked][]SeenPart, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, id, season, episode, plex, state FROM feed_seen WHERE ? OR state <> ? ORDER BY kind, id, season, episode`, undone, SeenUndone)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[Marked][]SeenPart{}
	for rows.Next() {
		var of Marked
		var p SeenPart
		if err := rows.Scan(&of.Kind, &of.ID, &p.Season, &p.Episode, &p.Plex, &p.State); err != nil {
			return nil, err
		}
		out[of] = append(out[of], p)
	}
	return out, rows.Err()
}

// ToldSeen notes that Plex was told of a part, unless it changed meanwhile.
func (s *Store) ToldSeen(ctx context.Context, kind, id string, p SeenPart) error {
	query := `UPDATE feed_seen SET state = 1 WHERE kind = ? AND id = ? AND season = ? AND episode = ? AND state = ?`
	if p.State == SeenUndone {
		query = `DELETE FROM feed_seen WHERE kind = ? AND id = ? AND season = ? AND episode = ? AND state = ?`
	}
	_, err := s.db.ExecContext(ctx, query, kind, id, p.Season, p.Episode, p.State)
	return err
}

// Unsee takes back that a title was watched. What Plex was told of is kept until it's told of this too.
func (s *Store) Unsee(ctx context.Context, kind, id string) error {
	return s.together(ctx, func(tx *sql.Tx) error {
		for _, change := range []string{
			`DELETE FROM feed_seen WHERE kind = ? AND id = ? AND state IN (0, 2)`,
			`UPDATE feed_seen SET state = 3 WHERE kind = ? AND id = ?`,
			`DELETE FROM feed_marks WHERE kind = ? AND id = ? AND mark = 'seen'`,
		} {
			if _, err := tx.ExecContext(ctx, change, kind, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// TakeBack notes parts of a title that Plex is to hear weren't watched after all, whoever marked them. The mark
// goes with the last of what was marked here.
func (s *Store) TakeBack(ctx context.Context, kind, id string, parts []SeenPart) error {
	return s.together(ctx, func(tx *sql.Tx) error {
		for _, p := range parts {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO feed_seen VALUES (?, ?, ?, ?, ?, ?)`, kind, id, p.Season, p.Episode, p.Plex, SeenUndone); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM feed_marks WHERE kind = ?1 AND id = ?2 AND mark = 'seen'
			AND NOT EXISTS (SELECT 1 FROM feed_seen WHERE kind = ?1 AND id = ?2 AND state <> ?3)`, kind, id, SeenUndone)
		return err
	})
}

// DropSeen forgets parts that Plex no longer has as watched, and the mark with the last of them.
func (s *Store) DropSeen(ctx context.Context, kind, id string, parts []SeenPart) error {
	return s.together(ctx, func(tx *sql.Tx) error {
		for _, p := range parts {
			if _, err := tx.ExecContext(ctx, `DELETE FROM feed_seen WHERE kind = ? AND id = ? AND season = ? AND episode = ?`, kind, id, p.Season, p.Episode); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM feed_marks WHERE kind = ?1 AND id = ?2 AND mark = 'seen' AND NOT EXISTS (SELECT 1 FROM feed_seen WHERE kind = ?1 AND id = ?2)`, kind, id)
		return err
	})
}

// Outdate has what was cached under key read again.
func (s *Store) Outdate(ctx context.Context, key string) error {
	return s.Cache(ctx, key, []byte{}, time.Unix(0, 0))
}
