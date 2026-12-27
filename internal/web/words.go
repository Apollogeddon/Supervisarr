package web

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

var numbers = []string{"no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"}

// number is a count as a sentence has it.
func number(n int) string {
	if n >= 0 && n < len(numbers) {
		return numbers[n]
	}
	return strconv.Itoa(n)
}

func several(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return number(n) + " " + noun
}

// sentence starts text with a capital.
func sentence(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(first)) + text[size:]
}

// and joins what a sentence lists.
func and(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

// place is an episode of a show, in words.
type place struct {
	season int
	supervisor.Episode
}

func (p place) String() string { return fmt.Sprintf("season %d, episode %d", p.season, p.Number) }

// upNext returns the episode that the user is up to, and the first one from there on that is ready.
// Either is nil when there is none.
func upNext(t supervisor.TitleStatus) (next, ready *place) {
	for _, s := range t.Seasons {
		for _, e := range s.Episodes {
			past := t.Watched != nil && t.Watched.Past(s.Number, e.Number) || t.CanStart && t.From.Past(s.Number, e.Number)
			if past || e.State == supervisor.Past || e.State == supervisor.Deleted {
				continue
			}
			p := &place{s.Number, e}
			if next == nil {
				next = p
			}
			if e.State == supervisor.Ready {
				return next, p
			}
		}
	}
	return next, nil
}

// toWatch says which episode of a show there is to watch, or "" when it's none.
func toWatch(t supervisor.TitleStatus) string {
	next, ready := upNext(t)
	switch {
	case ready == nil:
		return ""
	case t.Watched != nil && next == ready:
		return sentence(ready.String()) + " is next"
	case t.Watched == nil && !t.CanStart:
		// Nobody follows how far the user is.
		return sentence(several(t.Count(supervisor.Ready), "episode")) + " ready"
	}
	return sentence(ready.String()) + " is ready"
}

// progress says how far a download is. rest is for when it isn't known.
func progress(d arr.Download, rest string) string {
	done, known := percent(d)
	switch {
	case known && done == 100:
		return "nearly there"
	case d.TimeLeft > 0 && time.Duration(d.TimeLeft) < time.Minute:
		return "less than a minute"
	case d.TimeLeft > 0:
		return "about " + span(time.Duration(d.TimeLeft))
	case known:
		return strconv.Itoa(done) + "% downloaded"
	}
	return rest
}

// onItsWay says what of a title is coming, and when if the download client knows.
func onItsWay(t supervisor.TitleStatus) string {
	how := progress(t.Download, "")
	n := t.Count(supervisor.Coming)
	if n == 0 {
		switch {
		case strings.HasPrefix(how, "about"), strings.HasPrefix(how, "less"):
			return "On its way, " + how
		case strings.HasSuffix(how, "downloaded"):
			return "Downloading, " + strings.TrimSuffix(how, " downloaded")
		}
		return sentence(or(how, "on its way"))
	}
	what := several(n, "episode")
	if t.Count(supervisor.Ready) > 0 {
		what = several(n, "more episode")
	}
	if how == "" {
		return sentence(what) + " on the way"
	}
	return sentence(what) + ", " + how
}

func or(text, rest string) string {
	if text == "" {
		return rest
	}
	return text
}

// missing is what of a title can't be found.
func missing(t supervisor.TitleStatus) string {
	var last *place
	n := 0
	for _, s := range t.Seasons {
		for _, e := range s.Episodes {
			if e.State == supervisor.Looking {
				n, last = n+1, &place{s.Number, e}
			}
		}
	}
	switch n {
	case 0:
		return ""
	case 1:
		return last.String()
	}
	return several(n, "episode")
}

// problem says in plain words why a search came to nothing. What the apps said is in the details.
func problem(t supervisor.TitleStatus) string {
	turned := strings.ToLower(t.TurnedDown)
	switch {
	case t.NoIndexer:
		return "None of " + appOf(t.Kind) + "'s indexers is working, so it can't be searched for."
	case t.Reason == "":
		return ""
	case strings.Contains(t.Reason, "could not be grabbed"):
		return "There are copies, but none that could be used."
	case strings.Contains(t.Reason, "pack has it"):
		return "No copy of the whole season has turned up yet."
	case strings.Contains(t.Reason, "among 0 found"):
		return "No one is sharing it yet."
	case strings.Contains(turned, "seeder"):
		return "No one is sharing a good copy yet."
	case strings.Contains(turned, "too recently"):
		return "The copies so far are very new, and your settings wait for better ones."
	}
	return "No good copy has turned up yet."
}

// looksAgain says when a title is searched for next.
func looksAgain(t supervisor.TitleStatus, now time.Time) string {
	if t.NoIndexer {
		return "It goes on by itself once one works."
	}
	if wait := t.Next.Sub(now); wait > 0 {
		return "It looks again in " + span(wait) + "."
	}
	return "It looks again in the next few minutes."
}

// comesOut says when a title that isn't out yet is.
func comesOut(u *supervisor.Upcoming, now time.Time) string {
	if u == nil {
		return "Not out yet"
	}
	when := day(u.At, now)
	switch {
	case when == "Today" || when == "Tomorrow":
		return "Out " + strings.ToLower(when)
	case u.At.Sub(now) > 300*24*time.Hour:
		return "Out on " + u.At.In(now.Location()).Format("2 January 2006")
	}
	return "Out on " + when
}

// where is the one line that says where a title is up to. The list for one state says what of the
// title is in that state.
func where(t supervisor.TitleStatus, only supervisor.State, now time.Time) string {
	watch := toWatch(t)
	switch only {
	case supervisor.Coming:
		return onItsWay(t)
	case supervisor.Looking:
		return lookingFor(t, now)
	}
	if len(t.Seasons) == 0 {
		switch t.State {
		case supervisor.Ready:
			return "Ready to watch"
		case supervisor.Coming:
			return onItsWay(t)
		case supervisor.Looking:
			return lookingFor(t, now)
		case supervisor.Deleted:
			return "You deleted it"
		}
		return comesOut(t.Upcoming, now)
	}
	switch {
	case watch != "" && t.NoIndexer:
		return watch + ". Can't look for " + missing(t) + ", as no indexer works"
	case watch != "" && t.Count(supervisor.Looking) > 0 && t.Reason != "":
		return watch + ". Can't find " + missing(t) + " yet"
	case watch != "":
		return watch
	case t.Count(supervisor.Coming) > 0:
		return onItsWay(t)
	case t.Count(supervisor.Looking) > 0:
		return lookingFor(t, now)
	case t.Count(supervisor.Ready) > 0:
		return "Nothing new since the last one you watched"
	case t.State == supervisor.Deleted:
		return "You deleted what there was"
	}
	return comesOut(t.Upcoming, now)
}

// whereKept is the one line about a title that its app looks after, and its colour.
func whereKept(t supervisor.KeptTitle, now time.Time) (text, colour string) {
	show := t.Kind == "series"
	switch {
	case t.OnlyPlex:
		return "Only in Plex", "tone-wait"
	case t.Keeping:
		return keepingPill.Text, keepingPill.Tone
	case t.State == supervisor.Coming:
		return "On its way", "tone-wait"
	case t.State == supervisor.Looking && t.Idle:
		return appOf(t.Kind) + " isn't looking for it", "tone-warn"
	case t.State == supervisor.Looking:
		return appOf(t.Kind) + " is looking for it", "tone-wait"
	case show && t.Next != nil:
		text = "Next episode " + strings.TrimPrefix(strings.TrimPrefix(comesOut(&supervisor.Upcoming{At: *t.Next}, now), "Out "), "on ")
		if t.State == supervisor.Ready {
			return text, "tone-ok"
		}
		return text, "tone-wait"
	case t.State == supervisor.Ready && t.Missing > 0:
		return keptPill.Text + ", without " + several(t.Missing, "episode"), "tone-ok"
	case t.State == supervisor.Ready:
		return keptPill.Text, keptPill.Tone
	case t.Next != nil:
		return comesOut(&supervisor.Upcoming{At: *t.Next}, now), "tone-wait"
	}
	return comesOut(nil, now), "tone-wait"
}

func lookingFor(t supervisor.TitleStatus, now time.Time) string {
	what := or(missing(t), "it")
	if t.NoIndexer {
		return "Can't look for " + what + ", as no indexer works"
	}
	if t.Reason != "" {
		return "Can't find " + what + " yet"
	}
	if wait := t.Next.Sub(now); wait > 0 {
		return "Looking for " + what + " again in " + span(wait)
	}
	return "Looking for " + what
}

// tone is the colour that goes with where.
func tone(t supervisor.TitleStatus) string {
	switch {
	case t.CanSearch() && (t.Reason != "" || t.NoIndexer):
		return "tone-warn"
	case t.Has(supervisor.Ready):
		return "tone-ok"
	}
	return "tone-wait"
}
