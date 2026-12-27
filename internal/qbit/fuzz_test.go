package qbit

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type says string

func (s says) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(s))), Request: r}, nil
}

func FuzzFiles(f *testing.F) {
	for _, seed := range []string{
		``, `[]`, `{}`, `null`, `"Fails."`, `[{}]`, `[null]`, `[{"index": -1, "size": 1e30}]`, `[{"progress": "1"}]`,
		`[{"index": 0, "name": "Pack/S01E01.mkv", "size": 100, "progress": 1, "priority": 1}, {"index": 1, "name": "Pack/S01E02.mkv", "progress": 0.99}]`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		c := New("http://client", "", "")
		c.http.Transport = says(body)
		files, err := c.Files(t.Context(), "abc")
		if err != nil && len(files) > 0 {
			t.Errorf("%d files along with %v", len(files), err)
		}
		for _, one := range files {
			if one.Done() && one.Progress < 1 {
				t.Errorf("done: %+v", one)
			}
		}
		hashes, err := c.Hashes(t.Context())
		if err != nil && len(hashes) > 0 {
			t.Errorf("%q along with %v", hashes, err)
		}
	})
}
