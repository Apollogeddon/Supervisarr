// Package health answers liveness checks.
package health

import (
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Monitor tracks when the last good pass was.
type Monitor struct {
	mu    sync.Mutex
	last  time.Time
	limit time.Duration
	now   func() time.Time
}

// New returns a monitor that turns unhealthy once limit goes by without a good pass. Starting
// counts as one, so the first pass gets the same time.
func New(limit time.Duration) *Monitor {
	return &Monitor{last: time.Now(), limit: limit, now: time.Now}
}

// Good records a good pass.
func (m *Monitor) Good() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last = m.now()
}

// ServeHTTP replies 200, or 503 when the last good pass was too long ago.
func (m *Monitor) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	age := m.now().Sub(m.last)
	m.mu.Unlock()
	if age > m.limit {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_, _ = fmt.Fprintf(w, "last good pass %s ago\n", age.Round(time.Second))
}
