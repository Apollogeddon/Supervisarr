package config

import (
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/lang"
)

// Languages is what the user wants to hear and read, for the web page to say what lacks it. It's optional,
// and nothing is downloaded or turned down for it. Each is a name, or "original" for that of the title.
type Languages struct {
	Audio     Values `yaml:"audio"`
	Subtitles Values `yaml:"subtitles"`
}

// Of returns what is wanted of a title that was made in some language.
func (l Languages) Of(original string) lang.Wanted { return lang.Of(l.Audio, l.Subtitles, original) }

func (l Languages) check(check func(ok bool, format string, args ...any)) {
	for key, all := range map[string]Values{"audio": l.Audio, "subtitles": l.Subtitles} {
		for _, name := range all {
			check(strings.EqualFold(strings.TrimSpace(name), lang.Original) || lang.Name(name) != "",
				"languages.%s: %q is not original or a language such as English", key, name)
		}
	}
}
