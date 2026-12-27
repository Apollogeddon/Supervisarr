package store

import (
	"context"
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
	row := PickRow{Library: "1", Collection: "9", Title: "Films for you", Placed: true}
	if err := s.SavePickRow(ctx, row); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, dir)
	picks, err := s.Picks(ctx)
	if err != nil || len(picks) != 2 || !reflect.DeepEqual(picks[0], p) || picks[0].Live() || !picks[1].Live() {
		t.Errorf("got %+v and %v", picks, err)
	}
	if rows, err := s.PickRows(ctx); err != nil || rows["1"] != row {
		t.Errorf("got %+v and %v", rows, err)
	}
	if err := s.ForgetPick(ctx, "movie", "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetPickRow(ctx, "1"); err != nil {
		t.Fatal(err)
	}
	picks, _ = s.Picks(ctx)
	if rows, _ := s.PickRows(ctx); len(picks) != 1 || len(rows) != 0 {
		t.Errorf("kept %v and %v", picks, rows)
	}
}
