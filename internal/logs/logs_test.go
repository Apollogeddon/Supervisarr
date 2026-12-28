package logs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func open(t *testing.T, dir string, secrets ...string) (*Log, *slog.Logger) {
	t.Helper()
	l, err := Open(dir, secrets...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, slog.New(l.Handler())
}

func texts(l *Log) string {
	var out []string
	for _, line := range l.Lines() {
		s := line.Text
		for _, f := range line.Fields {
			s += " " + f.Name + "=" + f.Value
		}
		out = append(out, s)
	}
	return strings.Join(out, "|")
}

func TestKeepsLinesOverARestart(t *testing.T) {
	dir := t.TempDir()
	l, log := open(t, dir)
	log.Debug("not kept")
	log.Info("first", "n", 1)
	log.With("a", 1).WithGroup("g").With("b", 2).Error("second", "err", errors.New("bad"), slog.Group("h", "c", 3))
	log.InfoContext(Decided(t.Context()), "grab", "title", "in the database")
	const want = "second a=1 g.b=2 g.err=bad g.h.c=3|first n=1"
	if got := texts(l); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	before := l.Lines()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	log.Info("after closing") // must not fail

	// A line that was cut off, and one that isn't from here.
	f, err := os.OpenFile(filepath.Join(dir, fileName), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{\"at\":\"2026-\n{}\n")
	_ = f.Close()
	l, _ = open(t, dir)
	if got := texts(l); got != want {
		t.Errorf("after a restart: got %s, want %s", got, want)
	}
	if after := l.Lines(); !after[0].At.Equal(before[0].At) || after[0].Level != slog.LevelError {
		t.Errorf("got %+v, want %+v", after[0], before[0])
	}
}

func TestTheSameLineCounts(t *testing.T) {
	l, _ := open(t, t.TempDir())
	noon := time.Date(2026, 6, 2, 12, 0, 0, 0, time.Local)
	say := func(text string, at time.Time) {
		r := slog.NewRecord(at, slog.LevelWarn, text, 0)
		if err := l.Handler().Handle(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	say("a", noon.Add(-24*time.Hour))
	say("a", noon)
	say("b", noon.Add(time.Minute))
	say("a", noon.Add(time.Hour))
	got := l.Lines()
	if len(got) != 3 || got[0].Text != "a" || got[0].Times != 2 || !got[0].First.Equal(noon) || got[1].Text != "b" || got[2].Times != 1 {
		t.Errorf("got %+v", got)
	}
}

func TestStaysSmall(t *testing.T) {
	dir := t.TempDir()
	l, log := open(t, dir)
	for i := range maxLines + 500 {
		log.Info(fmt.Sprint(i), "err", strings.Repeat("é", maxLine), "more", "x")
	}
	lines := l.Lines()
	if len(lines) != maxLines || lines[0].Text != fmt.Sprint(maxLines+499) {
		t.Errorf("%d lines, the latest %s", len(lines), lines[0].Text)
	}
	if f := lines[0].Fields; len(f) != 1 || len(f[0].Value) > maxLine || strings.ContainsRune(f[0].Value, '\uFFFD') || !strings.HasSuffix(f[0].Value, "…") {
		t.Errorf("a long line has %d fields, of %d bytes", len(f), len(f[0].Value))
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("files %v, error %v", files, err)
	}
	for _, f := range files {
		// Windows has no such permissions, and always says 0666.
		if info, err := f.Info(); err != nil || info.Size() > maxFile || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %d bytes, %v, error %v", f.Name(), info.Size(), info.Mode(), err)
		}
	}
	_ = l.Close()
	if l, _ := open(t, dir); len(l.Lines()) < 200 || l.Lines()[0].Text != lines[0].Text {
		t.Errorf("%d lines after a restart", len(l.Lines()))
	}
}

// A file that can't be moved out of the way must not grow for ever.
func TestStaysSmallWithoutTheOtherFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, fileName+".1", "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	l := &Log{secrets: replacer(nil), path: filepath.Join(dir, fileName)}
	if err := l.open(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	for range 300 {
		if err := l.keep(Line{At: time.Now(), Text: strings.Repeat("a ", maxLine)}); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(l.path); err != nil || info.Size() > maxFile || info.Size() == 0 {
		t.Errorf("%v, error %v", info, err)
	}
}

func TestWorksWithoutADisk(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "missing"))
	if err == nil {
		t.Error("no error")
	}
	slog.New(l.Handler()).Info("still here")
	if got := texts(l); got != "still here" {
		t.Errorf("got %s", got)
	}
}

func TestKeepsNoSecrets(t *testing.T) {
	dir := t.TempDir()
	l, log := open(t, dir, "my-plex-token", "correct horse")
	log.With("api_key", "short").Error("failed with my-plex-token", "err", fmt.Errorf("wrapped: %w", errors.New(`Get "https://a.example/x?passkey=abc": correct horse`)),
		"release", "Pell\u202egpj.\x1b[31m2021")
	_ = l.Close()
	b, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, all := range []string{texts(l), string(b)} {
		for _, bad := range []string{"my-plex-token", "correct horse", "abc", "short", "\u202e", "\x1b", `\u001b`} {
			if strings.Contains(all, bad) {
				t.Errorf("%q is in %s", bad, all)
			}
		}
	}
	if !strings.Contains(texts(l), "a.example") {
		t.Errorf("the server is gone too: %s", texts(l))
	}
}
