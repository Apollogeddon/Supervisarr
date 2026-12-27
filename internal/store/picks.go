package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

const picksSchema = `
CREATE TABLE IF NOT EXISTS picks (
	kind TEXT NOT NULL,
	id   TEXT NOT NULL,
	pick TEXT NOT NULL,
	PRIMARY KEY (kind, id)
);
` + pickRowsSchema

const pickRowsSchema = `
CREATE TABLE IF NOT EXISTS pick_rows (
	library    TEXT NOT NULL,
	row        TEXT NOT NULL,
	collection TEXT NOT NULL,
	title      TEXT NOT NULL,
	placed     INTEGER NOT NULL,
	PRIMARY KEY (library, row)
);`

// upgradePickRows has the rows by library and kind. They were by library until there was a second kind, so
// those that are there are of the first.
func upgradePickRows(ctx context.Context, db *sql.DB) error {
	if there, err := hasColumn(ctx, db, "pick_rows", "row"); err != nil || there {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, do := range []string{
		`ALTER TABLE pick_rows RENAME TO old_pick_rows`, pickRowsSchema,
		`INSERT INTO pick_rows (library, row, collection, title, placed) SELECT library, '', collection, title, placed FROM old_pick_rows`,
		`DROP TABLE old_pick_rows`,
	} {
		if _, err := tx.ExecContext(ctx, do); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RowOutNow is the kind of row that has what came out lately. The one for the user is "".
const RowOutNow = "out now"

// Pick is a suggestion that is fetched for a row in Plex, before the user asked for it. Once it's Over it
// only says that the title isn't to be picked again soon.
type Pick struct {
	Kind  string // movie or series
	Row   string // the kind of row that it's for
	ID    string // Plex's, as in the feed
	Title string
	Year  int
	Known int    // TMDB's ID of a film, or TVDB's of a show
	App   int    // the ID in Radarr or Sonarr, or 0 until it's there
	Root  string // its root folder
	Key   string // in the library of the Plex server
	At    time.Time
	// Each of these is zero until then.
	Grabbed time.Time
	Arrived time.Time // in Plex
	Played  time.Time
	Leaving time.Time // about to be removed with its files
	Over    time.Time
	Why     string // it's over
	Yours   bool   // it's over as the user wants the title
	Checked time.Time
	// Missing is since when Plex doesn't have it, Lost since when its app doesn't, and Witness another title
	// in the same folder, by the ID in its app, that has to be there still for it to count as deleted.
	Missing time.Time
	// Unlisted is since when Plex's library doesn't list it, and Many whether others went along with it.
	Unlisted time.Time
	Many     bool
	Lost     time.Time
	Witness  int
	Hashes   []string // the torrents it leaves behind
}

// Live reports whether the title is still only a suggestion.
func (p Pick) Live() bool { return p.Over.IsZero() }

// Picks returns every pick, the oldest first.
func (s *Store) Picks(ctx context.Context) ([]Pick, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT pick FROM picks ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Pick
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		var p Pick
		if err := json.Unmarshal([]byte(text), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SavePick saves a pick in the place of what was saved of it.
func (s *Store) SavePick(ctx context.Context, p Pick) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO picks VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET pick = excluded.pick`, p.Kind, p.ID, string(b))
	return err
}

// ForgetPick forgets a pick, so that the title can be one again.
func (s *Store) ForgetPick(ctx context.Context, kind, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM picks WHERE kind = ? AND id = ?`, kind, id)
	return err
}

// RowKey names a row: the library that it's in, by its key, and the kind of row.
type RowKey struct{ Library, Row string }

// PickRow is a collection that supervisarr made in a Plex library.
type PickRow struct {
	RowKey
	Collection string // its rating key
	Title      string
	Placed     bool // whether it's on Home yet
}

// PickRows returns every row.
func (s *Store) PickRows(ctx context.Context) (map[RowKey]PickRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT library, row, collection, title, placed FROM pick_rows`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[RowKey]PickRow{}
	for rows.Next() {
		var r PickRow
		if err := rows.Scan(&r.Library, &r.Row, &r.Collection, &r.Title, &r.Placed); err != nil {
			return nil, err
		}
		out[r.RowKey] = r
	}
	return out, rows.Err()
}

// SavePickRow saves a row in the place of what was saved of it.
func (s *Store) SavePickRow(ctx context.Context, r PickRow) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO pick_rows (library, row, collection, title, placed) VALUES (?, ?, ?, ?, ?)`,
		r.Library, r.Row, r.Collection, r.Title, r.Placed)
	return err
}

// ForgetPickRow forgets a row.
func (s *Store) ForgetPickRow(ctx context.Context, k RowKey) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM pick_rows WHERE library = ? AND row = ?`, k.Library, k.Row)
	return err
}
