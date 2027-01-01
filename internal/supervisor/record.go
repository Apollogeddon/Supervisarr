package supervisor

import (
	"context"
	"encoding/gob"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// recording is all that a feed is made from, to make it again without asking anybody. See TestHideAndFind.
type recording struct {
	Now     time.Time
	In      feed.Input
	Seen    map[feed.Key]taped
	Wanted  map[feed.Key]int
	Held    map[feed.Key]bool
	Kept    map[feed.Key]bool
	Marks   []store.Marked
	About   map[feed.Key]described
	Credits map[string][]feed.Key
}

type taped struct {
	Name                 string
	Year                 int
	At                   time.Time
	History, Count       int // episodes that were played, and that were watched at all
	Views, Out           int
	Each                 time.Duration
	Part, Rating         float64
	All, Watched, Played bool
	Marked               bool
}

type described struct {
	Title   feed.Title
	Similar []feed.Key
}

// record reads about everything that the trials may need, as far as Plex allows, and writes it all to a file.
func (l *learner) record(ctx context.Context, in feed.Input, to string) error {
	read := func(key feed.Key) error {
		if old, err := l.store.Cached(ctx, aboutKey(key.ID), time.Time{}); err != nil || old != nil {
			return err
		}
		if err := l.sleep(ctx, creditPause); err != nil {
			return err
		}
		_, err := l.about(ctx, key.ID)
		return err
	}
	all := func() error {
		for key := range l.seen {
			if err := read(key); err != nil {
				return err
			}
		}
		// What a library leads to, or its own titles would have nothing to beat.
		for _, w := range []weights{weighNow, {listed: 0.4, kept: 0.3, streamed: 0.15, most: 150, share: 1}} {
			l.weigh = &w
			more := in
			more.Tastes = nil
			for _, t := range l.tastes() {
				a, err := l.about(ctx, t.ID)
				if err != nil {
					return err
				}
				t.Title, t.Leads = newTitle(t.Key, a), leads(a)
				more.Tastes = append(more.Tastes, t)
			}
			for _, key := range l.likely(more, l.hidden()) {
				if err := read(key); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := all(); err != nil {
		l.log.Warn("recorded only some of what the trials need", "err", err)
	}
	l.weigh = nil
	out := recording{Now: l.now(), In: in, Seen: map[feed.Key]taped{}, Wanted: l.wanted, Held: l.held, Kept: l.kept, Marks: l.marks, About: map[feed.Key]described{}, Credits: map[string][]feed.Key{}}
	for key, v := range l.seen {
		out.Seen[key] = taped{v.name, v.year, v.at, len(v.episodes), v.count(), v.views, v.out, v.each, v.part, v.rating, v.all, v.watched, v.played, v.marked}
	}
	abouts, err := l.store.AllCached(ctx, "about ")
	if err != nil {
		return err
	}
	for name, body := range abouts {
		var a plex.About
		if err := json.Unmarshal(body, &a); err != nil {
			return err
		}
		if kind := kindOf(strings.ToLower(a.Type)); kind != "" && a.Title != "" {
			key := feed.Key{Kind: kind, ID: strings.TrimPrefix(name, "about ")}
			out.About[key] = described{newTitle(key, a), slices.Clone(similar(a))}
		}
	}
	credits, err := l.store.AllCached(ctx, "credits ")
	if err != nil {
		return err
	}
	for name, body := range credits {
		var keys []feed.Key
		if err := json.Unmarshal(body, &keys); err != nil {
			return err
		}
		out.Credits[strings.TrimPrefix(name, "credits ")] = keys
	}
	f, err := os.Create(to)
	if err != nil {
		return err
	}
	if err := gob.NewEncoder(f).Encode(out); err != nil {
		return err
	}
	l.log.Info("recorded what For You is made from", "seen", len(out.Seen), "about", len(out.About))
	return f.Close()
}
