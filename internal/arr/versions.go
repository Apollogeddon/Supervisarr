package arr

import (
	"slices"
	"strconv"
	"strings"
)

// Known is what is known of an app's version.
type Known int

// The zero value is of a version that can't be read, about which there's nothing to say.
const (
	Unread  Known = iota
	Tested        // by internal/integration, which has a build of the first and last
	TooOld        // from before the first
	TooNew        // from after the last
	Limited       // tested, but lacks something
)

// tested is the first and last major version of each app that the integration tests run with.
var tested = map[string][2]int{"Radarr": {6, 7}, "Sonarr": {4, 5}}

// seriesPacksFrom is the first Sonarr that knows what is in a pack of several seasons. Earlier ones read
// it as its first season.
const seriesPacksFrom = 5

// Knows returns what is known of a version of an app.
func Knows(app, version string) Known {
	major, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), ".")
	n, err := strconv.Atoi(major)
	span, ok := tested[app]
	switch {
	case err != nil || !ok:
		return Unread
	case n < span[0]:
		return TooOld
	case n > span[1]:
		return TooNew
	case app == "Sonarr" && n < seriesPacksFrom:
		return Limited
	}
	return Tested
}

// First returns the first major version of an app that is tested.
func First(app string) int { return tested[app][0] }

// Sentences returns what supervisarr looks for in the reasons that an app gives, as nothing else says why it turned
// something down. The integration tests look for each in the code of the app, so that a change is noticed. since is
// for those that only came with a later major version.
func Sentences(app string) (all []string, since map[string]int) {
	if app == "Radarr" {
		return []string{
			"Existing file ", "Release in queue ", "Quality for release in queue", "Recent grab event in history", "CDH is disabled",
			"Has same torrent hash", "Has same release name", "Movie is not monitored", "grab event in history and Quality Profile",
			"Unknown Movie", "Unable to parse release", "Not an upgrade", "Movie file already imported", "Movie has already been imported",
			"in the grabbed release",
		}, nil
	}
	since = map[string]int{
		seriesPack: seriesPacksFrom, "Season pack does not meet the upgrade criteria": seriesPacksFrom, "File is in a season ": seriesPacksFrom,
	}
	all = []string{
		"Recent grab event in history", "CDH is disabled", "Has same torrent hash", "Has same release name", "Series is not monitored",
		"Episode is not monitored", "One or more episodes is not monitored", "grab event in history and Quality Profile",
		"Unable to identify correct episode", "Unknown Series", "Not an upgrade", "Episode file already imported",
		"Episode has already been imported", "File is in a season ", "in the grabbed release", "unexpected considering the",
	}
	return slices.Concat(besideThePoint, all), since
}
