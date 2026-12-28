package web

import (
	"slices"
	"strconv"
	"strings"
)

// side is one of two copies.
type side struct{ Sharp, Source, Size string }

// versus puts a copy beside the one that the user has.
type versus struct {
	Had, New        side
	Sharper, Source string // how the new one compares: better, same, worse, or "" when nobody can tell
	Rules           bool   // it's only better by the user's rules
	More            string // the space that it takes, on top
}

// sources is where copies come from, the most compressed first.
var sources = []string{"TV recording", "web copy", "Blu-ray", "Blu-ray remux"}

func newSide(quality string, size int64) side {
	name := qualityName(quality)
	sharp := resolution.FindString(name)
	return side{sharp, sentence(or(strings.TrimSpace(strings.TrimPrefix(name, sharp)), "unknown")), sizeOf(size)}
}

func compare(quality, had string, size, hadSize int64) versus {
	lines := func(q string) int {
		n, _ := strconv.Atoi(strings.TrimSuffix(resolution.FindString(strings.ToLower(q)), "p"))
		return n
	}
	source := func(q string) int {
		return 1 + slices.IndexFunc(sources, func(s string) bool { return strings.HasSuffix(qualityName(q), s) })
	}
	out := versus{New: newSide(quality, size), Had: newSide(had, hadSize), Sharper: beats(lines(quality), lines(had)), Source: beats(source(quality), source(had))}
	out.Rules = qualityName(had) != "" && out.Sharper != "better" && out.Source != "better"
	if hadSize > 0 {
		out.More = difference(size - hadSize)
	}
	return out
}

// beats compares two ranks, of which 0 is one that isn't known.
func beats(a, b int) string {
	switch {
	case a == 0 || b == 0:
		return ""
	case a > b:
		return "better"
	case a < b:
		return "worse"
	}
	return "same"
}

func difference(n int64) string {
	switch {
	case n >= 1e8:
		return "+" + sizeOf(n)
	case n <= -1e8:
		return "\u2212" + sizeOf(-n)
	}
	return ""
}

// mark is one way in which a copy is better or worse than the user's.
type mark struct {
	Icon, Name, How string
	Whole           bool // the name says how already
}

func marksOf(quality, had string) []mark {
	v := compare(quality, had, 0, 0)
	var out []mark
	for _, m := range []struct{ name, how string }{{"Quality", v.Sharper}, {"Source", v.Source}} {
		if icon := markIcons[m.how]; icon != "" {
			out = append(out, mark{Icon: icon, Name: m.name, How: m.how})
		}
	}
	return out
}

var markIcons = map[string]string{"better": "arrow-up", "same": "equal", "worse": "arrow-down"}
