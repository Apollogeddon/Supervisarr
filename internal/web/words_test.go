package web

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// letters makes the seasons of a show from the state of each episode.
func letters(seasons ...string) (out []supervisor.Season) {
	states := map[rune]supervisor.State{
		'r': supervisor.Ready, 'c': supervisor.Coming, 'l': supervisor.Looking, 'd': supervisor.Deleted, 'w': supervisor.Later, 'p': supervisor.Past, 'u': supervisor.Unaired,
	}
	for i, s := range seasons {
		var in []supervisor.State
		for _, c := range s {
			in = append(in, states[c])
		}
		out = append(out, supervisor.Season{Number: i + 1, Episodes: episodes(in...)})
	}
	return out
}

func TestWhereAShowIsUpTo(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC) // a Monday
	seen := func(season, episode int) *store.Place {
		return &store.Place{Season: season, Episode: episode, Seen: true}
	}
	half := arr.Download{Size: 100, Left: 38}
	timed := half
	timed.TimeLeft = arr.Span(5 * time.Minute)
	friday := &supervisor.Upcoming{At: now.AddDate(0, 0, 4), Season: 3, Episode: 1}
	for name, tt := range map[string]struct {
		t           supervisor.TitleStatus
		where, lead string // and its journey
	}{
		"next is ready": {
			supervisor.TitleStatus{CanStart: true, State: supervisor.Coming, Watched: seen(2, 1), Seasons: letters("pp", "prcc"), Download: timed},
			"Season 2, episode 2 is next", "Watchlist done, On its way now (about 5 minutes), Ready done (1 of 6), [Up to S2 E2 now]",
		},
		"nothing watched": {
			supervisor.TitleStatus{CanStart: true, State: supervisor.Ready, Seasons: letters("rr")},
			"Season 1, episode 1 is ready", "Watchlist done, Found done, [Ready done (2 of 2)], Not started todo",
		},
		"an earlier season is there too": {
			supervisor.TitleStatus{CanStart: true, State: supervisor.Ready, From: store.Place{Season: 2, Episode: 1}, Seasons: letters("rr", "rw")},
			"Season 2, episode 1 is ready", "Watchlist done, Found done, Ready done (3 of 4), [Up to S2 E1 now]",
		},
		"how far isn't followed": {
			supervisor.TitleStatus{State: supervisor.Ready, Seasons: letters("rrr")},
			"Three episodes ready", "Watchlist done, Found done, [Ready done (3 of 3)]",
		},
		"next is on its way": {
			supervisor.TitleStatus{CanStart: true, State: supervisor.Coming, Watched: seen(1, 1), Seasons: letters("pcc"), Download: half},
			"Two episodes, 62% downloaded", "Watchlist done, On its way now (62%), Ready todo, [Up to S1 E2 now]",
		},
		"next is missing, a later one is ready": {
			supervisor.TitleStatus{CanStart: true, State: supervisor.Looking, Reason: "no usable release among 0 found", Watched: seen(1, 1), Seasons: letters("plr")},
			"Season 1, episode 3 is ready. Can't find season 1, episode 2 yet",
			"Watchlist done, Finding a copy now (1 episode), Ready done (1 of 3), [Up to S1 E2 now]",
		},
		"all watched": {
			supervisor.TitleStatus{CanStart: true, State: supervisor.Ready, Watched: seen(1, 2), Seasons: letters("rr"), Upcoming: friday},
			"Nothing new since the last one you watched", "Watchlist done, Found done, Ready done (2 of 2), [Up to date done (Friday)]",
		},
		"all deleted": {
			supervisor.TitleStatus{CanStart: true, State: supervisor.Deleted, Seasons: letters("dd")},
			"You deleted what there was", "Watchlist done, Found done, [Deleted now], Not started todo",
		},
		"not out": {
			supervisor.TitleStatus{CanStart: true, State: supervisor.Unaired, Seasons: letters("uu"), Upcoming: friday},
			"Out on Friday", "Watchlist done, [Not out yet now (Friday)], Ready todo, Not started todo",
		},
	} {
		tt.t.Kind = "series"
		if got := told(journey(supervisor.Details{TitleStatus: tt.t}, now)); got != tt.lead {
			t.Errorf("%s: its page says %q", name, got)
		}
		if got := where(tt.t, "", now); got != tt.where {
			t.Errorf("%s: the list says %q", name, got)
		}
	}
}

// told is a journey in words, with where the title is in brackets.
func told(steps []step) string {
	var out []string
	for _, s := range steps {
		one := s.Name + " " + s.Mark
		if s.Says != "" {
			one += " (" + s.Says + ")"
		}
		if s.Current {
			one = "[" + one + "]"
		}
		out = append(out, one)
	}
	return strings.Join(out, ", ")
}

func TestJourneyOfAFilm(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for want, change := range map[string]func(*supervisor.Details){
		"Watchlist done, Found done, [Ready done]":                            func(d *supervisor.Details) { d.State = supervisor.Ready },
		"Watchlist done, [Finding a copy now (again in 3 hours)], Ready todo": func(d *supervisor.Details) { d.State, d.Next = supervisor.Looking, now.Add(3*time.Hour) },
		"Watchlist done, [No indexer works warn], Ready todo":                 func(d *supervisor.Details) { d.State, d.NoIndexer = supervisor.Looking, true },
		"Watchlist done, [Not out yet now], Ready todo":                       func(d *supervisor.Details) { d.State = supervisor.Unaired },
		"Watchlist done, Found done, [Deleted now]":                           func(d *supervisor.Details) { d.State = supervisor.Deleted },
		"[Added done], Not looking todo, Ready todo":                          func(d *supervisor.Details) { d.State, d.Kept, d.Idle = supervisor.Looking, true, true },
		"Added done, [Needs fixing warn], Ready done": func(d *supervisor.Details) {
			d.State, d.Kept, d.Waiting = supervisor.Ready, true, []supervisor.Waiting{{Refused: true}}
		},
		"Watchlist done, [On its way now], Ready todo": func(d *supervisor.Details) { d.State, d.Kept, d.Follow = supervisor.Coming, true, &store.Follow{} },
	} {
		d := supervisor.Details{TitleStatus: supervisor.TitleStatus{Kind: "movie"}}
		change(&d)
		if got := told(journey(d, now)); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestWhereAFilmIs(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	of := func(d arr.Download) supervisor.TitleStatus {
		return supervisor.TitleStatus{Kind: "movie", State: supervisor.Coming, Download: d}
	}
	for want, film := range map[string]supervisor.TitleStatus{
		"On its way":                      of(arr.Download{}),
		"Downloading, 62%":                of(arr.Download{Size: 100, Left: 38}),
		"On its way, about 2 hours":       of(arr.Download{Size: 100, Left: 38, TimeLeft: arr.Span(2 * time.Hour)}),
		"On its way, less than a minute":  of(arr.Download{Size: 100, Left: 38, TimeLeft: arr.Span(2 * time.Second)}),
		"Nearly there":                    of(arr.Download{Size: 100}),
		"Out on 20 June":                  {State: supervisor.Unaired, Upcoming: &supervisor.Upcoming{At: now.AddDate(0, 0, 19)}},
		"Out tomorrow":                    {State: supervisor.Unaired, Upcoming: &supervisor.Upcoming{At: now.AddDate(0, 0, 1)}},
		"Not out yet":                     {State: supervisor.Unaired},
		"Looking for it":                  {State: supervisor.Looking},
		"Looking for it again in 3 hours": {State: supervisor.Looking, Next: now.Add(3 * time.Hour)},
		"Can't find it yet":               {State: supervisor.Looking, Reason: "x"},
	} {
		if got := where(film, "", now); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestProblems(t *testing.T) {
	for _, tt := range [][3]string{
		{"no usable release among 0 found", "", "No one is sharing it yet."},
		{"no usable release among 14 found", "Not enough seeders: 1. Minimum seeders: 5", "No one is sharing a good copy yet."},
		{"no usable release among 14 found", "Bluray-2160p is not wanted in profile", "No good copy has turned up yet."},
		{"2 of the 3 releases found could not be grabbed, or had the wrong files", "", "There are copies, but none that could be used."},
		{"no usable pack has it, and single episodes are only taken while a season airs", "", "No copy of the whole season has turned up yet."},
	} {
		if got := problem(supervisor.TitleStatus{Kind: "movie", Reason: tt[0], TurnedDown: tt[1]}); got != tt[2] {
			t.Errorf("%s, %s: %q", tt[0], tt[1], got)
		}
	}
}

func TestEvents(t *testing.T) {
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	grab := func(why string) store.Decision {
		return store.Decision{At: now, Action: "grab", Kind: "series", Title: "Fog", Reason: why}
	}
	wait := func(title string, ago time.Duration) store.Decision {
		return store.Decision{At: now.Add(-ago), Action: "wait", Kind: "series", Title: title, Reason: "nothing usable"}
	}
	for want, in := range map[string][]store.Decision{
		"Started getting season 2, episodes 7 and 8 of Fog":       {grab("best pack with enough seeders, for 2 of its 2 episodes: Fog.S02E07-E08.1080p.WEB-GRP (54 seeders)")},
		"Started getting season 2, episode 7 of Fog":              {grab("best release with enough seeders: Fog.S02E07.1080p.WEB-GRP (54 seeders)")},
		"Started getting season 2 of Fog":                         {grab("best release with enough seeders: Fog S02 1080p (54 seeders)")},
		"Started getting two episodes from season 2 of Fog":       {grab("best pack with enough seeders, for 2 of its 10 episodes: Fog.S02.1080p (54 seeders)")},
		"Started getting Fog":                                     {grab("best pack with enough seeders: Fog.S01-S03.1080p (54 seeders)")},
		"Started getting season 1, episodes 1, 2 and 4 of Fog":    {grab("x: Fog.S01E04.WEB (5 seeders)"), grab("x: Fog.S01E01E02.WEB (5 seeders)")},
		"Couldn't find season 1, episodes 4 to 6 of Fog yet":      {wait("Fog S01E06", 0), wait("Fog S01E05", time.Minute), wait("Fog S01E04", time.Hour), wait("Fog S01E04", 7*time.Hour)},
		"Would let go of Rain, as it left your watchlist":         {{At: now, DryRun: true, Action: "remove movie", Kind: "movie", Title: "Rain", Reason: "x"}},
		"Stopped Radarr fetching Rain by itself":                  {{At: now, Action: "unmonitor", Kind: "movie", Title: "Rain", Reason: "x"}},
		"Would stop Sonarr fetching Fog by itself":                {{At: now, DryRun: true, Action: "unmonitor", Kind: "series", Title: "Fog", Reason: "x"}},
		"Couldn't find A Film S01E02 yet":                         {{At: now, Action: "wait", Kind: "movie", Title: "A Film S01E02"}},
		"Started getting season 1, episode 2 and season 2 of Fog": {grab("x: Fog.S01E02.WEB (5 seeders)"), grab("x: Fog.S02.WEB (5 seeders)")},
		"Started getting episodes from season 2 of Fog":           {grab("x, for 2 of its 10 episodes: Fog.S02.A (5 seeders)"), grab("x, for 1 of its 10 episodes: Fog.S02.B (5 seeders)")},
	} {
		got := newEvents(in, now)
		if len(got) != 1 || len(got[0].List) != 1 || got[0].List[0].What() != want {
			t.Errorf("%+v, want %q", got, want)
			continue
		}
		// Nothing that was recorded is lost.
		n := 0
		for _, d := range in {
			if d.Reason != "" {
				n++
			}
		}
		if len(got[0].List[0].Why) != n {
			t.Errorf("%s: %d reasons of %d", want, len(got[0].List[0].Why), n)
		}
	}
	// What was started after a copy was dropped is another try, above it.
	at := func(ago time.Duration, action, title, why string) store.Decision {
		return store.Decision{At: now.Add(-ago), Action: action, Kind: "series", Title: title, Reason: why}
	}
	history := []store.Decision{
		at(1*time.Minute, "grab", "Fog", "x: Fog.S01E03.C (5 seeders)"),
		at(2*time.Minute, "grab", "Fog", "x: Fog.S01E01.C (5 seeders)"),
		at(3*time.Minute, "swap", "Fog S01E01", "x"),
		at(4*time.Minute, "grab", "Fog", "x: Fog.S01E01.B (5 seeders)"),
		at(5*time.Minute, "grab", "Rain", "x: Rain.S01E02.A (5 seeders)"),
		at(6*time.Minute, "turn down", "Fog S01E01", "x"),
		at(7*time.Minute, "grab", "Fog", "x: Fog.S01E02.A (5 seeders)"),
		at(8*time.Minute, "grab", "Rain", "x: Rain.S01E01.A (5 seeders)"),
		at(9*time.Minute, "grab", "Fog", "x: Fog.S01E01.A (5 seeders)"),
	}
	read := func(in []store.Decision) (said, keys []string) {
		for _, e := range newEvents(in, now)[0].List {
			said, keys = append(said, e.What()), append(keys, e.Key)
		}
		return said, keys
	}
	said, keys := read(history)
	want := []string{
		"Started getting season 1, episodes 1 and 3 of Fog",
		"Dropped a copy of season 1, episode 1 of Fog, to find another",
		"Started getting season 1, episode 1 of Fog",
		"Started getting season 1, episodes 1 and 2 of Rain",
		"Turned down a copy of season 1, episode 1 of Fog, to find another",
		"Started getting season 1, episodes 1 and 2 of Fog",
	}
	if !slices.Equal(said, want) {
		t.Errorf("got %q, want %q", said, want)
	}
	if n := len(slices.Compact(slices.Sorted(slices.Values(keys)))); n != len(want) {
		t.Errorf("%d keys for %d events: %q", n, len(want), keys)
	}
	if _, before := read(history[3:]); !slices.Equal(before, keys[2:]) {
		t.Errorf("the keys %q became %q once there was more", before, keys[2:])
	}
	days := newEvents([]store.Decision{wait("Fog S01E01", 0), wait("Fog S01E01", 20*time.Hour), wait("Fog S01E01", 5*24*time.Hour), wait("Fog S01E01", 400*24*time.Hour)}, now)
	var names []string
	for _, d := range days {
		names = append(names, d.Day)
	}
	if got := strings.Join(names, ", "); got != "Today, Yesterday, Thursday 28 May, 28 April 2025" {
		t.Errorf("days: %s", got)
	}
}
