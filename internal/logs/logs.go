// Package logs keeps the latest of what the app logs, for its Logs page.
package logs

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	fileName = "supervisarr.log"
	// maxLines is how many lines stay in memory.
	maxLines = 1000
	// maxLine is how many bytes of one line are kept.
	maxLine = 4000
	// maxFile is where the file starts again. The one before it is kept too, so the disk holds two.
	maxFile = 1 << 20
)

// Line is something that was logged, without any secrets.
type Line struct {
	At     time.Time  `json:"at"`
	Level  slog.Level `json:"level"`
	Text   string     `json:"text"`
	Fields []Field    `json:"fields,omitempty"`
	// Times is how often it was logged that day, and First when that was first.
	Times int       `json:"-"`
	First time.Time `json:"-"`
}

// Field is a detail of a line.
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Log is the latest lines, in memory and in a file that outlives a restart.
type Log struct {
	secrets *strings.Replacer

	mu    sync.Mutex
	lines []Line // the latest last
	path  string
	file  *os.File // nil when it can't be written
	size  int64
}

// Open reads the log that an earlier run left in dir, and goes on with it. The secrets are never kept or
// shown. With an error the log still works, but only in memory.
func Open(dir string, secrets ...string) (*Log, error) {
	l := &Log{secrets: replacer(secrets), path: filepath.Join(dir, fileName)}
	err := errors.Join(l.read(l.path+".1"), l.read(l.path))
	if err != nil {
		return l, fmt.Errorf("read the log: %w", err)
	}
	return l, l.open()
}

func (l *Log) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	l.file, l.size = f, info.Size()
	return nil
}

func (l *Log) read(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	in := bufio.NewScanner(f)
	for in.Scan() {
		var line Line
		// One that was cut off, as when the disk was full, is no reason to lose the rest.
		if json.Unmarshal(in.Bytes(), &line) == nil && !line.At.IsZero() {
			l.add(l.tidy(line))
		}
	}
	if err := in.Err(); !errors.Is(err, bufio.ErrTooLong) {
		return err
	}
	return nil
}

// Close closes the file. What is logged later is only kept in memory.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	return f.Close()
}

// Lines returns the lines that are kept, newest first.
func (l *Log) Lines() []Line {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := slices.Clone(l.lines)
	slices.Reverse(out)
	return out
}

// Redact returns text without the configuration's secrets, and without what may be anyone else's.
func (l *Log) Redact(text string) string { return Redact(l.secrets.Replace(text)) }

// tidy makes a line safe to keep, and no longer than maxLine.
func (l *Log) tidy(line Line) Line {
	left := maxLine
	fit := func(text string) string {
		text = clean(l.Redact(text))
		if len(text) > left {
			cut := left
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
			text = text[:cut] + "…"
		}
		left = max(left-len(text), 0)
		return text
	}
	line.Text = fit(line.Text)
	var fields []Field
	for _, f := range line.Fields {
		if left == 0 {
			break
		}
		if keyName.MatchString(f.Name) && f.Value != "" {
			f.Value = hidden
		}
		fields = append(fields, Field{fit(f.Name), fit(f.Value)})
	}
	line.Fields = fields
	return line
}

// add puts a line last. The same one again on the same day only counts, as a problem that lasts is
// logged in every pass and would push out all else.
func (l *Log) add(line Line) {
	line.Times, line.First = 1, line.At
	day := line.At.Local().Format(time.DateOnly)
	for i, old := range l.lines {
		if old.Level == line.Level && old.Text == line.Text && slices.Equal(old.Fields, line.Fields) && old.At.Local().Format(time.DateOnly) == day {
			line.Times, line.First = old.Times+1, old.First
			l.lines = slices.Delete(l.lines, i, i+1)
			break
		}
	}
	l.lines = append(l.lines, line)
	if over := len(l.lines) - maxLines; over > 0 {
		l.lines = slices.Delete(l.lines, 0, over)
	}
}

// keep adds a line to memory and to the file.
func (l *Log) keep(line Line) error {
	line = l.tidy(line)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.add(line)
	if l.file == nil {
		return nil
	}
	b, err := json.Marshal(line)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if l.size > 0 && l.size+int64(len(b)) > maxFile {
		_ = l.file.Close()
		l.file = nil
		if os.Rename(l.path, l.path+".1") != nil {
			// Losing what is there beats a file that grows for ever.
			if err := os.Remove(l.path); err != nil {
				return err
			}
		}
		if err := l.open(); err != nil {
			return err
		}
	}
	n, err := l.file.Write(b)
	l.size += int64(n)
	return err
}

type decided struct{}

// Decided marks what is logged with the context as a decision that the database has. The page shows
// those from there, so they aren't kept twice.
func Decided(ctx context.Context) context.Context { return context.WithValue(ctx, decided{}, true) }

// Handler returns a handler that keeps what is logged.
func (l *Log) Handler() slog.Handler { return handler{log: l} }

type handler struct {
	log    *Log
	fields []Field
	group  string // of the fields to come, with a dot after it
}

func (h handler) Enabled(_ context.Context, level slog.Level) bool { return level >= slog.LevelInfo }

func (h handler) Handle(ctx context.Context, r slog.Record) error {
	if ctx.Value(decided{}) != nil {
		return nil
	}
	fields := slices.Clip(h.fields)
	r.Attrs(func(a slog.Attr) bool {
		fields = flatten(fields, h.group, a)
		return true
	})
	at := r.Time
	if at.IsZero() {
		at = time.Now()
	}
	return h.log.keep(Line{At: at.Round(0), Level: r.Level, Text: r.Message, Fields: fields})
}

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.fields = slices.Clip(h.fields)
	for _, a := range attrs {
		h.fields = flatten(h.fields, h.group, a)
	}
	return h
}

func (h handler) WithGroup(name string) slog.Handler {
	if name != "" {
		h.group += name + "."
	}
	return h
}

// flatten adds an attribute to fields, and those of a group one by one.
func flatten(fields []Field, group string, a slog.Attr) []Field {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		if a.Key != "" {
			group += a.Key + "."
		}
		for _, in := range v.Group() {
			fields = flatten(fields, group, in)
		}
		return fields
	}
	if a.Key == "" && v.Any() == nil {
		return fields
	}
	return append(fields, Field{group + a.Key, v.String()})
}
