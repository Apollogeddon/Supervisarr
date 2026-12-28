package supervisor

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var markedDown = regexp.MustCompile(`^Custom Formats (.+) have score `)

// Plainly puts the rules that a release breaks in words, or as the apps say it.
func Plainly(against []string) string {
	var out []string
	for _, why := range against {
		lower := strings.ToLower(why)
		has := func(any ...string) bool {
			return slices.ContainsFunc(any, func(s string) bool { return strings.Contains(lower, s) })
		}
		say := strings.TrimSuffix(why, ".")
		switch m := markedDown.FindStringSubmatch(why); {
		case m != nil && m[1] != "[]":
			say = "Marked down by your profile: " + strings.Trim(m[1], "[]")
		case has("custom format", "minimum score"):
			say = "Your profile scores it too low"
		case has("too big", "larger than maximum", "maximum size", "maximum allowed"):
			say = "Bigger than your settings allow"
		case has("smaller than minimum", "too small", "minimum allowed", "minimum size"):
			say = "Smaller than your settings allow"
		case has("seeder"):
			say = "Too few people share it"
		case has("not wanted in profile", "is not wanted", "not wanted"):
			say = "Not one of the qualities you use"
		case has("language", "is wanted, but found"):
			say = "Not in the language you use"
		case has("blocklist", "blacklist"):
			say = "On the blocklist, as it failed before or was turned down"
		case has("too recently", "minimum age", "waiting"):
			say = "Very new, and your settings wait for others"
		case has("must contain", "should not contain", "contains one or more", "does not contain"):
			say = "Your release filters leave it out"
		case has("disk space", "free space"):
			say = "Not enough free space for it"
		}
		if !slices.Contains(out, say) {
			out = append(out, say)
		}
	}
	return strings.Join(out[:min(len(out), 2)], ". ")
}

// noStream says why none of the releases found will do as a stream, and which came closest.
func (p picker) noStream(found int, good, turnedDown []Choice) (why string, closest Copy) {
	const later = " Try again another day."
	has := func(c Choice) bool { return len(c.Missing) == 0 }
	if i := slices.IndexFunc(good, has); i >= 0 && p.enough(good[i]) == 0 {
		return fmt.Sprintf("Too few people share the best stream: %d, and your settings ask for %d.", good[i].worst().Seeders, p.min) + later, good[i].Parts[0]
	}
	var bad []Copy
	for _, c := range turnedDown {
		bad = append(bad, c.Parts...)
	}
	most := Copy{}
	for _, c := range p.releases {
		if len(c.why) == 0 && len(c.Replaces) > len(most.Replaces) {
			most = c
		}
	}
	lacks := len(p.first) - len(most.Replaces)
	if len(good) > 0 {
		lacks = len(good[0].Missing)
	}
	if len(bad) == 0 && lacks > 0 && lacks < len(p.first) {
		return fmt.Sprintf("No stream has everything you have: %d of %d episodes are missing.", lacks, len(p.first)) + later, most
	}
	for _, c := range append(bad, p.releases...) { // those that only have some of it last
		if len(c.why) > 0 {
			plain := Plainly(c.why[:1])
			first, size := utf8.DecodeRuneInString(plain)
			return "The best stream was turned down: " + string(unicode.ToLower(first)) + plain[size:] + "." + later, c
		}
	}
	if found == 0 {
		return "No stream of it was found." + later, Copy{}
	}
	return whyNoStream, Copy{}
}
