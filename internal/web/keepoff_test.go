package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestKeepIsAToggle(t *testing.T) {
	on := func(change func(*supervisor.Details)) *fakeSource {
		d := supervisor.Details{Kept: true, Streams: true, Frees: true, Size: 20.6e9, TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Film", State: supervisor.Ready}}
		if change != nil {
			change(&d)
		}
		return &fakeSource{err: supervisor.ErrUnknownTitle, kept: &d}
	}
	const pressed, open = `aria-pressed="true" aria-haspopup="dialog" data-opens="keep-off"`, `action="/keep/on"`
	at := func(off supervisor.Off) func(*supervisor.Details) {
		return func(d *supervisor.Details) { d.Off = &off }
	}
	for name, tt := range map[string]struct {
		change    func(*supervisor.Details)
		want, not []string
	}{
		"kept":         {nil, []string{pressed, "Stream Film instead?", "Frees 21 GB", "then deletes your copy"}, []string{open, "Freeing space"}},
		"other client": {func(d *supervisor.Details) { d.Frees = false }, []string{pressed, "stays until you remove it yourself"}, []string{"Frees"}},
		"nothing yet":  {func(d *supervisor.Details) { d.Keeping = true }, []string{pressed, "The stream stays", "Stops its download"}, []string{"deletes the copy"}},
		"saving": {
			func(d *supervisor.Details) {
				d.Keeping, d.Saving = true, &supervisor.Saving{Known: true, Percent: 42}
				d.Kept = false
			},
			[]string{pressed, "Stops saving your copy", "Saving your copy</b><span class=\"sr-only\">: now", `value="42" max="100" aria-label="Saved"`},
			[]string{"Stops its download", `data-opens="swap"`},
		},
		"adding":    {func(d *supervisor.Details) { d.Keeping, d.Saving = true, &supervisor.Saving{Adding: true} }, []string{"Adding it to your library</b><span class=\"sr-only\">: now"}, []string{pressed, open}},
		"not saved": {func(d *supervisor.Details) { d.Keeping, d.Saving = true, &supervisor.Saving{Why: "Not good enough."} }, []string{pressed, "Stops its download", "Not good enough."}, []string{"Saving your copy"}},
		"no room": {func(d *supervisor.Details) {
			d.Kept, d.KeepsIn, d.Saving = false, "Films", &supervisor.Saving{Why: "Too full.", Stopped: true}
		}, []string{`data-opens="keep"`, "Too full."}, []string{"Saving your copy", pressed}},
		"could be saved":   {func(d *supervisor.Details) { d.Kept, d.Saves, d.KeepsIn = false, true, "Films" }, []string{"Saves your copy to Films for good, or downloads a better one. The stream stays"}, []string{"Downloads it"}},
		"in download mode": {func(d *supervisor.Details) { d.Streams = false }, nil, []string{"keep-off"}},
		"not live":         {func(d *supervisor.Details) { d.NotLive = true }, nil, []string{"keep-off"}},
		"finding":          {at(supervisor.Off{Step: supervisor.OffFinding}), []string{open, `data-asks="Keep Film?"`, "Finding a stream</b><span class=\"sr-only\">: now"}, []string{pressed, `data-opens="swap"`}},
		"getting":          {at(supervisor.Off{Step: supervisor.OffStreaming, Known: true, Percent: 35}), []string{open, `value="35" max="100"`, "Finding a stream</b><span class=\"sr-only\">: done"}, []string{pressed}},
		"freeing":          {at(supervisor.Off{Step: supervisor.OffFreeing}), []string{"Freeing space</b><span class=\"sr-only\">: now"}, []string{pressed, open, `data-opens="erase"`}},
		"going back":       {at(supervisor.Off{Undoing: true}), []string{"Keeping it"}, []string{pressed, open, "Freeing space"}},
		"failed":           {at(supervisor.Off{Why: "No good stream."}), []string{pressed, "No good stream."}, []string{open, "Freeing space"}},
	} {
		_, body, _ := send(t, on(tt.change), get("/title/movie/2"))
		for _, s := range tt.want {
			if !strings.Contains(body, s) {
				t.Errorf("%s: no %q in the page", name, s)
			}
		}
		for _, s := range tt.not {
			if strings.Contains(body, s) {
				t.Errorf("%s: %q is in the page", name, s)
			}
		}
	}

	in := url.Values{"kind": {"movie"}, "id": {"2"}, "from": {"title"}}
	for path, want := range map[string][2]string{"/keep/off": {"keep off movie 2", "stream"}, "/keep/on": {"keep movie 2", "kept"}} {
		f := on(nil)
		res, _, woken := send(t, f, form(path, in))
		if to := res.Header().Get("Location"); to != "/title/movie/2?done="+want[1] || woken != 1 || !slices.Equal(f.calls, []string{want[0]}) {
			t.Errorf("%s: went to %q, woken %d, calls %v", path, to, woken, f.calls)
		}
		if doneNotice(want[1]) == "" {
			t.Errorf("%s: says nothing", path)
		}
	}
	for _, why := range []error{supervisor.ErrNoStreams, supervisor.ErrStillComing, supervisor.ErrSpecials, supervisor.ErrTooLate, supervisor.ErrTurning, supervisor.ErrSwapping} {
		if res, _, _ := send(t, &fakeSource{refuse: why}, form("/keep/off", in)); res.Code != http.StatusConflict {
			t.Errorf("%v: status %d", why, res.Code)
		}
	}
	if res, _, _ := send(t, &fakeSource{refuse: errors.New("private")}, form("/keep/off", in)); res.Code != http.StatusBadGateway {
		t.Errorf("status %d", res.Code)
	}
}
