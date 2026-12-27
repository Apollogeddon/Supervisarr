package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestPicks(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	s := open(t, dir)
	p := Pick{Kind: "movie", ID: "a", Title: "One", Known: 5, At: time.Unix(100, 0).UTC()}
	for _, x := range []Pick{p, {Kind: "series", ID: "a"}} {
		if err := s.SavePick(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	p.Hashes, p.Over = []string{"aa"}, time.Unix(200, 0).UTC()
	if err := s.SavePick(ctx, p); err != nil {
		t.Fatal(err)
	}
	row := PickRow{RowKey: RowKey{Library: "1"}, Collection: "9", Title: "Films for you", Placed: true}
	other := PickRow{RowKey: RowKey{"1", RowOutNow}, Collection: "10", Title: "Films out now"}
	for _, r := range []PickRow{row, other} {
		if err := s.SavePickRow(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, dir)
	picks, err := s.Picks(ctx)
	if err != nil || len(picks) != 2 || !reflect.DeepEqual(picks[0], p) || picks[0].Live() || !picks[1].Live() {
		t.Errorf("got %+v and %v", picks, err)
	}
	if rows, err := s.PickRows(ctx); err != nil || len(rows) != 2 || rows[row.RowKey] != row || rows[other.RowKey] != other {
		t.Errorf("got %+v and %v", rows, err)
	}
	if err := s.ForgetPick(ctx, "movie", "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetPickRow(ctx, row.RowKey); err != nil {
		t.Fatal(err)
	}
	picks, _ = s.Picks(ctx)
	if rows, _ := s.PickRows(ctx); len(picks) != 1 || len(rows) != 1 || rows[other.RowKey] != other {
		t.Errorf("kept %v and %v", picks, rows)
	}
}

// The rows that are there stay supervisarr's, or it would make them all over again.
func TestPicksOfAnOlderVersion(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	old, err := os.ReadFile("testdata/0.18.0.sql")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "supervisarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(old)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	want := map[RowKey]PickRow{
		{Library: "1"}: {RowKey{Library: "1"}, "901", "Films for you", true}, {Library: "2"}: {RowKey{Library: "2"}, "902", "Shows for you", false},
	}
	for range 2 { // and once more, with nothing left to change
		s := open(t, dir)
		if rows, err := s.PickRows(ctx); err != nil || !reflect.DeepEqual(rows, want) {
			t.Errorf("got %+v and %v", rows, err)
		}
		picks, err := s.Picks(ctx)
		if err != nil || len(picks) != 1 || picks[0].Row != "" || picks[0].Known != 5 || !picks[0].Live() || picks[0].Arrived.IsZero() {
			t.Errorf("got %+v and %v", picks, err)
		}
		added := PickRow{RowKey{"1", RowOutNow}, "903", "Films out now", true}
		if err := s.SavePickRow(ctx, added); err != nil {
			t.Fatal(err)
		}
		want[added.RowKey] = added
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
