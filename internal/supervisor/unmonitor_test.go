package supervisor

import (
	"encoding/json"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func TestStopsTheAppsFromFetchingByThemselves(t *testing.T) {
	t.Parallel()
	monitored := func(o obj, title string, extra obj) obj {
		return with(with(o, obj{"monitored": true, "title": title}), extra)
	}
	for _, dry := range []bool{false, true} {
		for kind, unit := range map[string]struct{ ids, path string }{kindFilm: {"movieIds", "PUT movie/editor"}, kindShow: {"seriesIds", "PUT series/editor"}} {
			one := map[string]func(int, obj) obj{kindFilm: movie, kindShow: series}[kind]
			f := &fakeArr{titles: []obj{
				monitored(one(1, nil), "One", nil), one(2, obj{"title": "Two"}), monitored(one(3, nil), "Three", nil),
				monitored(one(4, nil), "Not tagged", obj{"tags": []int{}}), monitored(one(5, nil), "Other tag", obj{"tags": []int{8}}),
				monitored(one(6, nil), "To keep", nil),
			}}
			radarr, sonarr, on := f, (*fakeArr)(nil), []string{"m1", "m2", "m3", "m4", "m5", "m6"}
			if kind == kindShow {
				radarr, sonarr, on = nil, f, []string{"s1", "s2", "s3", "s4", "s5", "s6"}
			}
			h := newHarness(t, radarr, sonarr, on, func(c *config.Config) { c.DryRun = dry })
			// Its library isn't known, so it isn't moved in this pass.
			if err := h.store.AddKeep(t.Context(), h.key(t.Context(), kind, 6), store.Keep{Kind: kind, ID: 6, At: testNow}); err != nil {
				t.Fatal(err)
			}
			if !dry {
				h.pass(t)
				equal(t, "writes", f.writes, []string{unit.path})
				if got, _ := json.Marshal(f.bodies[0]); string(got) != `{"monitored":false,"`+unit.ids+`":[1,3]}` && string(got) != `{"`+unit.ids+`":[1,3],"monitored":false}` {
					t.Errorf("sent %s", got)
				}
				f.titles[0]["monitored"], f.titles[2]["monitored"] = false, false
			}
			h.pass(t)
			h.pass(t)
			if dry {
				equal(t, "writes", f.writes, nil)
			}
			var said []string
			all, _ := h.Decisions(t.Context(), 99)
			for _, d := range all {
				if d.Action == "unmonitor" && d.Title != "To keep" {
					said = append(said, d.Title)
				}
			}
			equal(t, "said", said, []string{"Three", "One"})
		}
	}
}

func TestTriesAgainWhenAnAppWillNotUnmonitor(t *testing.T) {
	t.Parallel()
	r := &fakeArr{titles: []obj{movie(1, obj{"monitored": true})}, broken: map[string]bool{"PUT movie/editor": true}, single: map[string][]obj{"movie": {release("a", 50)}}}
	h := newHarness(t, r, nil, []string{"m1"}, nil)
	h.pass(t)
	equal(t, "grabs", r.grabs, []string{"a"}) // the rest of the pass goes on
	if all, _ := h.Decisions(t.Context(), 9); len(all) != 1 {
		t.Errorf("said %v", all)
	}
	r.broken = nil
	h.pass(t)
	equal(t, "writes", r.writes, []string{"PUT movie/editor"})
}
