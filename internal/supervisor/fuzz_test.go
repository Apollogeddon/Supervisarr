package supervisor

import (
	"path"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
)

// fileNames are of releases and files, as indexers and torrents have them.
var fileNames = []string{
	"", ".", "..", "/", " ", "A.Film.2001.1080p.BluRay.x264-GRP", "A Film (2001) [1080p]", "A.Show.S01E02E03.720p.WEB-DL.mkv", "a show 1x02", "Pack/Season 1/A.Show.S01E01.mkv",
	"Pack/Sample/a-sample.mkv", "The.Sampler.2010.mkv", "One.Trilogy.1080p", "Films 2001 - 2005", "Pack/setup.exe", "Pack/setup.exe . ", "www.site.com", "site.com", "../../etc/x.mkv",
	"/etc/x.mkv", "Pack/../../x.mkv", "映画.2001.mkv", "Été.2001.mkv", "\xff\xfe.mkv", "a\nb.mkv", "İstanbul.mkv", "S999E9999.mkv", "S01E01.MKV",
}

func FuzzPlain(f *testing.F) {
	for i, name := range fileNames {
		f.Add(name, fileNames[len(fileNames)-1-i])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		p := plain(a)
		if strings.ContainsFunc(p, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			t.Errorf("%q is %q", a, p)
		}
		// Indexers put other things between the words, which mustn't make it another release.
		if spaced := strings.Join(strings.Split(a, "."), " "); plain(spaced) != p {
			t.Errorf("%q is %q, and %q is %q", a, p, spaced, plain(spaced))
		}
		if plain(a+"."+b) != p+plain(b) {
			t.Errorf("%q and %q depend on each other", a, b)
		}
	})
}

func FuzzWords(f *testing.F) {
	for _, name := range fileNames {
		f.Add(name)
	}
	f.Fuzz(func(t *testing.T, name string) {
		w := words(name)
		if w != strings.TrimSpace(w) && !strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) && r != ' ' }) || strings.Contains(w, "  ") {
			t.Errorf("%q is %q", name, w)
		}
		if words(w) != w && strings.ToLower(w) == w {
			t.Errorf("%q is %q, and then %q", name, w, words(w))
		}
		_ = collectionName.MatchString(w)
	})
}

func FuzzTorrentFiles(f *testing.F) {
	for i, name := range fileNames {
		f.Add("A.Film.2001", name, fileNames[len(fileNames)-1-i], int64(i))
	}
	f.Fuzz(func(t *testing.T, release, one, two string, size int64) {
		files := []qbit.File{{Index: 0, Name: one, Size: size, Progress: 1}, {Index: 1, Name: two, Size: 1, Progress: 1}}
		read, err := readNames(files, func(name string) (arr.Parsed, error) { return arr.Parsed{Titles: []string{name}}, nil })
		if err != nil {
			t.Fatal(err)
		}
		const folder = "/downloads/Pack"
		for _, r := range read {
			if sampleName.MatchString(r.Name) {
				t.Errorf("took the sample %q", r.Name)
			}
			// The app is told to import from there, so nothing outside the client's folder.
			if at := r.at(folder); !strings.HasPrefix(at, path.Dir(folder)+"/") {
				t.Errorf("%q is at %q", r.Name, at)
			}
		}
		bad, err := findFault(release, files, func(int) (string, error) { return "", nil })
		if err != nil {
			t.Fatal(err)
		}
		program := slices.ContainsFunc(files, func(f qbit.File) bool { return slices.Contains(programs, extension(f.Name)) })
		if program && !bad.plain || bad.plain && bad.why == "" {
			t.Errorf("%q and %q: %+v", one, two, bad)
		}
		if bad.why == "" && len(read) == 0 && !slices.ContainsFunc(files, func(f qbit.File) bool {
			return slices.Contains(videos, extension(f.Name)) || slices.Contains(otherVideos, extension(f.Name))
		}) {
			t.Errorf("no fault with %q and %q", one, two)
		}
	})
}
