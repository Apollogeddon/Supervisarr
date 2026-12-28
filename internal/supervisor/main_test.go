package supervisor

import (
	"net/http"
	"os"
	"testing"
)

// pool keeps connections open for the next request. As it hides the rest of the transport, a test server that
// closes can't close those of every other test, which made for more new connections than a Mac or Windows allows.
type pool struct{ http.RoundTripper }

// TestMain keeps the tests' databases in memory where it can, as there are thousands of them and most of the
// time went on writing them to disk.
func TestMain(m *testing.M) {
	if dir, err := os.MkdirTemp("/dev/shm", "supervisarr-test-"); err == nil {
		_ = os.Setenv("TMPDIR", dir)
		defer func() { _ = os.RemoveAll(dir) }()
	}
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t = t.Clone()
		t.MaxIdleConns, t.MaxIdleConnsPerHost = 0, 20
		http.DefaultTransport = pool{t}
	}
	m.Run()
}
