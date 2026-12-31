package supervisor

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

// aLongShow is a show that Sonarr looks after: it has season 1, wants season 2, not 3, and season 4 is on now.
func aLongShow(t *testing.T, more obj, change func(*config.Config)) (*harness, *fakeArr) {
	t.Helper()
	f := &fakeArr{titles: []obj{series(4, with(obj{"tags": []int{}, "monitored": true, "title": "A Show"}, more))}}
	for season := 1; season <= 4; season++ {
		for n := 1; n <= 2; n++ {
			aired := "2020-01-01T00:00:00Z"
			if season == 4 && n == 2 {
				aired = "2027-01-01T00:00:00Z"
			}
			f.episodes = append(f.episodes, obj{"id": 10*season + n, "seasonNumber": season, "episodeNumber": n, "airDateUtc": aired, "hasFile": season == 1, "monitored": season != 3})
		}
	}
	f.episodes = append(f.episodes, obj{"id": 1, "seasonNumber": 0, "episodeNumber": 1, "airDateUtc": "2020-01-01T00:00:00Z"})
	return newHarness(t, nil, f, nil, change), f
}

// monitored is which episodes were turned on and off, and what the show and its searches were told.
func (f *fakeArr) monitored() string {
	var out []string
	for i, w := range f.writes {
		b := f.bodies[i]
		switch w {
		case "PUT episode/monitor":
			out = append(out, fmt.Sprintf("%v %v", b["monitored"], b["episodeIds"]))
		case "PUT series/4":
			out = append(out, fmt.Sprintf("show %v new %v", b["monitored"], b["monitorNewItems"]))
		case "POST command":
			out = append(out, fmt.Sprintf("%v %v", b["name"], b["seasonNumber"]))
		default:
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

func TestSaysWhichSeasonsAreWanted(t *testing.T) {
	t.Parallel()
	h, _ := aLongShow(t, nil, nil)
	d, err := h.Kept(t.Context(), kindShow, 4)
	want := Wants{[]SeasonWanted{{1, 2, 2, true}, {2, 2, 0, true}, {3, 2, 0, false}, {4, 1, 0, true}}, true}
	if err != nil || !reflect.DeepEqual(*d.Wants, want) {
		t.Errorf("got %+v, %v", d.Wants, err)
	}
	// Nothing counts while the show itself is off.
	h, _ = aLongShow(t, obj{"monitored": false}, nil)
	if d, err = h.Kept(t.Context(), kindShow, 4); err != nil || d.Wants.New || slices.ContainsFunc(d.Wants.Seasons, func(s SeasonWanted) bool { return s.On }) {
		t.Errorf("a show that is off: %+v, %v", d.Wants, err)
	}
	// With nothing to come, it's what goes for later seasons.
	for items, on := range map[string]bool{"": true, "all": true, "none": false} {
		h, f := aLongShow(t, obj{"monitorNewItems": items}, nil)
		f.episodes = f.episodes[:4]
		if d, err = h.Kept(t.Context(), kindShow, 4); err != nil || d.Wants.New != on {
			t.Errorf("%q: %+v, %v", items, d.Wants, err)
		}
	}
}

func TestChoosesSeasons(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		show    obj
		change  func(f *fakeArr)
		seasons []int
		fresh   bool
		want    string
	}{
		"as it was":         {seasons: []int{1, 2, 4}, fresh: true, want: "false [31 32 1]; show true new all; true [11 12 21 22 41 42]"},
		"one more":          {seasons: []int{1, 2, 3, 4}, fresh: true, want: "find 3; false [1]; show true new all; true [11 12 21 22 31 32 41 42]"},
		"one less":          {seasons: []int{1, 4}, fresh: true, want: "false [21 22 31 32 1]; show true new all; true [11 12 41 42]"},
		"nothing new":       {seasons: []int{1, 2, 4}, want: "false [31 32 42 1]; show true new none; true [11 12 21 22 41]"},
		"only new":          {fresh: true, want: "false [11 12 21 22 31 32 41 1]; show true new all; true [42]"},
		"nothing":           {want: "false [11 12 21 22 31 32 41 42 1]; show false new none"},
		"a show that's off": {show: obj{"monitored": false}, seasons: []int{2}, want: "find 2; false [11 12 31 32 41 42 1]; show true new none; true [21 22]"},
		// Some of a season is left as it is.
		"part of a season": {change: func(f *fakeArr) { f.episodes[2]["monitored"] = false }, seasons: []int{1, 2, 4}, fresh: true, want: "false [21 31 32 1]; show true new all; true [11 12 22 41 42]"},
		"what is there":    {change: func(f *fakeArr) { f.episodes[0]["monitored"], f.episodes[1]["monitored"] = false, false }, seasons: []int{1, 2, 4}, fresh: true, want: "false [31 32 1]; show true new all; true [11 12 21 22 41 42]"},
	} {
		h, f := aLongShow(t, c.show, nil)
		if c.change != nil {
			c.change(f)
		}
		if err := h.SetWants(t.Context(), 4, c.seasons, c.fresh); err != nil || h.noted(t)+f.monitored() != c.want {
			t.Errorf("%s: %v\n got %s\nwant %s", name, err, h.noted(t)+f.monitored(), c.want)
		}
	}
}

// An episode too many would be a download that nobody asked for.
func TestStopsAShowThatSonarrMonitorsTooMuchOf(t *testing.T) {
	t.Parallel()
	h, f := aLongShow(t, nil, nil)
	f.stubborn = true
	err := h.SetWants(t.Context(), 4, []int{1, 4}, true)
	if err == nil || !strings.Contains(err.Error(), "stayed monitored") {
		t.Errorf("says %v", err)
	}
	last := len(f.writes) - 1
	if f.writes[last] != "PUT series/editor" || f.bodies[last]["monitored"] != false {
		t.Errorf("left it at %s %v", f.writes[last], f.bodies[last])
	}
	if slices.Contains(f.writes, "POST command") {
		t.Error("searched all the same")
	}
}

func TestChoosesNoSeasonsWhereItCant(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		show   obj
		change func(*config.Config)
		id     int
		pick   int
		broken string
		want   error
	}{
		"one that supervisarr manages": {show: obj{"tags": []int{7}}, id: 4, pick: 1, want: ErrUnknownTitle},
		"no such show":                 {id: 5, pick: 1, want: ErrUnknownTitle},
		"no such season":               {id: 4, pick: 9, want: ErrNoSeason},
		"specials":                     {id: 4, pick: 0, want: ErrNoSeason},
		"one that isn't live":          {change: func(c *config.Config) { c.Watchlist.Only = config.Values{"Another"} }, id: 4, pick: 1, want: ErrNotLive},
		"a dry run":                    {change: func(c *config.Config) { c.DryRun = true }, id: 4, pick: 1},
		"Sonarr down":                  {id: 4, pick: 1, broken: "GET episode", want: errAny},
		"Sonarr says no":               {id: 4, pick: 1, broken: "PUT series/4", want: errAny},
	} {
		h, f := aLongShow(t, c.show, c.change)
		f.broken = map[string]bool{c.broken: true}
		err := h.SetWants(t.Context(), c.id, []int{c.pick}, false)
		if (err != nil) != (c.want != nil) || c.want != nil && !errors.Is(c.want, errAny) && !errors.Is(err, c.want) || len(f.writes) > 0 {
			t.Errorf("%s: %v, wrote %q", name, err, f.writes)
		}
	}
	h := newHarness(t, &fakeArr{}, nil, nil, nil)
	if err := h.SetWants(t.Context(), 4, nil, true); !errors.Is(err, ErrUnknownTitle) {
		t.Errorf("without Sonarr: %v", err)
	}
}

var errAny = errors.New("any")
