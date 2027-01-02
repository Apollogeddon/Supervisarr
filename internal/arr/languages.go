package arr

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/lang"
)

// Media is what an app read in a video file. It has nothing for one that it didn't open, such as a stream.
type Media struct {
	Channels float64 `json:"audioChannels"`
	// Audio and Subtitles are codes such as "jpn/eng/und", the last being a track that doesn't say.
	Audio     string `json:"audioLanguages"`
	Subtitles string `json:"subtitles"`
	Tracks    int    `json:"audioStreamCount"`
	Video     string `json:"videoCodec"`
	Size      string `json:"resolution"` // such as 1920x1080, or 0x0 without a picture
}

// unopened are files that the apps don't look into: the image of a disc, or a link.
var unopened = []string{".img", ".iso", ".vob", ".strm"}

// Unread reports whether the app found nothing in the file, though it looks into ones like it.
func (f HeldFile) Unread() bool {
	return f.Media == Media{} && !slices.Contains(unopened, strings.ToLower(path.Ext(f.Path)))
}

// Pictureless reports whether the app read the file, and found no picture.
func (f HeldFile) Pictureless() bool { return f.Media.Video == "" && f.Media.Size == "0x0" }

func languageNames(raw json.RawMessage) (out []string) {
	var all []struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &all) // one that can't be read isn't known
	for _, l := range all {
		out = append(out, l.Name)
	}
	return out
}

// Speaks returns the languages that a file is known to have: those that the app read in it, or else those
// in the name of its release.
func (f HeldFile) Speaks(original string) lang.Tracks {
	out := lang.Named(f.Name, languageNames(f.Languages), original)
	if f.Media.Audio == "" && f.Media.Tracks == 0 { // Radarr and Sonarr 4 leave out a track that doesn't say
		return out
	}
	if audio, all := lang.Listed(f.Media.Audio); len(audio) > 0 {
		out.Audio, out.AllAudio = audio, all && f.Media.Tracks <= strings.Count(f.Media.Audio, "/")+1
	}
	out.Subtitles, out.AllSubtitles = lang.Listed(f.Media.Subtitles)
	return out
}

// Speaks returns the languages that a release says it has.
func (r Release) Speaks(original string) lang.Tracks {
	return lang.Named(r.Title, languageNames(r.Languages), original)
}
