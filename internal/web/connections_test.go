package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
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
		{supervisor.Connection{Version: "7.1"}, connection{"", "Connected", "tone-ok", "Version 7.1"}},
		{supervisor.Connection{At: now.Add(-3 * time.Minute)}, connection{"", "Connected", "tone-ok", "Last used 3 minutes ago"}},
		{supervisor.Connection{}, connection{"", "Not used yet", "tone-wait", "Nothing to do with it so far"}},
		{supervisor.Connection{Err: fmt.Errorf("x: %w", supervisor.ErrWrongKey)}, connection{"", "Wrong API key", "tone-warn", "It turned the key down"}},
		{supervisor.Connection{Err: refused, At: now.Add(-2 * time.Hour)}, connection{"", "Not working", "tone-warn", "Problem: connection refused. Last worked 2 hours ago"}},
		{supervisor.Connection{Err: context.DeadlineExceeded}, connection{"", "Not working", "tone-warn", "Problem: it took too long to answer"}},
		{supervisor.Connection{Err: errors.New("502")}, connection{"", "Not working", "tone-warn", "Problem: 502"}},
	} {
		if got, _ := newConnections([]supervisor.Connection{tt.in}, now); got[0] != tt.want {
			t.Errorf("%+v: %+v", tt.in, got[0])
		}
	}
	bad, good := supervisor.Connection{Name: "Sonarr", Err: refused}, supervisor.Connection{Name: "Radarr", Version: "7.1"}
	for want, in := range map[string][]supervisor.Connection{"No problems": {good}, "1 needs a look": {good, bad}, "2 apps need a look": {bad, bad}} {
		if _, got := newConnections(in, now); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	_, body, _ := send(t, &fakeSource{status: supervisor.Status{Connections: []supervisor.Connection{good, bad}}}, get("/"))
	if !strings.Contains(body, "Version 7.1") || !strings.Contains(body, "1 needs a look") || strings.Contains(body, "private") {
		t.Error("the connections aren't on the overview, or show an address")
	}
}
