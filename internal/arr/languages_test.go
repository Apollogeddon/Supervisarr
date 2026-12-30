package arr

import (
	"slices"
	"testing"
)

// Sonarr 4 lists no language for sound that doesn't say, which isn't the same as a file that it never opened.
func TestSpeaksWhenTheSoundDoesNotSay(t *testing.T) {
	t.Parallel()
	opened := HeldFile{Name: "Signal Hill S01E01 1080p", Media: Media{Tracks: 1, Subtitles: "eng/fre"}}
	if got := opened.Speaks("English"); !slices.Equal(got.Subtitles, []string{"English", "French"}) || !got.AllSubtitles {
		t.Errorf("opened: %+v", got)
	}
	unopened := HeldFile{Name: "Signal Hill S01E01 1080p"}
	if got := unopened.Speaks("English"); len(got.Subtitles) > 0 || got.AllSubtitles {
		t.Errorf("not opened: %+v", got)
	}
}
