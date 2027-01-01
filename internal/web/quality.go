package web

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// qualityPage shows the rules that copies are chosen by. They are set in the configuration file.
type qualityPage struct {
	Status   string // a preview or a dry run, or "" when the apps have the rules
	Notice   string // what ends that
	Apps     []appState
	Scores   []scoreGroup
	Profiles []profileCard
	Facts    []factCard
}

type appState struct {
	Name, Mark, Says string
	Changes          []ruleChange
}

type ruleChange struct{ Part, What, From, To string }

type scoreGroup struct {
	Name, Icon string
	Wide       bool
	Formats    []scored
}

type scored struct{ Name, Points string }

type profileCard struct {
	Name, App string
	Tiers     []ranking // the best first
}

// ranking is the copies that are as good as each other, so that the score decides.
type ranking struct {
	Name   string
	Copies []tier
}

// tier is a quality, and the largest file taken of it.
type tier struct{ Name, Size string }

type factCard struct {
	Name, Icon string
	Facts      []fact
}

type fact struct{ Name, Value string }

func (h *handler) quality(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	rules := h.source.QualityRules(ctx)
	for _, a := range rules.Apps {
		if a.Err != nil {
			h.log.Error("could not compare the quality rules", "app", a.Name, "err", a.Err)
		}
	}
	h.render(w, http.StatusOK, "quality", newQualityPage(rules))
}

func newQualityPage(q supervisor.QualityRules) qualityPage {
	var p qualityPage
	switch {
	case q.Manage != config.ManageOn:
		p.Status, p.Notice = "This is a preview.", "Radarr and Sonarr keep their own rules until you set `quality.manage: on`."
	case q.DryRun:
		p.Status, p.Notice = "This is a dry run.", "Radarr and Sonarr keep their own rules until you set `dry_run: false`."
	}
	for _, a := range q.Apps {
		p.Apps = append(p.Apps, stateOf(a))
	}
	p.Scores = scoreGroups(q.Quality)
	p.Profiles = append(profileCards("Radarr", q.Radarr), profileCards("Sonarr", q.Sonarr)...)
	p.Facts = facts(q)
	return p
}

// stateOf says how an app compares with the configuration.
func stateOf(a supervisor.AppRules) appState {
	one := appState{Name: a.Name, Mark: "circle-check", Says: "Up to date"}
	for _, d := range a.Differences {
		one.Changes = append(one.Changes, ruleChange{d.Part, d.What, d.From, d.To})
	}
	switch n := len(a.Differences); {
	case a.Err != nil:
		one.Mark, one.Says = "triangle-alert", "Can't be compared"
	case n > 0:
		one.Mark, one.Says = "info", plural(n, "difference")
	}
	return one
}

// scoreGroups splits the formats into what helps, what hurts, and what is never taken.
func scoreGroups(q config.Quality) (out []scoreGroup) {
	good, bad := scoreGroup{Name: "Preferred", Icon: "star", Wide: true}, scoreGroup{Name: "Avoided", Icon: "thumbs-down"}
	never := scoreGroup{Name: "Never taken", Icon: "x"}
	formats := slices.Clone(q.Formats)
	slices.SortStableFunc(formats, func(a, b config.Format) int { return cmp.Compare(b.Score, a.Score) })
	refused := func(score int) bool { return q.Least != nil && score < *q.Least }
	for _, f := range formats {
		one := scored{f.Name, points(f.Score)}
		switch {
		case refused(f.Score):
			never.Formats = append(never.Formats, scored{Name: f.Name})
		case f.Score > 0:
			good.Formats = append(good.Formats, one)
		case f.Score < 0:
			bad.Formats = append(bad.Formats, one)
		}
	}
	for _, g := range []scoreGroup{good, bad, never} {
		if len(g.Formats) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// points writes a score, with its sign and a comma for thousands.
func points(n int) string {
	sign := "+"
	switch {
	case n < 0:
		sign, n = "\u2212", -n
	case n == 0:
		sign = ""
	}
	digits := strconv.Itoa(n)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return sign + digits
}

func profileCards(app string, q config.AppQuality) (out []profileCard) {
	for _, p := range q.Profiles {
		card := profileCard{Name: p.Name, App: app}
		var ranked [][]string
		for _, one := range slices.Backward(p.Better) {
			ranked = append(ranked, []string{one})
		}
		if len(p.Equal) > 0 {
			ranked = append(ranked, p.Equal)
		}
		for i, qualities := range ranked {
			name := ordinal(i+1) + " choice"
			if len(ranked) == 1 {
				name = "Any of"
			}
			card.Tiers = append(card.Tiers, ranking{name, tiers(qualities, q.Sizes)})
		}
		if len(p.Leave) > 0 {
			card.Tiers = append(card.Tiers, ranking{"Kept if you have it", tiers(p.Leave, nil)})
		}
		out = append(out, card)
	}
	return out
}

// tiers names the qualities, each once with the highest limit of those that go by its name. Without a
// limit there is nothing to say about size.
func tiers(qualities []string, sizes map[string]config.Size) (out []tier) {
	most := map[string]float64{}
	for _, one := range qualities {
		name, limit := sentence(qualityName(one)), math.Inf(1)
		for of, size := range sizes {
			if strings.EqualFold(of, one) && size.Max > 0 {
				limit = float64(size.Max)
			}
		}
		if _, ok := most[name]; !ok {
			out = append(out, tier{Name: name})
		}
		most[name] = max(most[name], limit)
	}
	for i := range out {
		if limit := most[out[i].Name]; !math.IsInf(limit, 1) {
			out[i].Size = "up to " + sizeOf(int64(limit*60)<<20) + " an hour"
		}
	}
	return out
}

func facts(q supervisor.QualityRules) (out []factCard) {
	before, after := factCard{Name: "Before it's taken", Icon: "clock"}, factCard{Name: "After it's taken", Icon: "circle-check"}
	pick := func(on *bool, name, yes, no string) {
		if on != nil {
			after.Facts = append(after.Facts, fact{name, map[bool]string{true: yes, false: no}[*on]})
		}
	}
	if q.Wait != nil {
		before.Facts = append(before.Facts, fact{"New releases wait", waits(*q.Wait)})
	}
	if q.StreamWait != nil {
		before.Facts = append(before.Facts, fact{"New streams wait", waits(*q.StreamWait)})
	}
	if q.StopAt != nil {
		before.Facts = append(before.Facts, fact{"Good enough from", points(*q.StopAt)})
	}
	if q.Least != nil {
		before.Facts = append(before.Facts, fact{"Lowest score taken", points(*q.Least)})
	}
	pick(q.Upgrades, "Better copies", "Swapped in by themselves", "Only when you swap")
	pick(q.StayDeleted, "What you delete", "Stays deleted", "Is fetched again")
	pick(q.ScoreRepacks, "Repacks", "Judged by score", "Always taken")
	if q.Manage == config.ManageOn && !q.DryRun {
		after.Facts = append(after.Facts, fact{"Changes in the apps", "Put back each hour"})
	}
	for _, c := range []factCard{before, after} {
		if len(c.Facts) > 0 {
			out = append(out, c)
		}
	}
	return out
}

func ordinal(n int) string {
	switch {
	case n%100/10 == 1:
	case n%10 == 1:
		return fmt.Sprint(n, "st")
	case n%10 == 2:
		return fmt.Sprint(n, "nd")
	case n%10 == 3:
		return fmt.Sprint(n, "rd")
	}
	return fmt.Sprint(n, "th")
}

func waits(d time.Duration) string {
	switch {
	case d == 0:
		return "Not at all"
	case d%time.Hour == 0:
		return plural(int(d.Hours()), "hour")
	}
	return fmt.Sprintf("%d minutes", int(d.Minutes()))
}
