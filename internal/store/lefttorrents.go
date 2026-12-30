package store

import (
	"context"
	"time"
)

const leftTorrentsSchema = `
CREATE TABLE IF NOT EXISTS lefttorrents (
	kind   TEXT NOT NULL,
	id     INTEGER NOT NULL,
	hash   TEXT NOT NULL,
	name   TEXT NOT NULL,
	title  TEXT NOT NULL,
	known  INTEGER NOT NULL,
	theirs INTEGER NOT NULL,
	at     INTEGER NOT NULL,
	PRIMARY KEY (kind, id, hash)
);`

// LeftTorrent is a torrent that files of a title came from which the user removed. It goes once nothing uses it.
type LeftTorrent struct {
	Kind   string // movie or series
	ID     int
	Hash   string
	Name   string // of the release
	Title  string
	Known  int  // the title's ID everywhere: TMDB's or TVDB's
	Theirs bool // its app looks after the title
	At     time.Time
}

// LeaveTorrent remembers a torrent, or that it was left again.
func (s *Store) LeaveTorrent(ctx context.Context, l LeftTorrent) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO lefttorrents VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		l.Kind, l.ID, l.Hash, l.Name, l.Title, l.Known, l.Theirs, l.At.Unix())
	return err
}

// LeftTorrents returns all of them.
func (s *Store) LeftTorrents(ctx context.Context) ([]LeftTorrent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, id, hash, name, title, known, theirs, at FROM lefttorrents ORDER BY at, hash`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LeftTorrent
	for rows.Next() {
		var l LeftTorrent
		var at int64
		if err := rows.Scan(&l.Kind, &l.ID, &l.Hash, &l.Name, &l.Title, &l.Known, &l.Theirs, &at); err != nil {
			return nil, err
		}
		l.At = time.Unix(at, 0)
		out = append(out, l)
	}
	return out, rows.Err()
}

// ForgetTorrent forgets one of them.
func (s *Store) ForgetTorrent(ctx context.Context, l LeftTorrent) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM lefttorrents WHERE kind = ? AND id = ? AND hash = ?`, l.Kind, l.ID, l.Hash)
	return err
}
