package web

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// stops is what each app is for.
var stops = map[string]string{
	"Plex":           "New titles on your watchlist aren't picked up until it answers.",
	"Radarr":         "New films can't start, and your films are missing from this page, until it answers.",
	"Sonarr":         "New episodes can't start, and your shows are missing from this page, until it answers.",
	"Torrent client": "New downloads can't start until it answers.",
	"Home Assistant": "It isn't told about titles that are ready.",
}

// newConnections says how each app is doing, and what the ones that don't work stop.
func newConnections(in []supervisor.Connection, now time.Time) (all []check, broken []trouble) {
	for _, c := range in {
		if c.Err == nil {
			v := check{markOK, c.Name + ": connected"}
			switch {
			case c.Version != "":
				v.Text += ", version " + strings.TrimPrefix(c.Version, "v")
			case c.At.IsZero():
				v = check{markUnknown, c.Name + ": not used yet"}
			}
			all = append(all, v)
			continue
		}
		name := c.Name
		if name == "Torrent client" {
			name = "The torrent client"
		}
		t := trouble{Key: c.Name, Says: name + " isn't answering", Stops: stops[c.Name], Details: []string{"Problem: " + cause(c.Err) + "."}}
		v := check{markWarn, c.Name + ": not answering"}
		if errors.Is(c.Err, supervisor.ErrWrongKey) {
			v.Text, t.Says, t.Details = c.Name+": wrong API key", name+" turned down its API key", nil
			t.Stops = strings.Replace(t.Stops, "until it answers", "until the key in the settings is right", 1)
		} else if !c.At.IsZero() {
			t.Details[0] += " It last worked " + ago(now.Sub(c.At)) + "."
		}
		all, broken = append(all, v), append(broken, t)
	}
	return all, broken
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
