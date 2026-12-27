package web

import (
	"cmp"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"
)

// testdata/seerr/client.py does the checks, with the library that Home Assistant uses. `task test:clients`
// installs the library and runs this.
func TestSeerrClient(t *testing.T) {
	if os.Getenv("SUPERVISARR_CLIENTS") == "" {
		t.Skip("needs Python and python-overseerr: run task test:clients")
	}
	s := newSeerr(t)
	srv := httptest.NewServer(s)
	defer srv.Close()
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), cmp.Or(os.Getenv("SUPERVISARR_PYTHON"), "python3"), "testdata/seerr/client.py", port)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"request movie 30", "request series 40"} {
		if !slices.Contains(s.calls, want) {
			t.Errorf("%q isn't among what it did: %q", want, s.calls)
		}
	}
}
