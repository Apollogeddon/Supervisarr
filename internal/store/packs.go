package store

import "context"

const packsSchema = `
CREATE TABLE IF NOT EXISTS packs (
	key  TEXT NOT NULL,
	hash TEXT NOT NULL,
	name TEXT NOT NULL,
	path TEXT NOT NULL,
	PRIMARY KEY (key, hash)
);`

// Pack is a download with several seasons of a show, which more episodes can be taken from.
type Pack struct{ Hash, Name, Path string }

// KeepPack remembers where a show's pack is.
func (s *Store) KeepPack(ctx context.Context, key string, p Pack) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO packs VALUES (?, ?, ?, ?)`, key, p.Hash, p.Name, p.Path)
	return err
}

// HasPack reports whether something was taken from a pack, for any title.
func (s *Store) HasPack(ctx context.Context, hash string) (bool, error) {
	var has bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM packs WHERE hash = ? COLLATE NOCASE AND path != '')`, hash).Scan(&has)
	return has, err
}

// Packs returns the packs of a show, newest first.
func (s *Store) Packs(ctx context.Context, key string) ([]Pack, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hash, name, path FROM packs WHERE key = ? ORDER BY rowid DESC`, key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Pack
	for rows.Next() {
		var p Pack
		if err := rows.Scan(&p.Hash, &p.Name, &p.Path); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
