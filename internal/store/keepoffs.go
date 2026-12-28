package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

const keepOffsSchema = `
CREATE TABLE IF NOT EXISTS keepoffs (
	key TEXT PRIMARY KEY,
	off TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS gaps (
	show    TEXT NOT NULL,
	episode INTEGER NOT NULL,
	at      INTEGER NOT NULL,
	PRIMARY KEY (show, episode)
);`

// The stages of a KeepOff, in order. Until OffLeaving nothing has changed, and from OffClearing on there's no way back.
const (
	OffLooking   = ""          // for a stream of everything on disk
	OffAdding    = "adding"    // to the watchlist
	OffLeaving   = "leaving"   // its app is pointed at the folder for streams. The files on disk stay where they are
	OffGetting   = "getting"   // a swap of its own gets the streams
	OffClearing  = "clearing"  // the files on disk go
	OffReturning = "returning" // its app is pointed at the streams again
	OffTidying   = "tidying"   // only old torrents are left
	OffUndoing   = "undoing"   // everything goes back to how it was
	OffCancel    = "cancel"    // nothing was downloaded for good yet, so its streams are taken back
)

// KeepOff is a title that the user turned Keep off for, until all of that is done.
type KeepOff struct {
	Kind    string // movie or series
	ID      int
	Title   string
	Known   int // its ID everywhere: TMDB's or TVDB's
	At      time.Time
	Stage   string
	Since   time.Time // of the stage
	Tries   int       // in the stage
	Tried   time.Time
	Command int  // the app is at, or 0
	Stopped bool // the user turned Keep on again
	// Searched is how many of the Searches for a stream are done.
	Searched, Searches int
	Parts              []Part
	Plex               string // its key there
	Added              bool   // whether supervisarr put it on the watchlist
	Seen               bool   // whether it was on the watchlist when that was last read
	// How it was before, so that all of it can go back.
	Root, Folder string
	Profile      int
	Monitored    bool
	Files        []LeftFile
	Old          []string // the torrents that those are from
	// How it is as a stream.
	StreamRoot, StreamFolder string
	StreamProfile            int
	Streams                  []Moving // what is in place, and where that came from
	Drop                     []string // the torrents of streams that aren't needed after all
	Ended                    time.Time
	Why                      string // why it didn't work, or "" if it did
	Remains                  bool   // some of the files on disk could not be deleted
	Sweeping                 bool   // the app deletes empty folders only for now
	Trash                    bool   // Plex may still list the files that were on disk
	Scanned                  bool   // it was asked to look for them
}

// LeftFile is a file on disk that goes once there's a stream in its place.
type LeftFile struct {
	Path  string // within the title's folder
	Size  int64
	Going bool // its app was, or is about to be, told to delete it
	Label arr.Label
}

// SetKeepOff saves one in the place of the one before.
func (s *Store) SetKeepOff(ctx context.Context, key string, k KeepOff) error {
	text, err := json.Marshal(k)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO keepoffs VALUES (?, ?)`, key, string(text))
	return err
}

// KeepOffs returns all of them, by key.
func (s *Store) KeepOffs(ctx context.Context) (map[string]KeepOff, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, off FROM keepoffs`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]KeepOff{}
	for rows.Next() {
		var key, text string
		if err := rows.Scan(&key, &text); err != nil {
			return nil, err
		}
		var k KeepOff
		if err := json.Unmarshal([]byte(text), &k); err != nil {
			return nil, err
		}
		out[key] = k
	}
	return out, rows.Err()
}

// DropKeepOff forgets one.
func (s *Store) DropKeepOff(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM keepoffs WHERE key = ?`, key)
	return err
}

// AddGaps notes the episodes that a show never had when it became a stream, so that they aren't fetched.
func (s *Store) AddGaps(ctx context.Context, show string, episodes []int, at time.Time) error {
	for _, e := range episodes {
		if _, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO gaps VALUES (?, ?, ?)`, show, e, at.Unix()); err != nil {
			return err
		}
	}
	return nil
}

// Gaps returns when each gap of a show was noted, by the episode's ID.
func (s *Store) Gaps(ctx context.Context, show string) (map[int]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT episode, at FROM gaps WHERE show = ?`, show)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int]time.Time{}
	for rows.Next() {
		var episode int
		var at int64
		if err := rows.Scan(&episode, &at); err != nil {
			return nil, err
		}
		out[episode] = time.Unix(at, 0)
	}
	return out, rows.Err()
}
