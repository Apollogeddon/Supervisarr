package web

import (
	"fmt"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// step is one part of the way from the watchlist to being watched.
type step struct {
	Icon, Name string
	Says       string // a few more words, such as when
	Mark       string // done, now, warn or todo
	Current    bool   // where the title is
}

// Spoken is what the look of a step says.
func (s step) Spoken() string {
	return map[string]string{"done": "done", "now": "now", "warn": "needs a look", "todo": "not yet"}[s.Mark]
}

// badge says what kind of title it is.
type badge struct{ Icon, Name, Tone string }

func badges(d supervisor.Details) []badge {
	var out []badge
	switch {
	case d.Kept && d.Has(supervisor.Ready):
		out = append(out, badge{"hard-drive", "Downloaded", ""})
	case d.Kept:
		out = append(out, badge{"hard-drive", "Download", ""})
	case d.Streams:
		out = append(out, badge{"tv", "Streaming", ""})
	}
	if d.Keeping {
		out = append(out, badge{"heart", keepingPill.Text, ""})
	}
	switch {
	case followed(d):
		out = append(out, badge{"bell", "Following", ""})
	case d.Previewed && !d.NotLive:
		out = append(out, badge{"eye", "Following is a preview: nothing changed", "preview"})
	}
	return out
}

func followed(d supervisor.Details) bool { return d.Follow != nil && !d.Idle && !d.NotLive }

// journey is where a title is on its way.
func journey(d supervisor.Details, now time.Time) []step {
	first := step{Icon: "bookmark", Name: "Watchlist", Mark: "done"}
	if d.Kept && d.Follow == nil && !d.Previewed {
		first.Icon, first.Name = "plus", "Added"
	}
	out := []step{first, getting(d, now)}
	// Of what was watched, it doesn't matter that it's gone.
	if !finished(d.TitleStatus) || d.Has(supervisor.Ready) {
		out = append(out, here(d))
	}
	if watching, ok := upTo(d.TitleStatus, now); ok {
		out = append(out, watching)
	}
	at := 0
	for i, s := range out {
		if s.Mark == "warn" {
			at = i
			break
		}
		if s.Mark == "now" || s.Mark == "done" && out[at].Mark != "now" {
			at = i
		}
	}
	out[at].Current = true
	return out
}

// getting is how the search and the download go.
func getting(d supervisor.Details, now time.Time) step {
	for _, w := range d.Waiting {
		if w.Refused && !w.Working {
			return step{Icon: "wrench", Name: "Needs fixing", Mark: "warn"}
		}
	}
	says := func(state supervisor.State) string {
		if n := d.Count(state); n > 0 {
			return plural(n, "episode")
		}
		return ""
	}
	switch {
	case d.Has(supervisor.Looking) && d.NoIndexer:
		return step{Icon: "search", Name: "No indexer works", Says: says(supervisor.Looking), Mark: "warn"}
	case d.Has(supervisor.Coming):
		how := strings.TrimSuffix(progress(d.Download, says(supervisor.Coming)), " downloaded")
		return step{Icon: "download", Name: "On its way", Says: how, Mark: "now"}
	case d.Has(supervisor.Looking) && d.Idle:
		return step{Icon: "search", Name: "Not looking", Says: says(supervisor.Looking), Mark: "todo"}
	case d.Has(supervisor.Looking):
		again := says(supervisor.Looking)
		if wait := d.Next.Sub(now); again == "" && wait > 0 {
			again = "again in " + span(wait)
		}
		return step{Icon: "search", Name: "Finding a copy", Says: again, Mark: "now"}
	case d.Has(supervisor.Ready), d.Has(supervisor.Deleted), d.Count(supervisor.Past) > 0:
		return step{Icon: "search", Name: "Found", Mark: "done"}
	case d.Count(supervisor.Later) > 0:
		return step{Icon: "clock", Name: "For later", Mark: "todo"}
	}
	return step{Icon: "calendar", Name: "Not out yet", Says: comesWhen(d.Upcoming, now), Mark: "now"}
}

// comesWhen is the day that something comes out, or "".
func comesWhen(u *supervisor.Upcoming, now time.Time) string {
	if u == nil {
		return ""
	}
	return sentence(strings.TrimPrefix(strings.TrimPrefix(comesOut(u, now), "Out "), "on "))
}

// here is what there is to watch.
func here(d supervisor.Details) step {
	out := step{Icon: "circle-check", Name: "Ready", Mark: "todo"}
	switch {
	case d.Has(supervisor.Ready):
		out.Mark = "done"
		total := 0
		for _, s := range d.Aired() {
			total += len(s.Episodes)
		}
		if total > 0 {
			out.Says = fmt.Sprintf("%d of %d", d.Count(supervisor.Ready), total)
		}
	case d.State == supervisor.Deleted:
		out.Icon, out.Name, out.Mark = "trash-2", "Deleted", "now"
	}
	return out
}

// upTo is which episode of a show the user is up to, when somebody follows that.
func upTo(t supervisor.TitleStatus, now time.Time) (step, bool) {
	if finished(t) {
		done := step{Icon: "eye", Name: "Watched", Mark: "done"}
		if len(t.Seasons) > 0 {
			if done.Name = "Watched all"; !watchedAll(t) {
				done.Name, done.Says = "Finished", howFar(t)
			}
			if u := t.Upcoming; u != nil && !u.At.IsZero() {
				done.Says = comesWhen(u, now)
			} else if n := toCome(t); n > 0 {
				done.Says = fmt.Sprintf("Waiting for season %d", n)
			}
		}
		return done, true
	}
	if len(t.Seasons) == 0 || t.Watched == nil && !t.CanStart && howFar(t) == "" {
		return step{}, false
	}
	out := step{Icon: "play", Mark: "now"}
	next, _ := upNext(t)
	switch {
	case t.Watched == nil && t.From.Season == 0 && howFar(t) == "":
		out.Name, out.Mark = "Not started", "todo"
	case next == nil || next.State == supervisor.Unaired:
		out.Name, out.Mark, out.Says = "Up to date", "done", comesWhen(t.Upcoming, now)
	default:
		out.Name, out.Says = fmt.Sprintf("Up to S%02d\u00a0E%02d", next.season, next.Number), howFar(t)
	}
	return out, true
}

// toCome is the season with the next episode that isn't out and has no date, or 0.
func toCome(t supervisor.TitleStatus) int {
	for _, s := range t.Seasons {
		for _, e := range s.Episodes {
			if e.State == supervisor.Unaired {
				return s.Number
			}
		}
	}
	return 0
}
