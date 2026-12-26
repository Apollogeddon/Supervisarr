package logs

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	const key = "0f1e2d3c4b5a69788796a5b4c3d2e1f0"
	for _, text := range []string{
		`Get "http://radarr:7878/api/v3/movie?apikey=KEY": connection refused`,
		"unable to connect to http://indexer:9696/1/api?t=movie&q=Some Film&apikey=KEY]",
		"http://indexer:9696/it's?t=1&apikey=KEY",
		"https://tracker.example/KEY/announce",
		"https://tracker.example/rss/KEY.torrent failed",
		"udp://tracker.example:6969/KEY",
		"tracker.example/announce?passkey=KEY",
		"tracker.example/download?torrent_pass=KEY&id=5",
		"ftp://someone:KEY@files.example/a",
		"http://someone:p@KEY@files.example/a",
		"magnet:?xt=urn:btih:abc&dn=It's&tr=https%3A%2F%2Ftracker.example%2FKEY%2Fannounce",
		"MAGNET:?xt=urn:btih:KEY",
		"link=https%3A%2F%2Ftracker.example%2FKEY",
		"next%3Dhttps%253A%252F%252Ftracker.example%252FKEY",
		`status 401: {"error": "no", "apiKey": "KEY", "url": "http:\/\/x\/a?token=KEY"}`,
		`{\"apiKey\":\"KEY\"}`,
		`{"password": "KEY`,
		"X-Api-Key: KEY", "X-Plex-Token:KEY", "Authorization: Bearer KEY", "Authorization: KEY",
		"Set-Cookie: SID=KEY; other=KEY", "Cookie: a=1; SID=KEY",
		"X-Plex-Token=KEY", `api_key="KEY"`, "password=KEY", "bearer KEY",
		"invalid key KEY",
	} {
		for _, secret := range []string{key, "Zz9-yXw8_vUt7sRq6pOn"} {
			// Without the names, only what looks like a key can be told apart.
			if text == "invalid key KEY" && secret != key {
				continue
			}
			if got := Redact(strings.ReplaceAll(text, "KEY", secret)); strings.Contains(got, secret) || !strings.Contains(got, hidden) {
				t.Errorf("%s became %s", text, got)
			}
		}
	}
}

func TestRedactLeavesTheRest(t *testing.T) {
	for _, text := range []string{
		"could not search", "",
		"The Secret: A Made-Up Film", "Token: The Movie", "Password", "The Key: Part 2",
		"best quality with enough seeders: Pell.2021.1080p.BluRay.x264-GROUP (45 seeders)",
		"radarr.api_key is required", "GET queue: status 500: broken",
		`Get "http://radarr:7878/api/v3/qualityprofile": dial tcp 10.0.0.2:7878: connect: connection refused`,
		"plex: GET /library/sections: 502 Bad Gateway", "/mnt/films/Pell (2021)/Pell.2021.mkv",
	} {
		if got := Redact(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
	if got := Redact("http://indexer:9696/1/api?t=movie"); got != "http://indexer:9696/1/api?"+hidden {
		t.Errorf("an address became %q", got)
	}
}

func TestReplacesItsOwnSecrets(t *testing.T) {
	r := replacer([]string{"", "ab", "pass word/1", "pass"})
	if got, want := r.Replace("ab pass word/1 pass+word%2F1 pass%20word%2F1 pass"), "ab "+strings.TrimSpace(strings.Repeat(hidden+" ", 4)); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
