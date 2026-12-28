// Package lang has the languages of a title: what there is, what is wanted, and what another copy changes.
package lang

import (
	"regexp"
	"slices"
	"strings"
)

// Original stands for the language that a title was made in.
const Original = "original"

// known is every language by its name in Radarr and Sonarr, with the codes that a video file can have for it.
var known = map[string][]string{
	"Afrikaans": {"afr", "af"}, "Albanian": {"sqi", "alb", "sq"}, "Arabic": {"ara", "ar"}, "Azerbaijani": {"aze", "az"},
	"Bengali": {"ben", "bn"}, "Bosnian": {"bos", "bs"}, "Bulgarian": {"bul", "bg"}, "Catalan": {"cat", "ca"},
	"Chinese": {"zho", "chi", "zh", "cmn", "yue"}, "Croatian": {"hrv", "scr", "hr"}, "Czech": {"ces", "cze", "cs"}, "Danish": {"dan", "da"},
	"Dutch": {"nld", "dut", "nl"}, "English": {"eng", "en"}, "Estonian": {"est", "et"}, "Filipino": {"fil", "tgl", "tl"},
	"Finnish": {"fin", "fi"}, "French": {"fra", "fre", "fr"}, "Georgian": {"kat", "geo", "ka"}, "German": {"deu", "ger", "de"},
	"Greek": {"ell", "gre", "el"}, "Hebrew": {"heb", "he"}, "Hindi": {"hin", "hi"}, "Hungarian": {"hun", "hu"},
	"Icelandic": {"isl", "ice", "is"}, "Indonesian": {"ind", "id"}, "Irish": {"gle", "ga"}, "Italian": {"ita", "it"},
	"Japanese": {"jpn", "ja"}, "Kannada": {"kan", "kn"}, "Kazakh": {"kaz", "kk"}, "Korean": {"kor", "ko"},
	"Latvian": {"lav", "lv"}, "Lithuanian": {"lit", "lt"}, "Macedonian": {"mkd", "mac", "mk"}, "Malay": {"msa", "may", "ms"},
	"Malayalam": {"mal", "ml"}, "Marathi": {"mar", "mr"}, "Mongolian": {"mon", "mn"}, "Norwegian": {"nor", "nob", "nno", "no", "nb", "nn"},
	"Persian": {"fas", "per", "fa"}, "Polish": {"pol", "pl"}, "Portuguese": {"por", "pt", "pob"}, "Punjabi": {"pan", "pa"},
	"Romanian": {"ron", "rum", "ro"}, "Russian": {"rus", "ru"}, "Serbian": {"srp", "scc", "sr"}, "Slovak": {"slk", "slo", "sk"},
	"Slovenian": {"slv", "sl"}, "Spanish": {"spa", "es"}, "Swedish": {"swe", "sv"}, "Tamil": {"tam", "ta"},
	"Telugu": {"tel", "te"}, "Thai": {"tha", "th"}, "Turkish": {"tur", "tr"}, "Ukrainian": {"ukr", "uk"},
	"Urdu": {"urd", "ur"}, "Vietnamese": {"vie", "vi"}, "Welsh": {"cym", "wel", "cy"},
}

// other is what the apps call some of those besides.
var other = map[string]string{"flemish": "Dutch", "mandarin": "Chinese", "cantonese": "Chinese", "tagalog": "Filipino", "farsi": "Persian"}

var names = func() map[string]string {
	out := map[string]string{}
	for name, codes := range known {
		out[strings.ToLower(name)] = name
		for _, c := range codes {
			out[c] = name
		}
	}
	for name, as := range other {
		out[name] = as
	}
	return out
}()

// Name returns the name of a language by its name or its code, or "" when it isn't known. Where it's
// spoken, such as in "Portuguese (Brazil)" or "pt-BR", makes no difference.
func Name(text string) string {
	text = strings.ToLower(strings.TrimSpace(text))
	if at := strings.IndexAny(text, "(-_"); at > 0 {
		text = strings.TrimSpace(text[:at])
	}
	return names[text]
}

// Tracks is what is known of the languages in a file or a release.
type Tracks struct {
	Audio, Subtitles []string
	// AllAudio and AllSubtitles are set when there are no others.
	AllAudio, AllSubtitles bool
	Several                bool // it says that there are several, but not which
}

// Listed returns the languages in a list of codes such as "jpn/eng", and whether all of them are known.
func Listed(codes string) (out []string, all bool) {
	all = true
	for c := range strings.SplitSeq(codes, "/") {
		if c = strings.TrimSpace(c); c == "" {
			continue
		}
		name := Name(c)
		if name == "" {
			all = false
			continue
		}
		out = add(out, name)
	}
	return out, all
}

func add(to []string, name string) []string {
	if name == "" || slices.Contains(to, name) {
		return to
	}
	return append(to, name)
}

var (
	several   = regexp.MustCompile(`(?i)\b(multi|dual)\b`)
	dual      = regexp.MustCompile(`(?i)\bdual[ ._-]?audio\b`)
	subtitles = regexp.MustCompile(`(?i)\b([a-z]{3,})[ ._-]?sub(?:s|bed|titles?|titled)?\b`)
)

// Named returns what the name of a release says, with the languages that the app read in it. The app has a
// name that says nothing down as the original, which is only a guess.
func Named(title string, app []string, original string) Tracks {
	original = Name(original)
	t := Tracks{Several: several.MatchString(title)}
	said := false
	for _, l := range app {
		name := Name(l)
		if strings.EqualFold(l, Original) {
			name = original
		} else if name != "" && name != original {
			said = true
		}
		t.Audio = add(t.Audio, name)
	}
	switch {
	case said:
		t.AllAudio = !t.Several
	case dual.MatchString(title) && original != "":
		t.Audio = add([]string{original}, "English") // as that is what it means unless others are named
	default:
		t.Audio = nil
	}
	for _, m := range subtitles.FindAllStringSubmatch(title, -1) {
		t.Subtitles = add(t.Subtitles, Name(m[1]))
	}
	return t
}

// Wanted is the languages that the user wants of a title.
type Wanted struct {
	Audio, Subtitles []string
	original         string
}

// Of returns what is wanted of a title that was made in some language.
func Of(audio, subtitles []string, original string) Wanted {
	w := Wanted{original: Name(original)}
	for _, one := range []struct {
		from []string
		to   *[]string
	}{{audio, &w.Audio}, {subtitles, &w.Subtitles}} {
		for _, l := range one.from {
			if strings.EqualFold(strings.TrimSpace(l), Original) {
				l = original
			}
			*one.to = add(*one.to, Name(l))
		}
	}
	return w
}

// Any reports whether something is wanted.
func (w Wanted) Any() bool { return len(w.Audio)+len(w.Subtitles) > 0 }

// Language is one that a title has or lacks.
type Language struct {
	Name      string
	Subtitles bool
}

// Lacks returns what is wanted and surely isn't there.
func (w Wanted) Lacks(t Tracks) (out []Language) {
	for _, l := range w.all() {
		if has(t, l) == no {
			out = append(out, l)
		}
	}
	return out
}

func (w Wanted) all() (out []Language) {
	for _, l := range w.Audio {
		out = append(out, Language{l, false})
	}
	for _, l := range w.Subtitles {
		out = append(out, Language{l, true})
	}
	return out
}

type answer int

const (
	unknown answer = iota
	yes
	no
)

func has(t Tracks, l Language) answer {
	in, all := t.Audio, t.AllAudio
	if l.Subtitles {
		in, all = t.Subtitles, t.AllSubtitles
	}
	switch {
	case slices.Contains(in, l.Name):
		return yes
	case all:
		return no
	}
	return unknown
}

// Effect is what another copy does to a language that is wanted.
type Effect string

const (
	Adds     Effect = "adds"     // yours lacks it
	Loses    Effect = "loses"    // yours has it
	Without  Effect = "without"  // it lacks it, and yours isn't known to have it
	MayLose  Effect = "may lose" // yours has it, and nothing says that this does
	Included Effect = "included" // it has it, and yours isn't known to lack it
)

// Change is what another copy does to one language.
type Change struct {
	Language
	Effect Effect
}

// Compare returns what a release changes when it takes the place of files.
func (w Wanted) Compare(release Tracks, files []Tracks) (out []Change) {
	for _, l := range w.all() {
		had, lacked := false, false
		for _, f := range files {
			had, lacked = had || has(f, l) == yes, lacked || has(f, l) == no
		}
		switch it := has(release, l); {
		case it == yes && lacked:
			out = append(out, Change{l, Adds})
		case it == yes:
			out = append(out, Change{l, Included})
		case it == no && had:
			out = append(out, Change{l, Loses})
		case it == no:
			out = append(out, Change{l, Without})
		// Names seldom say which subtitles there are, and leave the original out when it's all there is.
		case had && !l.Subtitles && !release.Several && l.Name != w.original:
			out = append(out, Change{l, MayLose})
		}
	}
	return out
}

// Has reports whether any of the changes is one of these.
func Has(all []Change, effects ...Effect) bool {
	return slices.ContainsFunc(all, func(c Change) bool { return slices.Contains(effects, c.Effect) })
}

// Taste is how well the changes suit the user, among copies that are as good.
func Taste(all []Change) (n int) {
	for _, c := range all {
		switch c.Effect {
		case Adds, Included:
			n++
		case MayLose, Loses, Without:
			n--
		}
	}
	return n
}
