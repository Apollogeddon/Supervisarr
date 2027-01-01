package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// client is what the torrent client is called.
const client = "Torrent"

// stops is what each app is for.
var stops = map[string]string{
	"Plex":     "New titles on your watchlist aren't picked up until it answers.",
	"Radarr":   "New films can't start, and your films are missing from this page, until it answers.",
	"Sonarr":   "New episodes can't start, and your shows are missing from this page, until it answers.",
	client:     "New downloads can't start until it answers.",
	"Prowlarr": "Radarr and Sonarr can't search the indexers they have from it until it answers.",
}

// indicator is how one service or indexer is doing. Says is empty for one that works.
type indicator struct{ Mark, Name, Says string }

// newServices says how each app is doing, and what the ones that don't work stop.
func newServices(st supervisor.Status, now time.Time) (all []indicator, broken []trouble) {
	for _, c := range st.Connections {
		one := indicator{Mark: markOK, Name: c.Name, Says: inShort(c.Version)}
		if c.Err == nil {
			for _, v := range st.Health.Versions {
				if v.App != c.Name {
					continue
				}
				switch v.Known {
				case arr.TooOld:
					one.Mark, one.Says = markWarn, fmt.Sprintf("%s, needs %d", inShort(v.Version), arr.First(v.App))
				case arr.TooNew:
					one.Mark, one.Says = markWarn, inShort(v.Version)+", untested"
				}
			}
			switch {
			case c.Version == "" && c.At.IsZero():
				one.Mark, one.Says = markUnknown, "Not checked"
			case st.Health.Unchecked(c.Name):
				one.Mark, one.Says = markUnknown, "Couldn't be checked"
			}
			all = append(all, one)
			continue
		}
		name := c.Name
		if name == client {
			name = "The torrent client"
		}
		one.Mark, one.Says = markWarn, "Not answering"
		t := trouble{Key: c.Name, Says: name + " isn't answering", Stops: stops[c.Name], Details: []string{"Problem: " + cause(c.Err) + "."}}
		if errors.Is(c.Err, supervisor.ErrWrongKey) {
			one.Says, t.Says, t.Details = "Wrong key", name+" turned down its API key", nil
			t.Stops = strings.Replace(t.Stops, "until it answers", "until the key in the settings is right", 1)
		} else if !c.At.IsZero() {
			t.Details[0] += " It last worked " + ago(now.Sub(c.At)) + "."
		}
		all, broken = append(all, one), append(broken, t)
	}
	return all, broken
}

// inShort is a version without what only its makers need: 7.1.2 of v7.1.2.11103-abc.
func inShort(version string) string {
	version, _, _ = strings.Cut(strings.TrimPrefix(version, "v"), "-")
	parts := strings.Split(version, ".")
	return strings.Join(parts[:min(len(parts), 3)], ".")
}

// cause is the short reason at the bottom of a network error, without the address.
func cause(err error) string {
	var number syscall.Errno
	switch {
	case errors.As(err, &number):
		return number.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "it took too long to answer"
	}
	return err.Error()
}
