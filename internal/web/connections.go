package web

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// connection is how an app is doing, in the user's words.
type connection struct {
	Name, State, Tone, Detail string
	Stops                     string // what can't happen without it, when it doesn't work
	Says                      string // that it doesn't
}

// stops is what each app is for.
var stops = map[string]string{
	"Plex":           "New titles on your watchlist aren't picked up until it answers.",
	"Radarr":         "New films can't start until it answers.",
	"Sonarr":         "New episodes can't start until it answers.",
	"Torrent client": "New downloads can't start until it answers.",
	"Home Assistant": "It isn't told about titles that are ready.",
}

// newConnections also returns those that don't work.
func newConnections(in []supervisor.Connection, now time.Time) (out, broken []connection) {
	for _, c := range in {
		v := connection{Name: c.Name, State: "Connected", Tone: "tone-ok"}
		switch {
		case errors.Is(c.Err, supervisor.ErrWrongKey):
			v.State, v.Tone, v.Detail = "Wrong API key", "tone-warn", "It turned the key down"
		case c.Err != nil:
			v.State, v.Tone, v.Detail = "Not working", "tone-warn", "Problem: "+cause(c.Err)
			if !c.At.IsZero() {
				v.Detail += ". Last worked " + ago(now.Sub(c.At))
			}
		case c.Version != "":
			v.Detail = "Version " + c.Version
		case !c.At.IsZero():
			v.Detail = "Last used " + ago(now.Sub(c.At))
		default:
			v.State, v.Tone, v.Detail = "Not used yet", "tone-wait", "Nothing to do with it so far"
		}
		out = append(out, v)
		if c.Err != nil {
			name := c.Name
			if name == "Torrent client" {
				name = "The torrent client"
			}
			v.Stops, v.Says = stops[c.Name], name+" isn't answering"
			if errors.Is(c.Err, supervisor.ErrWrongKey) {
				v.Says, v.Stops = name+" turned down its API key", strings.Replace(v.Stops, "until it answers", "until the key in the settings is right", 1)
			}
			broken = append(broken, v)
		}
	}
	return out, broken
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
