package health

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestUnhealthyOnceAGoodPassIsOverdue(t *testing.T) {
	m := New(time.Hour)
	now := time.Now()
	m.now = func() time.Time { return now }
	status := func() int {
		w := httptest.NewRecorder()
		m.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		return w.Code
	}
	if got := status(); got != 200 {
		t.Errorf("at start: %d", got)
	}
	now = now.Add(2 * time.Hour)
	if got := status(); got != 503 {
		t.Errorf("overdue: %d", got)
	}
	m.Good()
	if got := status(); got != 200 {
		t.Errorf("after a good pass: %d", got)
	}
}
