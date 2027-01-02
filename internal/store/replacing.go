package store

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

const replacingSchema = `
CREATE TABLE IF NOT EXISTS replacing (
	key  TEXT PRIMARY KEY,
	swap TEXT NOT NULL
);`

// The states of a Moving. Those from Moved on are the last.
const (
	Waiting   = ""          // for its download
	Checked   = "checked"   // the new file is there, and the app has nothing against it
	Importing = "importing" // the app was told to put it in place
	Restoring = "restoring" // the app was told to put the old copy back
	Moved     = "moved"
	Kept      = "kept" // the old copy stays, as it went wrong
	Gone      = "gone" // it was called off, or somebody changed the old copy meanwhile
	Lost      = "lost" // neither copy is there
)

// Replacing is a swap that the user asked for, until all of it is done. Its parts don't depend on each other.
type Replacing struct {
	Kind    string // movie or series
	ID      int
	Title   string
	Known   int // its ID everywhere: TMDB's or TVDB's
	At      time.Time
	Never   bool      // the copies that go must not be picked again
	Stopped bool      // the user called off what hasn't moved yet
	Ended   time.Time // when all that could be done was. It stays for a while when something went wrong
	Parts   []Part
	Leave   []string  // the torrents that can go once nothing uses them
	Waited  time.Time // since when only those are left
	// Looking is set when there was nothing to swap to yet: what to look for, as the user chose it.
	Looking bool
	Scope   string
	Around  int // the episode that it started from
	// Fix is the download that couldn't be imported, for a title that its app looks after, and "" otherwise.
	Fix string
	// Fresh is for a title that had no copy yet, and gets the one that the user picked.
	Fresh bool
	// Theirs is for a title that its app looks after.
	Theirs bool
	// Left is for a title whose old files stay where they were, out of its app's sight, so nothing goes for this.
	// Its outcome stays until whoever asked for it has seen that.
	Left bool
	// Stay is the torrents that those files are from.
	Stay []string
}

// Part is one release that takes the place of some episodes, or of a film.
type Part struct {
	Release arr.Release
	Season  int // that it was found in a search for, or 0
	Episode int // likewise
	Grabbed time.Time
	Tried   time.Time // when a grab last went wrong
	Tries   int
	Hash    string    // of the download, once it's sure that there is one
	Path    string    // where the app sees it
	Missing time.Time // since when it isn't there any more
	Trouble time.Time // since when something is in the way of importing what has arrived
	Size    float64
	Left    float64
	Queued  bool // the download client has it wait
	Moving  []Moving
	Ended   bool
	Why     string // why it went wrong
}

// Moving is an episode, or a film, that is to get another copy.
type Moving struct {
	Episode int // its ID, or 0 for a film
	Season  int
	Number  int
	File    int // of the old copy, or 0 while that is a download itself
	Old     []string
	Hash    string // of the download that the old copy is from
	Path    string // where that has it
	Quality arr.Quality
	// Languages are as the app wants them back.
	Languages json.RawMessage
	// Label is all that the app knew of the release, once this is a stream in its place.
	Label   arr.Label
	State   string
	Why     string
	Command int
	At      time.Time // of the latest try
	Tries   int
	Went    bool      // the old file is gone, along with that of another episode in it
	Took    bool      // the app did take the new copy, and the user deleted that
	Last    time.Time // when the app had last imported it from the download that it's now told to take
}

// Over reports whether nothing more happens to it.
func (m Moving) Over() bool {
	return m.State == Moved || m.State == Kept || m.State == Gone || m.State == Lost
}

// Importing reports whether the app is at something for it.
func (p Part) Importing() bool {
	return slices.ContainsFunc(p.Moving, func(m Moving) bool { return m.State == Importing || m.State == Restoring })
}

// Settled reports whether nothing is left to swap, though old torrents may still have to go.
func (r Replacing) Settled() bool {
	return !r.Looking && !slices.ContainsFunc(r.Parts, func(p Part) bool { return !p.Ended })
}

// SetReplacing saves a swap in the place of any other for the title.
func (s *Store) SetReplacing(ctx context.Context, key string, r Replacing) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO replacing VALUES (?, ?)`, key, string(b))
	return err
}

// Replacing returns the swaps that aren't done, by key, but for those that Unreadable has.
func (s *Store) Replacing(ctx context.Context) (map[string]Replacing, error) {
	swaps, _, err := s.replacing(ctx)
	return swaps, err
}

// Unreadable returns the text of the swaps that can't be read, by key.
func (s *Store) Unreadable(ctx context.Context) (map[string]string, error) {
	_, unreadable, err := s.replacing(ctx)
	return unreadable, err
}

func (s *Store) replacing(ctx context.Context) (swaps map[string]Replacing, unreadable map[string]string, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, swap FROM replacing`)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	swaps, unreadable = map[string]Replacing{}, map[string]string{}
	for rows.Next() {
		var key, text string
		if err := rows.Scan(&key, &text); err != nil {
			return nil, nil, err
		}
		var r Replacing
		if err := json.Unmarshal([]byte(text), &r); err != nil {
			unreadable[key] = text
			continue
		}
		swaps[key] = r
	}
	return swaps, unreadable, rows.Err()
}

// DropReplacing forgets a swap.
func (s *Store) DropReplacing(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM replacing WHERE key = ?`, key)
	return err
}

// Troubled reports whether any of it went wrong.
func (r Replacing) Troubled() bool {
	for _, p := range r.Parts {
		for _, m := range p.Moving {
			if m.State == Kept || m.State == Lost {
				return true
			}
		}
	}
	return false
}
