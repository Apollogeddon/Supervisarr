package supervisor

import (
	"os"
	"testing"
)

// TestMain keeps the tests' databases in memory where it can, as there are thousands of them and most of the
// time went on writing them to disk.
func TestMain(m *testing.M) {
	if dir, err := os.MkdirTemp("/dev/shm", "supervisarr-test-"); err == nil {
		_ = os.Setenv("TMPDIR", dir)
		defer func() { _ = os.RemoveAll(dir) }()
	}
	m.Run()
}
