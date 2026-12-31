package store

import "context"

const findsSchema = `
CREATE TABLE IF NOT EXISTS finds (
	show   INTEGER NOT NULL,
	season INTEGER NOT NULL,
	PRIMARY KEY (show, season)
);`

// Find is a season of a download that is yet to be searched for. Show is its ID in Sonarr.
type Find struct{ Show, Season int }

// AddFind notes one. It's fine if it's there already.
func (s *Store) AddFind(ctx context.Context, f Find) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO finds VALUES (?, ?)`, f.Show, f.Season)
	return err
}

// DropFind forgets one.
func (s *Store) DropFind(ctx context.Context, f Find) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM finds WHERE show = ? AND season = ?`, f.Show, f.Season)
	return err
}

// Finds returns them in the order that they were noted.
func (s *Store) Finds(ctx context.Context) ([]Find, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT show, season FROM finds ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Find
	for rows.Next() {
		var f Find
		if err := rows.Scan(&f.Show, &f.Season); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
