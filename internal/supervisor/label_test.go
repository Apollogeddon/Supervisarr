package supervisor

import (
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// parsedAs is what an app makes of the name of a release.
func parsedAs(film bool, quality, group string, score int) obj {
	info := obj{"quality": obj{"quality": obj{"id": 3, "name": quality}}, "releaseGroup": group}
	if film {
		return obj{"movie": obj{"id": 1}, "parsedMovieInfo": info, "customFormatScore": score}
	}
	return obj{"series": obj{"id": 1}, "parsedEpisodeInfo": info, "customFormatScore": score}
}

// newLabelled is a film whose app forgot what its file is. It was grabbed as release, and was dropped in the download.
func newLabelled(t *testing.T, release, dropped string, file obj) *living {
	t.Helper()
	l := newCompared(t, true)
	l.files = []obj{with(obj{"id": 101, "size": 10, "relativePath": "One.mkv", "customFormatScore": 0, "quality": obj{"quality": obj{"id": 1, "name": "HDTV-1080p"}}}, file)}
	for _, h := range l.history {
		if h["sourceTitle"] = release; h["eventType"] == "downloadFolderImported" {
			h["data"] = obj{"droppedPath": "/dl/x/" + dropped, "importedPath": "/films/One/One.mkv", "size": "10"}
		}
	}
	return l
}

func (l *living) labelsNow(t *testing.T) []obj {
	t.Helper()
	l.labels = nil
	lib, err := l.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.labelFiles(t.Context(), lib); err != nil {
		t.Fatal(err)
	}
	return l.labels
}

func TestLabelsFiles(t *testing.T) {
	t.Parallel()
	const spaced, dotted = "One (2020) (1080p BluRay x265 GRP)", "One.(2020).(1080p.BluRay.x265.GRP)"
	for name, c := range map[string]struct {
		release, dropped string
		file             obj
		names            map[string]obj
		scene, quality   string // or "" when nothing is to be said
	}{
		"by its own name":            {"x", spaced + ".mkv", nil, map[string]obj{dotted: parsedAs(true, "Bluray-1080p", "GRP", 200)}, dotted, "Bluray-1080p"},
		"by its release":             {spaced + " | Another name", "one.mkv", nil, map[string]obj{dotted: parsedAs(true, "Bluray-1080p", "GRP", 200)}, dotted, "Bluray-1080p"},
		"by what says the most":      {spaced, "One.1080p-GRP.mkv", nil, map[string]obj{dotted: parsedAs(true, "Bluray-1080p", "GRP", 200), "One.1080p-GRP": parsedAs(true, "HDTV-1080p", "GRP", 50)}, dotted, "Bluray-1080p"},
		"with the group it has":      {"x", "One 1080p.mkv", obj{"releaseGroup": "GRP"}, map[string]obj{"One.1080p": parsedAs(true, "HDTV-1080p", "", 0), "One.1080p.[GRP]": parsedAs(true, "HDTV-1080p", "GRP", 50)}, "One.1080p.[GRP]", "HDTV-1080p"},
		"a guess isn't better":       {"x", "One.mkv", obj{"quality": obj{"quality": obj{"id": 7, "name": "Bluray-1080p"}}}, map[string]obj{"One": parsedAs(true, "HDTV-1080p", "GRP", 50)}, "One", "Bluray-1080p"},
		"rated well enough":          {"x", spaced + ".mkv", obj{"releaseGroup": "GRP", "customFormatScore": 200}, map[string]obj{dotted: parsedAs(true, "Bluray-1080p", "GRP", 200)}, "", ""},
		"rated better as it is":      {"One 1080p GRP", spaced + ".mkv", obj{"customFormatScore": 250}, map[string]obj{dotted: with(parsedAs(true, "Bluray-1080p", "GRP", 250), obj{"movie": obj{"id": 2}}), "One.1080p.GRP": parsedAs(true, "HDTV-1080p", "GRP", 210)}, "", ""},
		"named already":              {"x", spaced + ".mkv", obj{"sceneName": "One-GRP"}, map[string]obj{dotted: parsedAs(true, "Bluray-1080p", "GRP", 200)}, "", ""},
		"nobody knows the group":     {"x", "One 1080p.mkv", nil, map[string]obj{"One.1080p": parsedAs(true, "HDTV-1080p", "", 50)}, "", ""},
		"a name of something else":   {"x", spaced + ".mkv", nil, map[string]obj{dotted: with(parsedAs(true, "Bluray-1080p", "GRP", 200), obj{"movie": obj{"id": 2}})}, "", ""},
		"another file than imported": {"x", spaced + ".mkv", obj{"size": 11}, map[string]obj{dotted: parsedAs(true, "Bluray-1080p", "GRP", 200)}, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLabelled(t, c.release, c.dropped, c.file)
			l.names = c.names
			got := l.labelsNow(t)
			if c.scene == "" {
				if len(got) != 0 {
					t.Errorf("said %v", got)
				}
				return
			}
			if len(got) != 1 || got[0]["sceneName"] != c.scene || got[0]["releaseGroup"] != "GRP" || got[0]["id"] != 101.0 {
				t.Fatalf("said %v", got)
			}
			if q := got[0]["quality"].(map[string]any)["quality"].(map[string]any)["name"]; q != c.quality {
				t.Errorf("quality %v", q)
			}
			if again := l.labelsNow(t); len(again) != 0 {
				t.Errorf("said it again: %v", again)
			}
		})
	}
}

func TestLabelsEpisodes(t *testing.T) {
	t.Parallel()
	l := newCompared(t, false)
	l.titles[0]["statistics"] = obj{"episodeFileCount": 4, "sizeOnDisk": 20}
	l.scored(3, 0, 0, 0, 0)
	for i, f := range l.files {
		delete(f, "releaseGroup")
		f["seasonNumber"], f["relativePath"] = 1+i/2, "x.mkv"
	}
	for _, h := range l.history {
		if h["eventType"] == "downloadFolderImported" && h["episodeId"] == 102 {
			h["data"] = obj{"droppedPath": `C:\dl\One S01E02 GRP.mkv`, "importedPath": `C:\tv\x.mkv`}
		}
	}
	l.names = map[string]obj{"One.S01E02.GRP": parsedAs(false, "WEBDL-1080p", "GRP", 100)}
	if got := l.labelsNow(t); len(got) != 1 || got[0]["id"] != 102.0 || got[0]["sceneName"] != "One.S01E02.GRP" {
		t.Errorf("said %v", got)
	}
}

func TestLabelsNothing(t *testing.T) {
	t.Parallel()
	const dropped = "One.1080p-GRP"
	for name, change := range map[string]func(*living){
		"in a dry run":     func(l *living) { l.cfg.DryRun = true },
		"without the list": func(l *living) { l.cfg.BetterCopies = false },
		"while it's swapped": func(l *living) {
			key := l.key(t.Context(), kindFilm, 1)
			if err := l.store.SetReplacing(t.Context(), key, store.Replacing{Kind: kindFilm, ID: 1, Looking: true}); err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLabelled(t, "x", dropped+".mkv", nil)
			l.names = map[string]obj{dropped: parsedAs(true, "WEBDL-1080p", "GRP", 100)}
			change(l)
			if got := l.labelsNow(t); len(got) != 0 {
				t.Errorf("said %v", got)
			}
		})
	}
}

// A look that rated a file too low may list copies that are no better.
func TestComparesAgainOnceAFileIsRatedAnew(t *testing.T) {
	t.Parallel()
	l := newCompared(t, true)
	l.cfg.Languages.Audio = config.Values{}
	l.scored(3, 0)
	l.files[0]["sceneName"] = "One-GRP"
	l.single = map[string][]obj{"movie": {with(release("new", 50), obj{"qualityWeight": 200, "customFormatScore": 10, "size": 30})}}
	if got := l.looks(t, 1); len(got.Copies) != 1 {
		t.Fatalf("got %+v", got)
	}
	l.labelsNow(t)
	if got := l.looks(t, 1); len(got.Copies) != 1 || len(l.searches) != 1 {
		t.Errorf("compared again for nothing: %+v, searched %v", got, l.searches)
	}
	l.files[0]["customFormatScore"] = 50
	l.labelsNow(t)
	if got := l.looks(t, 1); len(got.Copies) != 0 || got.Looked != 1 || len(l.searches) != 2 {
		t.Errorf("once it's rated anew: %+v, searched %v", got, l.searches)
	}

	// One from before the rating was noted isn't compared again for that.
	key := betterOf{kind: kindFilm, id: 1}.key()
	look, err := l.store.Better(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	old := look[key]
	if want := rated([]arr.HeldFile{{Score: 50, Quality: heldQuality("WEBDL-1080p")}}, 0); old.Rated != want {
		t.Errorf("rated %q, want %q", old.Rated, want)
	}
	old.Rated = ""
	if err := l.store.SetBetter(t.Context(), key, old); err != nil {
		t.Fatal(err)
	}
	l.labelsNow(t)
	if look, err = l.store.Better(t.Context()); err != nil || look[key].Rated == "" {
		t.Errorf("after an upgrade: %+v, %v", look[key], err)
	}
}

func heldQuality(name string) (q arr.Quality) {
	q.Quality.Name = name
	return q
}
