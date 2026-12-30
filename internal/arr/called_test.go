package arr

import "testing"

func TestCallsAFileByItsRelease(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ quality, name, want string }{
		{"HDTV-1080p", "Signal.Hill.S01.1080p.NF.WEB-DL.x265", "WEBDL-1080p"},
		{"HDTV-1080p", "Signal Hill S01 1080p WEBRip x265", "WEBRip-1080p"},
		{"HDTV-720p", "Signal.Hill.S01.720p.BluRay.x264", "Bluray-720p"},
		{"HDTV-1080p", "Signal.Hill.S01.1080p.HDTV.x264", "HDTV-1080p"},
		{"HDTV-1080p", "The.Website.S01.1080p", "1080p"},
		{"HDTV-1080p", "", "1080p"},
		{"HDTV-1080p", "Signal Hill S01 (1080p x265 10bit GRP)", "1080p"},
		{"SDTV", "Signal Hill S01", "SDTV"},
		{"Bluray-1080p", "Signal.Hill.S01.1080p.WEB-DL", "Bluray-1080p"},
	} {
		f := HeldFile{Name: c.name}
		f.Quality.Quality.Name = c.quality
		if got := f.Called(); got != c.want {
			t.Errorf("%s named %q: %s", c.quality, c.name, got)
		}
		r := Release{Title: c.name}
		r.Quality.Quality.Name = c.quality
		if got := r.Called(); got != c.want {
			t.Errorf("a release of %s named %q: %s", c.quality, c.name, got)
		}
	}
}
