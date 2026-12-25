package web

import (
	"context"
	"errors"
	"syscall"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// connection is how an app is doing, in the user's words.
type connection struct {
	Name, State, Tone, Detail string
}

// newConnections also sums them up.
func newConnections(in []supervisor.Connection, now time.Time) (out []connection, summary string) {
	bad := 0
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
		if c.Err != nil {
			bad++
		}
		out = append(out, v)
	}
	switch bad {
	case 0:
		return out, "No problems"
	case 1:
		return out, "1 needs a look"
	}
	return out, plural(bad, "app") + " need a look"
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
