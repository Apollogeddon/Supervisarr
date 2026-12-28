package store

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

const savingsSchema = `
CREATE TABLE IF NOT EXISTS savings (
	key    TEXT PRIMARY KEY,
	saving TEXT NOT NULL
);`

// The stages of a Saving, in order. Until SaveAdding the title is still the stream that it was.
const (
	SaveChoosing = ""         // what is good enough to keep
	SaveSaving   = "saving"   // the torrent client writes it to the folder
	SaveChecking = "checking" // whether its app can take it from there
	SaveReady    = "ready"    // it can, so the title moves
	SaveAdding   = "adding"   // its app takes the files, and gets what wasn't streamed
)

// Saving is a title whose stream is saved for good, as the user asked to keep it.
type Saving struct {
	Kind  string // movie or series
	ID    int
	Title string
	Known int       // its ID everywhere: TMDB's or TVDB's
	At    time.Time // when that was asked
	Stage string
	Tries int // in the stage
	// Missed is since when the client doesn't list one of its torrents, or the zero time.
	Missed   time.Time
	Command  int // the app is at, or 0
	Folder   string
	Torrents []SavingTorrent
	Files    []SavingFile
	Gone     []int     // the episodes that the user deleted or never had, which stay that way
	Size     int64     // of all the torrents
	Left     int64     // of that
	Moved    time.Time // when Left last changed
	Ended    time.Time // when it was given up on, for a download
	Stopped  bool      // whether nothing is downloaded either
	Why      string    // and why
}

// SavingTorrent is a torrent that is saved.
type SavingTorrent struct {
	Hash    string
	Was     string // the folder that it was in, or "" when that is this one
	Asked   bool   // whether the client was told
	On      []int  // the files that were left out before
	Content string // where its files are now
}

// SavingFile is a file to import once it's saved.
type SavingFile struct {
	Episodes  []int // or 0 for a film
	Season    int
	Hash      string
	Name      string // in the torrent
	Size      int64
	Path      string // where it's saved
	Quality   arr.Quality
	Languages json.RawMessage
	Group     string
	Was       int  // the ID of the stream's file, or 0 without one
	In        bool // its app has it for good
	Out       bool // its app doesn't take it
}

// Active reports whether it's still going on.
func (r Saving) Active() bool { return r.Ended.IsZero() }

// Has reports whether it's of a torrent.
func (r Saving) Has(hash string) bool {
	return slices.ContainsFunc(r.Torrents, func(t SavingTorrent) bool { return strings.EqualFold(t.Hash, hash) })
}

// SetSaving saves one in the place of the one before.
func (s *Store) SetSaving(ctx context.Context, key string, r Saving) error {
	text, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO savings VALUES (?, ?)`, key, string(text))
	return err
}

// Savings returns all of them, by key.
func (s *Store) Savings(ctx context.Context) (map[string]Saving, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, saving FROM savings`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Saving{}
	for rows.Next() {
		var key, text string
		if err := rows.Scan(&key, &text); err != nil {
			return nil, err
		}
		var r Saving
		if err := json.Unmarshal([]byte(text), &r); err != nil {
			return nil, err
		}
		out[key] = r
	}
	return out, rows.Err()
}

// DropSaving forgets one.
func (s *Store) DropSaving(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM savings WHERE key = ?`, key)
	return err
}
