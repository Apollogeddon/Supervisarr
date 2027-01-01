package web

import (
	"regexp"
	"strings"
)

var namePart = regexp.MustCompile(`\{[^{}]+\}`)

// exampleParts is what stands for each part of a name.
var exampleParts = map[string]string{
	"movie title": "Title", "movie cleantitle": "Title", "movie titlethe": "Title", "release year": "Year",
	"series title": "Title", "series cleantitle": "Title", "series titlethe": "Title", "series titleyear": "Title (Year)", "series cleantitleyear": "Title (Year)", "series year": "Year",
	"season:00": "01", "season:0": "1", "season": "1", "episode:00": "01", "episode:0": "1", "episode": "1", "episode title": "Name", "episode cleantitle": "Name",
	"quality full": "WEB 1080p", "quality title": "WEB 1080p",
}

// exampleName shows how a file is called by a format of Radarr or Sonarr.
func exampleName(format string) string {
	if format == "" {
		return "Left alone"
	}
	return namePart.ReplaceAllStringFunc(format, func(part string) string {
		part = strings.Trim(part, "{}")
		return or(exampleParts[strings.ToLower(part)], part)
	})
}
