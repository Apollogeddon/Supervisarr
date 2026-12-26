package logs

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const hidden = "[hidden]"

// Errors quote the addresses that apps and indexers use, and what those answered. Either can hold a key.
var (
	magnet = regexp.MustCompile(`(?i)magnet:\?[^\s"<>]+`)
	// escaped is an address inside another one's query.
	escaped = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*%(?:25)*3a%(?:25)*2f[^\s"<>]+`)
	address = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"<>]+`)
	// assigned is apikey=…, also where an address is cut short or has spaces in it.
	assigned = regexp.MustCompile(`(?i)([\w-]*(?:key|token|pass|password|passwd|pwd|secret|auth|sid|signature)=)(?:"[^"]*"?|[^\s&"<>,;]+)`)
	// inJSON is "apiKey": "…", which may be quoted once more.
	inJSON = regexp.MustCompile(`(?i)([\w-]*(?:key|token|pass|password|passwd|pwd|secret|auth|authorization|cookie|sid)\\?"\s*:\s*\\?")[^"\\]*`)
	// header needs a longer name than the others, as titles have colons too.
	header = regexp.MustCompile(`(?i)\b((?:[\w-]+-(?:key|token)|api[ _]?key|passkey|password|authorization)\s*:\s*)(?:(?:bearer|basic|token)\s+)?[^\s,;"]+`)
	cookie = regexp.MustCompile(`(?i)\b((?:set-)?cookie:\s*)\w+=[^\n"]+`)
	bearer = regexp.MustCompile(`(?i)\b(bearer\s+)[\w.~+/=-]*\d[\w.~+/=-]*`)
	// bare is a key, or a torrent's hash, with nothing that says so.
	bare = regexp.MustCompile(`(?i)\b[0-9a-f]{32,}\b`)

	keyInPath = regexp.MustCompile(`[\w-]{16,}`)
	keyName   = regexp.MustCompile(`(?i)(?:key|token|pass|password|passwd|pwd|secret|auth|authorization|cookie)$`)
)

// Redact returns text without the parts that are, or may be, keys and passwords.
func Redact(text string) string {
	for _, r := range []struct {
		needs   string // what is quick to look for, as most texts have none of it
		pattern *regexp.Regexp
		with    func(string) string
	}{
		{":?", magnet, func(string) string { return "magnet:" + hidden }},
		{"://", address, redactAddress},
		{"%", escaped, func(string) string { return hidden }},
		{":", cookie, nil},
		{`"`, inJSON, nil},
		{"=", assigned, nil},
		{":", header, nil},
		{" ", bearer, nil},
		{"", bare, func(string) string { return hidden }},
	} {
		switch {
		case !strings.Contains(text, r.needs):
		case r.with == nil:
			text = r.pattern.ReplaceAllString(text, "${1}"+hidden)
		default:
			text = r.pattern.ReplaceAllStringFunc(text, r.with)
		}
	}
	return text
}

// redactAddress leaves the server and the path. Any part of a query can be a key, whatever its name.
func redactAddress(address string) string {
	scheme, rest, _ := strings.Cut(address, "://")
	query := ""
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest, query = rest[:i], rest[i:i+1]+hidden
	}
	host, path, slash := strings.Cut(rest, "/")
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host = hidden + host[i:]
	}
	if slash {
		path = "/" + keyInPath.ReplaceAllStringFunc(path, func(part string) string {
			if strings.ContainsAny(part, "0123456789") {
				return hidden
			}
			return part
		})
	}
	return scheme + "://" + host + path + query
}

// minSecret is the shortest secret that is looked for as it is. A shorter one would hide ordinary words.
const minSecret = 4

// replacer hides the secrets from the configuration, wherever they turn up.
func replacer(secrets []string) *strings.Replacer {
	var forms []string
	for _, s := range secrets {
		if len(s) >= minSecret {
			forms = append(forms, s, url.QueryEscape(s), url.PathEscape(s))
		}
	}
	// The longest first, as one can be the start of another.
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, s := range forms {
		pairs = append(pairs, s, hidden)
	}
	return strings.NewReplacer(pairs...)
}

// clean takes out what could garble the page or a terminal, such as the codes that turn text around.
func clean(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, "\uFFFD"))
}
