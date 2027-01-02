package store

import (
	"context"
	"database/sql"
	"time"
)

// Plex keeps that something was played when it's marked as unwatched. What was played of a title before then
// doesn't count. All of it is season 0, episode 0.
const unplayedSchema = `
CREATE TABLE IF NOT EXISTS unplayed (
	title   TEXT NOT NULL,
	season  INTEGER NOT NULL,
	episode INTEGER NOT NULL,
	at      INTEGER NOT NULL,
	PRIMARY KEY (title, season, episode)
);`

// Spot is the season and number of an episode, or zero for all of a title.
type Spot [2]int

// Unplayed is when each part of a title was last taken back.
type Unplayed map[Spot]time.Time

// Counts reports whether something that was played at that time still does.
func (u Unplayed) Counts(e Spot, at time.Time) bool { return at.After(u[e]) && at.After(u[Spot{}]) }

// Unplay has what was played of a title until now not count.
func (s *Store) Unplay(ctx context.Context, title string, parts []Spot, at time.Time) error {
	return s.together(ctx, func(tx *sql.Tx) error {
		for _, p := range parts {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO unplayed VALUES (?, ?, ?, ?)`, title, p[0], p[1], at.Unix()); err != nil {
				return err
			}
		}
		return nil
	})
}

// Unplayed returns what was taken back, by title.
func (s *Store) Unplayed(ctx context.Context) (map[string]Unplayed, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT title, season, episode, at FROM unplayed`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Unplayed{}
	for rows.Next() {
		var title string
		var p Spot
		var at int64
		if err := rows.Scan(&title, &p[0], &p[1], &at); err != nil {
			return nil, err
		}
		if out[title] == nil {
			out[title] = Unplayed{}
		}
		out[title][p] = time.Unix(at, 0)
	}
	return out, rows.Err()
}
