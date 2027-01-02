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
	if text == "" {
		return ""
	}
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
			if past || e.Seen || e.State == supervisor.Past || e.State == supervisor.Deleted {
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

// finished reports whether the user is done with a title: the film or the latest episode that is out was watched,
// and nothing older is being fetched.
func finished(t supervisor.TitleStatus) bool {
	if watchedAll(t) {
		return true
	}
	aired := t.Aired()
	if len(aired) == 0 || t.Has(supervisor.Coming) || t.Has(supervisor.Looking) {
		return false
	}
	last := aired[len(aired)-1]
	e := last.Episodes[len(last.Episodes)-1]
	return e.Seen || t.Watched != nil && t.Watched.Past(last.Number, e.Number)
}

// watchedAll reports whether everything of a title that is out was watched.
func watchedAll(t supervisor.TitleStatus) bool {
	if len(t.Seasons) == 0 {
		return t.Seen
	}
	any := false
	for _, s := range t.Aired() {
		for _, e := range s.Episodes {
			if !e.Seen && (t.Watched == nil || !t.Watched.Past(s.Number, e.Number)) {
				return false
			}
			any = true
		}
	}
	return any
}

// howFar is how many of the episodes that are out were watched, or "" when none is known to be.
func howFar(t supervisor.TitleStatus) string {
	seen, out := 0, 0
	for _, s := range t.Aired() {
		for _, e := range s.Episodes {
			if out++; e.Seen {
				seen++
			}
		}
	}
	if seen == 0 {
		return ""
	}
	return fmt.Sprintf("%d of %d watched", seen, out)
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

// waitingAt says that the download client has a download wait, and how far it is.
func waitingAt(percent int) string { return "waiting at " + strconv.Itoa(percent) + "%" }

// progress says how far a download is. rest is for when it isn't known.
func progress(d arr.Download, rest string) string {
	done, known := percent(d)
	switch {
	case known && done == 100:
		return "nearly there"
	case known && d.Queued():
		return waitingAt(done)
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
