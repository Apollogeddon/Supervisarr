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
	// inQuotes is the same with single ones.
	inQuotes = regexp.MustCompile(`(?i)('[\w-]*(?:key|token|pass|password|passwd|pwd|secret|auth|authorization|cookie|sid)'\s*:\s*')[^']*`)
	// named is token: … or api_key …, which is only a key if what follows looks like one.
	named = regexp.MustCompile(`(?i)\b(?:[\w-]*[_-])?(?:api|pass|access)?(?:key|token|pass|password|passwd|pwd|secret|auth|sid|bearer)(?:\s*:\s*|\s+)['"]?[\w.~+/=-]{12,}`)
	// noScheme is an address without its http://, or only the path of one.
	noScheme = regexp.MustCompile(`([\w.:~%-]*/[^\s"'<>?]*\?)[\w.~%-]+=[^\s"<>]+`)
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
		{"'", inQuotes, nil},
		{"?", noScheme, nil},
		{"=", assigned, nil},
		{":", header, nil},
		{" ", bearer, nil},
		{"", named, redactNamed},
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
			if strings.ContainsAny(part, digits) || random(part) {
				return hidden
			}
			return part
		})
	}
	return scheme + "://" + host + path + query
}

const digits = "0123456789"

// redactNamed leaves what follows a word like token when it's an ordinary word, or a release name.
func redactNamed(text string) string {
	i := strings.LastIndexAny(text, " \t\n:'\"") + 1
	first, _, _ := strings.Cut(text[i:], ".")
	if len(first) >= 12 && strings.ContainsAny(first, digits) || random(first) {
		return text[:i] + hidden
	}
	return text
}

// follows is which letters come after each in words, from a to z.
var follows = strings.Fields(`bcdfgiklmnpqrstuvwxyz abeijlorsuy acehikloqrtuy adegilorsuvwy abcdefgilmnopqrstuvwxy aefilorstuy aeghilnorsuy
	aeilorstuy abcdefgklmnopqrstvxz aeou aeilnosy abdefiklmopstuvy abeimnopsuy acdefghiklnostuvy abcdefgiklmnoprstuvwxy aehiloprstuy u
	abcdefgiklmnoprstuvy acehiklmnopqstuwy acehilmorstuwy abcdefgilmnoprstxz aeiouy aehilnorsy acehiptu abcdeilmnoprstw aeiozy`)

// random reports whether something as long as a key has no words in it, going by the pairs of letters.
func random(text string) bool {
	odd, pairs, last := 0, 0, rune(0)
	for _, r := range strings.ToLower(text) {
		if r < 'a' || r > 'z' {
			continue
		}
		if last != 0 {
			if pairs++; !strings.ContainsRune(follows[last-'a'], r) {
				odd++
			}
		}
		last = r
	}
	return len(text) >= 16 && 4*odd > pairs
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
