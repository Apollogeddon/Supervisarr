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

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestConnections(t *testing.T) {
	now := time.Now()
	refused := &url.Error{Op: "Get", URL: "http://private:8989/", Err: &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}}
	hour := now.Add(-2 * time.Hour)
	for _, tt := range []struct {
		in    supervisor.Connection
		state indicator
		row   string
	}{
		{supervisor.Connection{Name: "Radarr", Version: "7.1"}, indicator{markOK, "Radarr", ""}, ""},
		{supervisor.Connection{Name: "Plex", At: hour}, indicator{markOK, "Plex", ""}, ""},
		{supervisor.Connection{Name: "Plex"}, indicator{markUnknown, "Plex", "Not checked"}, ""},
		{supervisor.Connection{Name: "Radarr", Err: fmt.Errorf("x: %w", supervisor.ErrWrongKey)}, indicator{markWarn, "Radarr", "Wrong key"}, "Radarr turned down its API key. New films can't start, and your films are missing from this page, until the key in the settings is right."},
		{supervisor.Connection{Name: "Sonarr", Err: refused, At: hour}, indicator{markWarn, "Sonarr", "Not answering"}, "Sonarr isn't answering. New episodes can't start, and your shows are missing from this page, until it answers. Problem: connection refused. It last worked 2 hours ago."},
		{supervisor.Connection{Name: "Torrent", Err: context.DeadlineExceeded}, indicator{markWarn, "Torrent", "Not answering"}, "The torrent client isn't answering. New downloads can't start until it answers. Problem: it took too long to answer."},
		{supervisor.Connection{Name: "Home Assistant", Err: errors.New("502")}, indicator{markWarn, "Home Assistant", "Not answering"}, "Home Assistant isn't answering. It isn't told about titles that are ready. Problem: 502."},
	} {
		all, broken := newServices(supervisor.Status{Connections: []supervisor.Connection{tt.in}}, now)
		if all[0] != tt.state || says(broken) != tt.row {
			t.Errorf("%+v: %+v, %q", tt.in, all, says(broken))
		}
	}
	bad, good := supervisor.Connection{Name: "Sonarr", Err: refused}, supervisor.Connection{Name: "Radarr", Version: "7.1"}
	_, body, _ := send(t, &fakeSource{status: supervisor.Status{Connections: []supervisor.Connection{good, bad}, Problems: []error{fmt.Errorf("sonarr: %w", refused)}}}, get("/"))
	if !strings.Contains(body, "Versions: Radarr 7.1") || !strings.Contains(body, "Sonarr isn&#39;t answering") || !strings.Contains(body, "connection refused") || strings.Contains(body, "private") {
		t.Error("the connections aren't on the overview, or show an address")
	}
	if strings.Contains(body, "Some titles are missing") {
		t.Error("says at the top too that Sonarr is down")
	}
	if _, body, _ := send(t, &fakeSource{status: supervisor.Status{Connections: []supervisor.Connection{good}, Problems: []error{errors.New("sonarr: odd")}}}, get("/")); !strings.Contains(body, "Some titles are missing") {
		t.Error("no word of titles that are missing for another reason")
	}
}

func TestPartsOfAFailedCheck(t *testing.T) {
	down := errors.New("refused")
	both := errors.Join(fmt.Errorf("radarr: %w", down), errors.New("sonarr: no quality profile called HD"))
	st := supervisor.Status{
		Last:        supervisor.LastPass{At: time.Now(), Err: both},
		Connections: []supervisor.Connection{{Name: "Radarr", Err: down}, {Name: "Sonarr", Version: "5"}},
	}
	_, body, _ := send(t, &fakeSource{status: st}, get("/"))
	if !strings.Contains(body, "didn&#39;t finish") || !strings.Contains(body, "sonarr: no quality profile called HD") || strings.Contains(body, "radarr: refused") {
		t.Error("the check failed for two reasons, and the one without a row isn't there, or both are")
	}
	st.Last.Err = errors.Join(fmt.Errorf("radarr: %w", down))
	if _, body, _ := send(t, &fakeSource{status: st}, get("/")); strings.Contains(body, "didn&#39;t finish") {
		t.Error("says twice that Radarr is down")
	}
}

func TestAppThatOnlySaysItsThere(t *testing.T) {
	all := []string{supervisor.CheckIndexers, supervisor.CheckMessages, supervisor.CheckDisks, supervisor.CheckFolders, supervisor.CheckDownloads}
	st := supervisor.Status{
		Connections: []supervisor.Connection{{Name: "Torrent", Version: "v5.3"}, {Name: "Radarr", Version: "7"}, {Name: "Sonarr", Version: "5"}},
		Health:      supervisor.Health{At: time.Now(), Unknown: []supervisor.Unknown{{App: "Radarr", Checks: all[:2], Err: errors.New("status 500")}, {App: "Radarr", Checks: all[2:], Err: context.DeadlineExceeded}, {App: "Sonarr", Checks: all[:1], Err: errors.New("odd")}}},
	}
	_, services, checks := newRows(st, time.Now())
	if want := []indicator{{markOK, "Torrent", ""}, {markUnknown, "Radarr", "Couldn't be checked"}, {markOK, "Sonarr", ""}}; !slices.Equal(services, want) {
		t.Errorf("services: %+v", services)
	}
	for _, want := range []string{"Versions: Torrent 5.3, Radarr 7, Sonarr 5", "Radarr: couldn't check indexers and health messages, as status 500", "Radarr: couldn't check disk space, folders and downloads, as it took too long to answer"} {
		if !slices.Contains(checks, check{markUnknown, want}) {
			t.Errorf("no %q in %+v", want, checks)
		}
	}
}

func TestSaysWhatAVersionMeans(t *testing.T) {
	t.Parallel()
	in := []supervisor.Version{{App: "Radarr", Version: "5.28.0.1", Known: arr.TooOld}, {App: "Sonarr", Version: "6.1.0.1", Known: arr.TooNew}, {App: "Sonarr", Version: "4.0.20.1", Known: arr.Limited}}
	var got []string
	for _, row := range newTroubles(supervisor.Status{Health: supervisor.Health{Versions: in}}, false) {
		got = append(got, row.Says+". "+row.Stops)
	}
	for _, c := range limits(in) {
		got = append(got, c.Text)
	}
	want := []string{
		"Radarr 5 is too old for supervisarr. Some things may not work. Update it to Radarr 6 or later.",
		"Sonarr 6 is newer than supervisarr knows. Some things may not work. Look for an update of supervisarr.",
		"Sonarr 4 can't take packs of several seasons. Sonarr 5 can",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
