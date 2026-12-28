package store

import (
	"context"
	"time"
)

const knownSchema = `
CREATE TABLE IF NOT EXISTS known (
	kind TEXT NOT NULL,
	id   INTEGER NOT NULL,
	gone INTEGER NOT NULL DEFAULT 0,
	told INTEGER NOT NULL DEFAULT 0,
	off  INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (kind, id)
);`

// Known is a title on the watchlist that Radarr or Sonarr has had, and so one that was deleted there if it's gone.
type Known struct {
	Gone bool
	Told bool // the user was told that it's gone
	// Off is since when the watchlist seems not to have it any more, or the zero time.
	Off time.Time
}

// SetKnown saves a title by its ID everywhere: TMDB's for a movie, and TVDB's for a series.
func (s *Store) SetKnown(ctx context.Context, title TitleKey, k Known) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO known VALUES (?, ?, ?, ?, ?)`, title.Kind, title.ID, k.Gone, k.Told, offAt(k))
	return err
}

// ChangeKnown is SetKnown for one that is there. What was forgotten meanwhile, as the user asked for it, stays so.
func (s *Store) ChangeKnown(ctx context.Context, title TitleKey, k Known) error {
	_, err := s.db.ExecContext(ctx, `UPDATE known SET gone = ?, told = ?, off = ? WHERE kind = ? AND id = ?`, k.Gone, k.Told, offAt(k), title.Kind, title.ID)
	return err
}

func offAt(k Known) int64 {
	if k.Off.IsZero() {
		return 0
	}
	return k.Off.Unix()
}

// Known returns all of them.
func (s *Store) Known(ctx context.Context) (map[TitleKey]Known, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, id, gone, told, off FROM known`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[TitleKey]Known{}
	for rows.Next() {
		var title TitleKey
		var k Known
		var off int64
		if err := rows.Scan(&title.Kind, &title.ID, &k.Gone, &k.Told, &off); err != nil {
			return nil, err
		}
		if off != 0 {
			k.Off = time.Unix(off, 0)
		}
		out[title] = k
	}
	return out, rows.Err()
}

// ForgetKnown lets a title be added again.
func (s *Store) ForgetKnown(ctx context.Context, title TitleKey) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM known WHERE kind = ? AND id = ?`, title.Kind, title.ID)
	return err
}
