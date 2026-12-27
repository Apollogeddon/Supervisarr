package supervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// fakeScans is a Plex server whose settings can be changed.
type fakeScans struct {
	settings map[string]map[string]any // by path
	changes  []string
	language map[string]string // by path
	deaf     bool              // accepts changes without making them
	broken   bool
}

func newFakeScans() *fakeScans {
	library := func() map[string]any {
		return map[string]any{
			"enableBIFGeneration": true, "enableCreditsMarkerGeneration": true, "enableAdMarkerGeneration": 1,
			"enableVoiceActivityGeneration": false, "enableCinemaTrailers": true,
		}
	}
	show := library()
	show["enableIntroMarkerGeneration"] = true
	return &fakeScans{language: map[string]string{}, settings: map[string]map[string]any{
		"/library/sections/1": library(), "/library/sections/2": show,
		"/library/sections/3": library(), "/library/sections/4": library(), "/library/sections/5": library(),
		"/:": {"GenerateChapterThumbBehavior": "scheduled", "LoudnessAnalysisBehavior": "never", "ButlerTaskDeepMediaAnalysis": true, "GenerateBIFBehavior": "asap", "autoEmptyTrash": true, "allowMediaDeletion": false},
	}}
}

func (f *fakeScans) serve(t *testing.T) string {
	keyed := func(key, title, kind, path string) obj {
		return with(plexLibrary(title, kind, path), obj{"key": key, "agent": "agent" + key, "language": f.language["/library/sections/"+key]})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		at := strings.TrimSuffix(r.URL.Path, "/prefs")
		settings, known := f.settings[at]
		switch {
		case r.URL.Path == "/library/sections":
			_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Directory": []obj{
				keyed("1", "Temp Films", "movie", "/temp/films"), keyed("2", "Temp Shows", "show", "/temp/shows"),
				keyed("3", "Films", "movie", "/films"), keyed("4", "Shows", "show", "/shows"), keyed("5", "Anime", "show", "/anime"),
			}}})
		case !known:
			t.Errorf("unexpected request for %s", r.URL)
		case f.broken:
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodGet:
			list := []obj{}
			for id, v := range settings {
				list = append(list, obj{"id": id, "value": v})
			}
			_ = json.NewEncoder(w).Encode(obj{"MediaContainer": obj{"Setting": list}})
		case r.Method == http.MethodPut:
			f.changes = append(f.changes, r.URL.Path)
			for k, v := range r.URL.Query() {
				if k == "agent" {
					if v[0] != "agent"+strings.TrimPrefix(at, "/library/sections/") {
						t.Errorf("%s was given the agent %s", at, v[0])
					}
					continue
				}
				if k == "language" {
					if !f.deaf {
						f.language[at] = v[0]
					}
					continue
				}
				id := strings.TrimSuffix(strings.TrimPrefix(k, "prefs["), "]")
				if _, ok := settings[id]; !ok {
					t.Errorf("%s has no setting %s", at, id)
				}
				if !f.deaf {
					settings[id] = v[0]
				}
			}
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (f *fakeScans) harness(t *testing.T, change func(*config.Config)) *harness {
	r, s := apps()
	url := f.serve(t)
	return newHarness(t, r, s, []string{"m1"}, func(c *config.Config) {
		named(url)(c)
		if change != nil {
			change(c)
		}
	})
}

func TestStopsScansOfStreams(t *testing.T) {
	t.Parallel()
	f := newFakeScans()
	h := f.harness(t, nil)
	h.pass(t)
	h.pass(t)
	// Once each, and never the libraries that are kept or the server.
	equal(t, "changes", f.changes, []string{"/library/sections/1", "/library/sections/2"})
	for _, at := range []string{"/library/sections/1", "/library/sections/2"} {
		for id, v := range f.settings[at] {
			if id == "enableCinemaTrailers" {
				if v != true {
					t.Errorf("%s changed to %v", id, v)
				}
			} else if v != "0" && v != false {
				t.Errorf("%s of %s is still %v", id, at, v)
			}
		}
	}

	// One that is turned on again is turned off again.
	f.settings["/library/sections/2"]["enableIntroMarkerGeneration"] = true
	h.pass(t)
	if len(f.changes) != 3 {
		t.Errorf("changes %v", f.changes)
	}
}

func TestStopsScansOfTheServerWhenAsked(t *testing.T) {
	t.Parallel()
	f := newFakeScans()
	h := f.harness(t, func(c *config.Config) { c.Plex.TurnOffAnalysis = true })
	h.pass(t)
	h.pass(t)
	equal(t, "changes", f.changes, []string{"/library/sections/1", "/library/sections/2", "/:/prefs"})
	server := f.settings["/:"]
	if server["GenerateChapterThumbBehavior"] != "never" || server["ButlerTaskDeepMediaAnalysis"] != "0" {
		t.Errorf("settings %v", server)
	}
	if server["autoEmptyTrash"] != true || server["allowMediaDeletion"] != false {
		t.Errorf("changed more than was asked for: %v", server)
	}
	if server["GenerateBIFBehavior"] != "asap" {
		t.Error("turned off preview thumbnails for every library")
	}
}

func TestStopsEmptyingTheTrashWhenAsked(t *testing.T) {
	t.Parallel()
	f := newFakeScans()
	h := f.harness(t, func(c *config.Config) { c.Plex.TurnOffAutoTrash = true })
	h.pass(t)
	h.pass(t)
	equal(t, "changes", f.changes, []string{"/library/sections/1", "/library/sections/2", "/:/prefs"})
	server := f.settings["/:"]
	if server["autoEmptyTrash"] != "0" || server["ButlerTaskDeepMediaAnalysis"] != true || server["allowMediaDeletion"] != false {
		t.Errorf("settings %v", server)
	}
}

func TestAllowsDeletingWhenAsked(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*config.Config)
		deaf   bool
		want   any
		tries  int
	}{
		"in stream mode": {want: "1", tries: 1},
		// It matters as much for a client that downloads, and without libraries.
		"in download mode": {change: func(c *config.Config) { c.Watchlist.Mode, c.Libraries = config.Download, config.Libraries{} }, want: "1", tries: 1},
		"in a dry run":     {change: func(c *config.Config) { c.DryRun = true }, want: false},
		// It's tried again, and never recorded as done.
		"when Plex doesn't listen": {deaf: true, want: false, tries: 2},
	} {
		f := newFakeScans()
		for _, path := range []string{"/library/sections/1", "/library/sections/2"} {
			for id := range f.settings[path] {
				f.settings[path][id] = false
			}
		}
		f.deaf = tc.deaf
		h := f.harness(t, func(c *config.Config) {
			c.Plex.AllowDeleting = true
			if tc.change != nil {
				tc.change(c)
			}
		})
		h.pass(t)
		h.pass(t)
		if got := f.settings["/:"]["allowMediaDeletion"]; got != tc.want || len(f.changes) != tc.tries {
			t.Errorf("%s: it's %v after %v", name, got, f.changes)
		}
		if f.settings["/:"]["autoEmptyTrash"] != true {
			t.Errorf("%s: changed more than was asked for", name)
		}
		said, err := h.store.Decisions(t.Context(), 50)
		if err != nil {
			t.Fatal(err)
		}
		if told := slices.ContainsFunc(said, func(d store.Decision) bool { return d.Action == "allow deleting" }); told == tc.deaf {
			t.Errorf("%s: recorded is %v", name, told)
		}
	}
}

func TestWarnsOnceAboutServerSettings(t *testing.T) {
	t.Parallel()
	f := newFakeScans()
	h := f.harness(t, nil)
	var log bytes.Buffer
	h.log = slog.New(slog.NewTextHandler(&log, nil))
	h.pass(t)
	h.pass(t)
	for _, want := range []string{"plex.turn_off_analysis", "plex.turn_off_auto_trash", "plex.allow_deleting"} {
		if n := strings.Count(log.String(), want); n != 1 {
			t.Errorf("mentioned %s %d times", want, n)
		}
	}
}

func TestTurnsOnHardLinks(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*config.Config)
		copies bool
	}{
		"live":      {func(*config.Config) {}, false},
		"dry run":   {func(c *config.Config) { c.DryRun = true }, true},
		"downloads": {func(c *config.Config) { c.Watchlist.Mode = config.Download }, true},
	} {
		t.Run(name, func(t *testing.T) {
			r, s := &fakeArr{copies: true}, &fakeArr{copies: true}
			h := newHarness(t, r, s, []string{"m1"}, tc.change)
			h.pass(t)
			if r.copies != tc.copies || s.copies != tc.copies {
				t.Errorf("copies: Radarr %v, Sonarr %v, want %v", r.copies, s.copies, tc.copies)
			}
		})
	}
}

func TestLeavesScansAlone(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*config.Config){
		"dry run":   func(c *config.Config) { c.DryRun, c.Plex.TurnOffAnalysis, c.Plex.TurnOffAutoTrash = true, true, true },
		"downloads": func(c *config.Config) { c.Watchlist.Mode, c.Plex.TurnOffAnalysis = config.Download, true },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeScans()
			h := f.harness(t, change)
			h.pass(t)
			equal(t, "changes", f.changes, nil)
		})
	}
}

func TestScansThatCannotBeStoppedHoldNothingUp(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]*fakeScans{"ignored": newFakeScans(), "broken": newFakeScans()} {
		t.Run(name, func(t *testing.T) {
			f.deaf, f.broken = name == "ignored", name == "broken"
			h := f.harness(t, nil)
			h.pass(t)
			if len(h.radarr.bodies) == 0 {
				t.Error("nothing was added")
			}
			d, err := h.store.Decisions(context.Background(), 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range d {
				if x.Action == "stop scans" {
					t.Errorf("reported as done: %v", x)
				}
			}
		})
	}
}
