package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestConnections(t *testing.T) {
	now := time.Now()
	refused := &url.Error{Op: "Get", URL: "http://private:8989/", Err: &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}}
	for _, tt := range []struct {
		in   supervisor.Connection
		want connection
	}{
		{supervisor.Connection{Version: "7.1"}, connection{State: "Connected", Tone: "tone-ok", Detail: "Version 7.1"}},
		{supervisor.Connection{At: now.Add(-3 * time.Minute)}, connection{State: "Connected", Tone: "tone-ok", Detail: "Last used 3 minutes ago"}},
		{supervisor.Connection{}, connection{State: "Not used yet", Tone: "tone-wait", Detail: "Nothing to do with it so far"}},
		{supervisor.Connection{Err: fmt.Errorf("x: %w", supervisor.ErrWrongKey)}, connection{State: "Wrong API key", Tone: "tone-warn", Detail: "It turned the key down"}},
		{supervisor.Connection{Err: refused, At: now.Add(-2 * time.Hour)}, connection{State: "Not working", Tone: "tone-warn", Detail: "Problem: connection refused. Last worked 2 hours ago"}},
		{supervisor.Connection{Err: context.DeadlineExceeded}, connection{State: "Not working", Tone: "tone-warn", Detail: "Problem: it took too long to answer"}},
		{supervisor.Connection{Err: errors.New("502")}, connection{State: "Not working", Tone: "tone-warn", Detail: "Problem: 502"}},
	} {
		if got, _ := newConnections([]supervisor.Connection{tt.in}, now); got[0] != tt.want {
			t.Errorf("%+v: %+v", tt.in, got[0])
		}
	}
	bad, good := supervisor.Connection{Name: "Sonarr", Err: refused}, supervisor.Connection{Name: "Radarr", Version: "7.1"}
	locked := supervisor.Connection{Name: "Radarr", Err: supervisor.ErrWrongKey}
	for name, tt := range map[string]struct {
		in   []supervisor.Connection
		want []string
	}{
		"all fine":     {[]supervisor.Connection{good}, nil},
		"one down":     {[]supervisor.Connection{good, bad}, []string{"Sonarr isn't answering. New episodes can't start until it answers."}},
		"a wrong key":  {[]supervisor.Connection{locked}, []string{"Radarr turned down its API key. New films can't start until the key in the settings is right."}},
		"both of them": {[]supervisor.Connection{bad, bad}, []string{"Sonarr isn't answering. New episodes can't start until it answers.", "Sonarr isn't answering. New episodes can't start until it answers."}},
	} {
		var got []string
		_, broken := newConnections(tt.in, now)
		for _, c := range broken {
			got = append(got, c.Says+". "+c.Stops)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	_, body, _ := send(t, &fakeSource{status: supervisor.Status{Connections: []supervisor.Connection{good, bad}}}, get("/"))
	if !strings.Contains(body, "Version 7.1") || !strings.Contains(body, "Sonarr isn&#39;t answering") || !strings.Contains(body, "connection refused") || strings.Contains(body, "private") {
		t.Error("the connections aren't on the overview, or show an address")
	}
	if strings.Contains(body, "Everything is connected") {
		t.Error("says that all is well when it isn't")
	}
	if _, body, _ := send(t, &fakeSource{status: supervisor.Status{Connections: []supervisor.Connection{good}}}, get("/")); !strings.Contains(body, "Everything is connected") {
		t.Error("doesn't say that all is well")
	}
}
