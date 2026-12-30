package web

import (
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestFinished(t *testing.T) {
	show := func(states ...supervisor.State) supervisor.TitleStatus {
		out := supervisor.TitleStatus{Kind: "series", ID: 4, Title: "Low Tide", State: supervisor.Ready}
		for i, state := range states {
			out.Seasons = append(out.Seasons, supervisor.Season{Number: i + 1, Episodes: []supervisor.Episode{{ID: i + 1, Number: 1, State: state}}})
		}
		return out
	}
	const R, L, C, U = supervisor.Ready, supervisor.Looking, supervisor.Coming, supervisor.Unaired
	for name, c := range map[string]struct {
		title     supervisor.TitleStatus
		seen      []int
		place     *store.Place
		done, all bool
	}{
		"nothing":                    {show(R, R), nil, nil, false, false},
		"all":                        {show(R, R), []int{1, 2}, nil, true, true},
		"the latest":                 {show(R, R), []int{2}, nil, true, false},
		"the latest that is out":     {show(R, R, U), []int{2}, nil, true, false},
		"not the latest":             {show(R, R), []int{1}, nil, false, false},
		"an older one is on its way": {show(C, R), []int{2}, nil, false, false},
		"an older one is looked for": {show(L, R), []int{2}, nil, false, false},
		"where the user is":          {show(R, R), nil, &store.Place{Season: 2, Episode: 1, Seen: true}, true, true},
		"none of it is out":          {show(U), nil, nil, false, false},
	} {
		c.title.Watched = c.place
		for _, i := range c.seen {
			c.title.Seasons[i-1].Episodes[0].Seen = true
		}
		if finished(c.title) != c.done || watchedAll(c.title) != c.all {
			t.Errorf("%s: finished %t, watched all %t", name, finished(c.title), watchedAll(c.title))
		}
		if p := placeOf(c.title, time.Time{}, time.Now()); (p.Shelf == onFinished) != c.done {
			t.Errorf("%s: is in %q", name, p.Shelf)
		}
	}

	// The page offers to mark the rest, and doesn't say that all of it was watched.
	d := supervisor.Details{TitleStatus: show(R, R), Kept: true, Streams: true}
	d.Seasons[1].Episodes[0].Seen = true
	_, body, _ := send(t, &fakeSource{details: d}, get("/title/series/4"))
	wants(t, "its page", body, "</svg>Watched</button>", "<b>Finished</b>", "1 of 2 watched")

	kept := supervisor.KeptTitle{Kind: "series", ID: 4, State: supervisor.Ready, Files: 3, Finished: true, Watching: time.Now()}
	if p := placeOfKept(kept, time.Now()); p.Shelf != onFinished || p.Mark.Icon != "eye" {
		t.Errorf("a download is in %q", p.Shelf)
	}
	kept.Missing = 2
	if p := placeOfKept(kept, time.Now()); p.Shelf != onFinished || p.Mark.Tone != "warn" {
		t.Errorf("one without episodes: %+v", p)
	}
	kept.State = supervisor.Coming
	if p := placeOfKept(kept, time.Now()); p.Shelf != onWay {
		t.Errorf("one with more on its way is in %q", p.Shelf)
	}
}
