package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSurvivesARestart(t *testing.T) {
	ctx, dir, now := context.Background(), t.TempDir(), time.Unix(1_800_000_000, 0)
	s := open(t, dir)
	for _, err := range []error{
		s.SavePlexIDs(ctx, "abc", 1, 2), s.SetSearched(ctx, "movie/1", now),
		s.Record(ctx, Decision{At: now, Action: "grab", Title: "T", Reason: "R"}), s.Close(),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	s = open(t, dir)
	if tmdb, tvdb, ok, err := s.PlexIDs(ctx, "abc"); tmdb != 1 || tvdb != 2 || !ok || err != nil {
		t.Errorf("IDs: %d %d %v %v", tmdb, tvdb, ok, err)
	}
	if at, err := s.LastSearch(ctx, "movie/1"); !at.Equal(now) || err != nil {
		t.Errorf("search: %v %v", at, err)
	}
	if d, err := s.Decisions(ctx, 5); len(d) != 1 || d[0].Reason != "R" || !d[0].At.Equal(now) || err != nil {
		t.Errorf("decisions: %v %v", d, err)
	}
}

func TestUnknownIsNotAnError(t *testing.T) {
	s := open(t, t.TempDir())
	if _, _, ok, err := s.PlexIDs(context.Background(), "x"); ok || err != nil {
		t.Errorf("IDs: %v %v", ok, err)
	}
	if at, err := s.LastSearch(context.Background(), "x"); !at.IsZero() || err != nil {
		t.Errorf("search: %v %v", at, err)
	}
}

func TestFolderThatIsNotThere(t *testing.T) {
	if _, err := Open(context.Background(), filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("no error")
	}
}

func TestWaitsForALock(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	a, b := open(t, dir), open(t, dir)
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO searches VALUES ('held', 1)`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- b.SetSearched(ctx, "waiting", time.Unix(1, 0)) }()
	select {
	case err := <-done:
		t.Fatalf("did not wait: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestUpgradesAnOlderDatabase(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	s := open(t, dir)
	for _, query := range []string{`ALTER TABLE decisions DROP COLUMN kind`, `INSERT INTO decisions (at, dry_run, action, title, reason) VALUES (1, 0, 'grab', 'Old', 'R')`} {
		if _, err := s.db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, dir)
	if err := s.Record(ctx, Decision{Action: "wait", Kind: "series", Title: "Old S01E02"}); err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]int{"series": 2, "movie": 1} {
		if d, err := s.DecisionsAbout(ctx, kind, "Old", 9); len(d) != want || err != nil {
			t.Errorf("%s: %v %v", kind, d, err)
		}
	}
}

// The suggestions of a database from before 0.20 go, and nothing else does.
func TestDropsTheRowsOfAnOlderVersion(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	old, err := os.ReadFile("testdata/0.18.0.sql")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "supervisarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	tables := func(db *sql.DB) (out map[string]int) {
		out = map[string]int{}
		rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			var n int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+name).Scan(&n); err != nil {
				t.Fatal(err)
			}
			out[name] = n
		}
		return out
	}
	if _, err := db.ExecContext(ctx, string(old)); err != nil {
		t.Fatal(err)
	}
	want := tables(db)
	if want["picks"] == 0 || want["pick_rows"] == 0 {
		t.Fatalf("the old database has %v", want)
	}
	delete(want, "picks")
	delete(want, "pick_rows")
	delete(want, "events")
	delete(want, "webhook")
	want["better"], want["results"], want["follows"], want["removals"], want["keepoffs"], want["gaps"], want["savings"], want["known"], want["leftstreams"], want["lefttorrents"], want["watched"], want["finds"], want["feed_seen"], want["unplayed"] = 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 { // and once more, with nothing left to change
		s := open(t, dir)
		if got := tables(s.db); !maps.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
