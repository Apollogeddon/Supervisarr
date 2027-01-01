package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	cookieName = "supervisarr"
	// sessionFor is how long a login lasts without use.
	sessionFor = 24 * time.Hour
	// maxFailures is how many wrong passwords are allowed each failureWindow, from everyone together,
	// as a proxy in front hides who sent them.
	maxFailures   = 10
	failureWindow = time.Minute
)

// Guard lets in those who logged in with the password. It outlives the pages, which are made anew when a setting changes.
type Guard struct {
	password [sha256.Size]byte
	now      func() time.Time

	mu       sync.Mutex
	sessions map[string]time.Time // when each runs out
	failures int
	since    time.Time // when the first of failures was
}

// NewGuard returns the guard of a password.
func NewGuard(password string) *Guard {
	return &Guard{password: sha256.Sum256([]byte(password)), now: time.Now, sessions: map[string]time.Time{}}
}

// login returns a new session, or why there is none.
func (g *Guard) login(password string) (session, problem string, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if now.Sub(g.since) >= failureWindow {
		g.failures, g.since = 0, now
	}
	if g.failures >= maxFailures {
		return "", "Too many failed logins. Wait a minute and try again.", http.StatusTooManyRequests
	}
	given := sha256.Sum256([]byte(password))
	if subtle.ConstantTimeCompare(given[:], g.password[:]) != 1 {
		g.failures++
		return "", "Wrong password.", http.StatusUnauthorized
	}
	for id, end := range g.sessions {
		if now.After(end) {
			delete(g.sessions, id)
		}
	}
	session = rand.Text()
	g.sessions[session] = now.Add(sessionFor)
	return session, "", http.StatusOK
}

// valid reports whether a request is logged in, and keeps its session going.
func (g *Guard) valid(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	end, ok := g.sessions[c.Value]
	if !ok || g.now().After(end) {
		return false
	}
	g.sessions[c.Value] = g.now().Add(sessionFor)
	return true
}

func (g *Guard) logout(r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.sessions, c.Value)
	}
}

// protect sends those who aren't logged in to the login page.
func (g *Guard) protect(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !g.valid(r) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

// setCookie saves a session in the browser, or clears it when session is empty.
func setCookie(w http.ResponseWriter, r *http.Request, session string) {
	c := &http.Cookie{ //nolint:gosec // Secure depends on the connection, as below
		Name: cookieName, Value: session, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		// Not always, as browsers drop a Secure cookie over plain HTTP, which home networks often use.
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	}
	if session == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}
