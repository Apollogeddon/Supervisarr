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
	Changes  string // what the list of them is called
	Scores   []scoreGroup
	Enough   string // the score to stop at, or ""
	Profiles []profileCard
	Facts    []fact
}

type appState struct {
	Name, Mark, Says string
	Changes          []ruleChange
}

type ruleChange struct{ Part, What, From, To string }

type scoreGroup struct {
	Name, About, Tone string
	Formats           []scored
}

type scored struct {
	Name, Points string
	Share        int // of the largest score that counts, in per cent
}

type profileCard struct {
	Name, App string
	Tiers     [][]tier // the best first
	Leave     []string
}

// tier is a quality, and the largest file taken of it.
type tier struct{ Name, Size string }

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
	p := qualityPage{Changes: "Being changed"}
	switch {
	case q.Manage != config.ManageOn:
		p.Status, p.Notice = "This is a preview.", "Radarr and Sonarr keep their own rules until you set `quality.manage: on`."
	case q.DryRun:
		p.Status, p.Notice = "This is a dry run.", "Radarr and Sonarr keep their own rules until you set `dry_run: false`."
	}
	if p.Status != "" {
		p.Changes = "What would change"
	}
	for _, a := range q.Apps {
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
		p.Apps = append(p.Apps, one)
	}
	p.Scores = scoreGroups(q.Quality)
	if q.StopAt != nil {
		p.Enough = points(*q.StopAt)
	}
	p.Profiles = append(profileCards("Radarr", q.Radarr), profileCards("Sonarr", q.Sonarr)...)
	p.Facts = facts(q.Quality)
	return p
}

// scoreGroups splits the formats into what helps, what hurts, and what is never taken.
func scoreGroups(q config.Quality) (out []scoreGroup) {
	good, bad := scoreGroup{Name: "Preferred", Tone: "ok"}, scoreGroup{Name: "Avoided", Tone: "warn"}
	never := scoreGroup{Name: "Never taken", Tone: "bad"}
	formats := slices.Clone(q.Formats)
	slices.SortStableFunc(formats, func(a, b config.Format) int { return cmp.Compare(b.Score, a.Score) })
	refused := func(score int) bool { return q.Least != nil && score < *q.Least }
	most := 1
	for _, f := range formats {
		if !refused(f.Score) {
			most = max(most, f.Score, -f.Score)
		}
	}
	for _, f := range formats {
		one := scored{f.Name, points(f.Score), max(2, 100*max(f.Score, -f.Score)/most)}
		switch {
		case refused(f.Score):
			never.Formats = append(never.Formats, one)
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
		names := func(qualities []string) (out []string) {
			for _, one := range qualities {
				if name := sentence(qualityName(one)); !slices.Contains(out, name) {
					out = append(out, name)
				}
			}
			return out
		}
		for _, one := range slices.Backward(p.Better) {
			card.Tiers = append(card.Tiers, tiers([]string{one}, q.Sizes))
		}
		if len(p.Equal) > 0 {
			card.Tiers = append(card.Tiers, tiers(p.Equal, q.Sizes))
		}
		card.Leave = names(p.Leave)
		out = append(out, card)
	}
	return out
}

// tiers names the qualities, each once with the highest limit of those that go by its name. Without any limits
// there is nothing to say about size.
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
		switch limit := most[out[i].Name]; {
		case len(sizes) == 0:
		case math.IsInf(limit, 1):
			out[i].Size = "any size"
		default:
			out[i].Size = "up to " + sizeOf(int64(limit*60)<<20) + " an hour"
		}
	}
	return out
}

func facts(q config.Quality) (out []fact) {
	add := func(name, value string) { out = append(out, fact{name, value}) }
	pick := func(on *bool, name, yes, no string) {
		if on != nil {
			add(name, map[bool]string{true: yes, false: no}[*on])
		}
	}
	if q.Wait != nil {
		add("New releases wait", waits(*q.Wait))
	}
	if q.StreamWait != nil {
		add("New streams wait", waits(*q.StreamWait))
	}
	pick(q.Upgrades, "Better copies", "Swapped in by themselves", "Only when you swap")
	pick(q.StayDeleted, "What you delete", "Stays deleted", "Is fetched again")
	pick(q.ScoreRepacks, "Repacks", "Judged by score", "Always taken")
	if q.Least != nil {
		add("Lowest score taken", points(*q.Least))
	}
	return out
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
