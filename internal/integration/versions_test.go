package integration

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

// What the web page says is tested has to be.
func TestTestedVersions(t *testing.T) {
	first, last := pairs["oldest"], pairs[""]
	for i, app := range []string{"Radarr", "Sonarr"} {
		if major, _, _ := strings.Cut(first[i].version(), "."); major != strconv.Itoa(arr.First(app)) {
			t.Errorf("%s %s isn't the first that is said to be tested, which is %d", app, major, arr.First(app))
		}
		major, _, _ := strings.Cut(last[i].version(), ".")
		n, err := strconv.Atoi(major)
		if err != nil || arr.Knows(app, major) != arr.Tested || arr.Knows(app, strconv.Itoa(n+1)) != arr.TooNew {
			t.Errorf("%s %s isn't the last that is said to be tested", app, major)
		}
	}
}

func TestFindsTheNewestBuild(t *testing.T) {
	type asset = struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	}
	const at = "https://github.com/A/A/releases/download/"
	all := []release{
		{Draft: true, Assets: []asset{{"A.9.linux-x64.tar.gz", at + "v9/x", "sha256:9"}}},
		{Assets: []asset{{"A.8.linux-x64.tar.gz", at + "v8/x", ""}}},
		{Assets: []asset{{"A.7.osx-x64.tar.gz", at + "v7/o", "sha256:0"}, {"A.7.linux-musl-x64.tar.gz", at + "v7/m", "sha256:1"}, {"A.7.linux-x64.tar.gz", at + "v7/x", "sha256:7"}}},
		{Assets: []asset{{"A.6.linux-x64.tar.gz", at + "v6/x", "sha256:6"}}},
	}
	if b, ok := newest("A", "-x64.tar.gz", all[:2]); ok {
		t.Errorf("found %+v", b)
	}
	if b, ok := newest("A", ".linux-x64.tar.gz", all); !ok || b.sha256 != "7" || b.version() != "7" {
		t.Errorf("found %+v, %t", b, ok)
	}
}

// supervisarr tells why an app turned something down from the words that it uses, so those have to be in its code.
func TestAppsStillSayWhatIsLookedFor(t *testing.T) {
	if os.Getenv("SUPERVISARR_INTEGRATION") == "" {
		t.Skip("set SUPERVISARR_INTEGRATION to run")
	}
	for _, b := range pair(t) {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()
			version := b.version()
			major, _, _ := strings.Cut(version, ".")
			n, err := strconv.Atoi(major)
			if err != nil {
				t.Fatal(err)
			}
			sentences, since := arr.Sentences(b.name)
			missing := map[string]bool{}
			for _, s := range sentences {
				missing[s] = n >= since[s]
			}
			if err := readCode(t, b, func(code string) {
				for s := range missing {
					if strings.Contains(code, s) {
						delete(missing, s)
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			for s, wanted := range missing {
				if wanted {
					t.Errorf("%s %s no longer says %q", b.name, version, s)
				}
			}
		})
	}
}

// readCode reads the code that a build was made of, a file at a time.
func readCode(t *testing.T, b build, file func(string)) error {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://codeload.github.com/"+b.name+"/"+b.name+"/tar.gz/refs/tags/v"+b.version(), nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return errors.New(res.Status)
	}
	gz, err := gzip.NewReader(res.Body)
	if err != nil {
		return err
	}
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if !strings.Contains(h.Name, "/src/NzbDrone.Core/") || !strings.HasSuffix(h.Name, ".cs") {
			continue
		}
		code, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		file(string(code))
	}
}
