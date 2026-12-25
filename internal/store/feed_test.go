package store

import (
	"slices"
	"testing"
	"time"
)

func TestFeed(t *testing.T) {
	s, ctx, now := open(t, t.TempDir()), t.Context(), time.Unix(1_800_000_000, 0)
	if body, at, err := s.Feed(ctx); body != nil || !at.IsZero() || err != nil {
		t.Errorf("before the first: %s %v %v", body, at, err)
	}
	for _, body := range []string{"old", "new"} {
		if err := s.SaveFeed(ctx, []byte(body), now); err != nil {
			t.Fatal(err)
		}
	}
	if body, at, err := s.Feed(ctx); string(body) != "new" || !at.Equal(now) || err != nil {
		t.Errorf("got %s %v %v", body, at, err)
	}
}

func TestMarks(t *testing.T) {
	s, ctx, now := open(t, t.TempDir()), t.Context(), time.Unix(1_800_000_000, 0)
	seen := Marked{Kind: "movie", ID: "a", Title: "A", Year: 1999, Mark: Seen, At: now}
	had := Marked{Kind: "movie", ID: "a", Title: "A", Mark: Had, At: now.Add(time.Hour)}
	other := Marked{Kind: "series", ID: "a", Title: "B", Mark: Had, At: now.Add(time.Hour)}
	for _, err := range []error{s.SetMark(ctx, seen), s.Remember(ctx, []Marked{had, other})} {
		if err != nil {
			t.Fatal(err)
		}
	}
	// Remembering a title doesn't undo what the user said about it.
	if got, err := s.Marks(ctx); err != nil || !slices.Equal(got, []Marked{other, seen}) {
		t.Errorf("got %+v and %v", got, err)
	}
}

func TestCacheGoesOutOfDate(t *testing.T) {
	s, ctx, now := open(t, t.TempDir()), t.Context(), time.Unix(1_800_000_000, 0)
	if err := s.Cache(ctx, "k", []byte("v"), now); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Cached(ctx, "k", now); string(got) != "v" || err != nil {
		t.Errorf("got %s and %v", got, err)
	}
	if got, err := s.Cached(ctx, "k", now.Add(time.Second)); got != nil || err != nil {
		t.Errorf("got %s and %v", got, err)
	}
	if err := s.DropCached(ctx, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Cached(ctx, "k", now); got != nil {
		t.Error("still there")
	}
}
