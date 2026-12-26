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
	hour := now.Add(-2 * time.Hour)
	for _, tt := range []struct {
		in    supervisor.Connection
		check check
		row   string
	}{
		{supervisor.Connection{Name: "Radarr", Version: "7.1"}, check{markOK, "Radarr: connected, version 7.1"}, ""},
		{supervisor.Connection{Name: "Plex", At: hour}, check{markOK, "Plex: connected"}, ""},
		{supervisor.Connection{Name: "Plex"}, check{markUnknown, "Plex: not used yet"}, ""},
		{supervisor.Connection{Name: "Radarr", Err: fmt.Errorf("x: %w", supervisor.ErrWrongKey)}, check{markWarn, "Radarr: wrong API key"}, "Radarr turned down its API key. New films can't start, and your films are missing from this page, until the key in the settings is right."},
		{supervisor.Connection{Name: "Sonarr", Err: refused, At: hour}, check{markWarn, "Sonarr: not answering"}, "Sonarr isn't answering. New episodes can't start, and your shows are missing from this page, until it answers. Problem: connection refused. It last worked 2 hours ago."},
		{supervisor.Connection{Name: "Torrent client", Err: context.DeadlineExceeded}, check{markWarn, "Torrent client: not answering"}, "The torrent client isn't answering. New downloads can't start until it answers. Problem: it took too long to answer."},
		{supervisor.Connection{Name: "Home Assistant", Err: errors.New("502")}, check{markWarn, "Home Assistant: not answering"}, "Home Assistant isn't answering. It isn't told about titles that are ready. Problem: 502."},
	} {
		all, broken := newConnections([]supervisor.Connection{tt.in}, now)
		if all[0] != tt.check || says(broken) != tt.row {
			t.Errorf("%+v: %+v, %q", tt.in, all, says(broken))
		}
	}
	bad, good := supervisor.Connection{Name: "Sonarr", Err: refused}, supervisor.Connection{Name: "Radarr", Version: "7.1"}
	_, body, _ := send(t, &fakeSource{status: supervisor.Status{Connections: []supervisor.Connection{good, bad}, Problems: []error{fmt.Errorf("sonarr: %w", refused)}}}, get("/"))
	if !strings.Contains(body, "version 7.1") || !strings.Contains(body, "Sonarr isn&#39;t answering") || !strings.Contains(body, "connection refused") || strings.Contains(body, "private") {
		t.Error("the connections aren't on the overview, or show an address")
	}
	if strings.Contains(body, "Some titles are missing") {
		t.Error("says at the top too that Sonarr is down")
	}
	if _, body, _ := send(t, &fakeSource{status: supervisor.Status{Connections: []supervisor.Connection{good}, Problems: []error{errors.New("sonarr: odd")}}}, get("/")); !strings.Contains(body, "Some titles are missing") {
		t.Error("no word of titles that are missing for another reason")
	}
}
