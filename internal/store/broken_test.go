package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// reads is everything that reads from the database, all for the key x, with the table that it's from.
func reads(s *Store) map[string]struct {
	table string
	do    func(context.Context) error
} {
	old := time.Unix(0, 0)
	type read = struct {
		table string
		do    func(context.Context) error
	}
	return map[string]read{
		"Results":          {"results", func(ctx context.Context) error { _, err := s.Results(ctx, "x"); return err }},
		"Asks":             {"asks", func(ctx context.Context) error { _, err := s.Asks(ctx, "x"); return err }},
		"Feed":             {"feed", func(ctx context.Context) error { _, _, err := s.Feed(ctx); return err }},
		"Marks":            {"feed_marks", func(ctx context.Context) error { _, err := s.Marks(ctx); return err }},
		"Cached":           {"feed_cache", func(ctx context.Context) error { _, err := s.Cached(ctx, "x", old); return err }},
		"Seen":             {"feed_seen", func(ctx context.Context) error { _, err := s.Seen(ctx, true); return err }},
		"Finds":            {"finds", func(ctx context.Context) error { _, err := s.Finds(ctx); return err }},
		"Keeps":            {"keeps", func(ctx context.Context) error { _, err := s.Keeps(ctx); return err }},
		"GrabbedReleases":  {"grabs", func(ctx context.Context) error { _, err := s.GrabbedReleases(ctx, "x", 1); return err }},
		"LatestGrabs":      {"grabs", func(ctx context.Context) error { _, err := s.LatestGrabs(ctx); return err }},
		"LatestRejections": {"search_log", func(ctx context.Context) error { _, err := s.LatestRejections(ctx); return err }},
		"Took":             {"waits", func(ctx context.Context) error { _, err := s.Took(ctx, old); return err }},
		"Waits":            {"waits", func(ctx context.Context) error { _, err := s.Waits(ctx); return err }},
		"HasPack":          {"packs", func(ctx context.Context) error { _, err := s.HasPack(ctx, "x"); return err }},
		"PackElsewhere":    {"packs", func(ctx context.Context) error { _, err := s.PackElsewhere(ctx, "x", "y"); return err }},
		"Packs":            {"packs", func(ctx context.Context) error { _, err := s.Packs(ctx, "x"); return err }},
		"Place":            {"places", func(ctx context.Context) error { _, err := s.Place(ctx, "x"); return err }},
		"Ticks":            {"watched", func(ctx context.Context) error { _, err := s.Ticks(ctx, "x"); return err }},
		"Untold":           {"watched", func(ctx context.Context) error { _, err := s.Untold(ctx); return err }},
		"SeenEpisodes":     {"watched", func(ctx context.Context) error { _, err := s.SeenEpisodes(ctx, "x", "y"); return err }},
		"Replacing":        {"replacing", func(ctx context.Context) error { _, err := s.Replacing(ctx); return err }},
		"Unreadable":       {"replacing", func(ctx context.Context) error { _, err := s.Unreadable(ctx); return err }},
		"PlexIDs":          {"plex_ids", func(ctx context.Context) error { _, _, _, err := s.PlexIDs(ctx, "x"); return err }},
		"LastSearch":       {"searches", func(ctx context.Context) error { _, err := s.LastSearch(ctx, "x"); return err }},
		"WantedAgain":      {"against", func(ctx context.Context) error { _, err := s.WantedAgain(ctx, "x"); return err }},
		"Decisions":        {"decisions", func(ctx context.Context) error { _, err := s.Decisions(ctx, 5); return err }},
		"DecisionsAbout":   {"decisions", func(ctx context.Context) error { _, err := s.DecisionsAbout(ctx, "x", "x", 5); return err }},
		"SwappedOut":       {"swapped", func(ctx context.Context) error { _, err := s.SwappedOut(ctx, "x"); return err }},
		"SeeProgress":      {"progress", func(ctx context.Context) error { _, err := s.SeeProgress(ctx, "x", 1, old, 0); return err }},
	}
}

// What is missing here is taken for "never" or "nothing", so a read that fails must say so.
func TestReadsSayWhenTheyFail(t *testing.T) {
	s := open(t, t.TempDir())
	for name, read := range reads(s) {
		if err := read.do(t.Context()); err != nil {
			t.Errorf("%s with nothing wrong: %v", name, err)
		}
		if _, err := s.db.ExecContext(t.Context(), "ALTER TABLE "+read.table+" RENAME TO lost"); err != nil {
			t.Fatal(err)
		}
		if read.do(t.Context()) == nil {
			t.Errorf("%s: no error without its table", name)
		}
		if _, err := s.db.ExecContext(t.Context(), "ALTER TABLE lost RENAME TO "+read.table); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for name, read := range reads(s) {
		if read.do(ctx) == nil {
			t.Errorf("%s: no error once stopped", name)
		}
	}
}

// A database that something else wrote in, or a disk damaged.
func TestReadsSayWhenARowMakesNoSense(t *testing.T) {
	s := open(t, t.TempDir())
	for name, row := range map[string]string{
		"Asks":             `asks VALUES ('x', 'x', 'x')`,
		"Seen":             `feed_seen VALUES ('x', 'x', 'x', 'x', 'x', 'x')`,
		"Marks":            `feed_marks VALUES ('x', 'x', 'x', 'x', 'x', 'x')`,
		"Keeps":            `keeps VALUES ('x', 'x', 'x', 'x')`,
		"Waits":            `waits (key, title, since) VALUES ('x', 'x', 'x')`,
		"Results":          `results VALUES ('x', 'x', 'x', 'x', 'x', 'x')`,
		"LastSearch":       `searches VALUES ('x', 'x')`,
		"WantedAgain":      `against VALUES ('x', 'x')`,
		"PlexIDs":          `plex_ids VALUES ('x', 'x', 'x')`,
		"Place":            `places VALUES ('x', 'x', 'x', 'x', 'x')`,
		"Ticks":            `watched VALUES ('x', 'x', 'x', 'x', 'x')`,
		"SeeProgress":      `progress VALUES ('x', 'x', 'x', 'x')`,
		"LatestGrabs":      `grabs (at, kind, title_id, title, season, episode, release, quality, indexer, seeders, enough_seeds, pack) VALUES ('x', 'x', 'x', 'x', 'x', 'x', 'x', 'x', 'x', 'x', 'x', 'x')`,
		"LatestRejections": `search_log (at, kind, title_id, title, season, episode, found, approved, outcome, reason) VALUES ('x', 'x', 'x', 'x', 'x', 'x', 'x', 'x', 'nothing', 'x')`,
		"Decisions":        `decisions (at, dry_run, action, title, reason) VALUES ('x', 'x', 'x', 'x', 'x')`,
	} {
		if _, err := s.db.ExecContext(t.Context(), "INSERT INTO "+row); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if reads(s)[name].do(t.Context()) == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// Many changes at once are all made, or none of them.
func TestTogetherOrNotAtAll(t *testing.T) {
	s := open(t, t.TempDir())
	if _, err := s.db.ExecContext(t.Context(), `CREATE TRIGGER no BEFORE INSERT ON feed_marks WHEN NEW.id = 'bad' BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.Remember(t.Context(), []Marked{{Kind: "movie", ID: "good"}, {Kind: "movie", ID: "bad"}}); err == nil {
		t.Error("no error")
	}
	if marks, err := s.Marks(t.Context()); err != nil || len(marks) > 0 {
		t.Errorf("kept %v, %v", marks, err)
	}
	if err := s.Remember(t.Context(), []Marked{{Kind: "movie", ID: "good"}}); err != nil {
		t.Errorf("and it isn't usable any more: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Remember(t.Context(), nil); err == nil {
		t.Error("no error once closed")
	}
}

func TestDoesntOpenWhatIsntADatabase(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "supervisarr.db"), []byte("this is only a text file, and not a short one either, so SQLite reads its header"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(t.Context(), dir); err == nil {
		_ = s.Close()
		t.Error("no error for a text file")
	}
	if s, err := Open(t.Context(), filepath.Join(dir, "missing")); err == nil {
		_ = s.Close()
		t.Error("no error without the folder")
	}
}
