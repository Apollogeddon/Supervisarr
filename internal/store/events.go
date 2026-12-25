package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const eventsSchema = `
CREATE TABLE IF NOT EXISTS events (
	id      INTEGER PRIMARY KEY,
	at      INTEGER NOT NULL,
	key     TEXT NOT NULL,
	what    TEXT NOT NULL,
	kind    TEXT NOT NULL,
	title   TEXT NOT NULL,
	message TEXT NOT NULL,
	tmdb    INTEGER NOT NULL,
	tvdb    INTEGER NOT NULL,
	sent    INTEGER NOT NULL DEFAULT 0,
	UNIQUE (key, what)
);
CREATE TABLE IF NOT EXISTS webhook (
	id      INTEGER PRIMARY KEY CHECK (id = 1),
	url     TEXT NOT NULL,
	types   INTEGER NOT NULL,
	payload TEXT NOT NULL
);`

// Event is news about a title, for others to hear.
type Event struct {
	ID      int
	At      time.Time
	Key     string // the title's
	What    string // each happens once to a title
	Kind    string // movie or series
	Title   string
	Message string
	TMDB    int // of a movie
	TVDB    int // of a show
}

// Announce queues an event, unless the title has had it already.
func (s *Store) Announce(ctx context.Context, e Event) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO events (at, key, what, kind, title, message, tmdb, tvdb) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.At.Unix(), e.Key, e.What, e.Kind, e.Title, e.Message, e.TMDB, e.TVDB)
	return err
}

// Unsent returns the events since then that haven't been sent, oldest first.
func (s *Store) Unsent(ctx context.Context, since time.Time) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, key, what, kind, title, message, tmdb, tvdb FROM events WHERE sent = 0 AND at >= ? ORDER BY id`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Event
	for rows.Next() {
		var e Event
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Key, &e.What, &e.Kind, &e.Title, &e.Message, &e.TMDB, &e.TVDB); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Sent records that an event was sent.
func (s *Store) Sent(ctx context.Context, id int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE events SET sent = 1 WHERE id = ?`, id)
	return err
}

// Webhook is where events go, as it was registered. Types and Payload are only kept to be read back.
type Webhook struct {
	URL     string
	Types   int
	Payload string
}

// Webhook returns the webhook, which is empty until one is registered.
func (s *Store) Webhook(ctx context.Context) (Webhook, error) {
	var w Webhook
	err := s.db.QueryRowContext(ctx, `SELECT url, types, payload FROM webhook`).Scan(&w.URL, &w.Types, &w.Payload)
	if errors.Is(err, sql.ErrNoRows) {
		return w, nil
	}
	return w, err
}

// SetWebhook replaces the webhook.
func (s *Store) SetWebhook(ctx context.Context, w Webhook) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO webhook VALUES (1, ?, ?, ?)`, w.URL, w.Types, w.Payload)
	return err
}
