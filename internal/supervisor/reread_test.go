package supervisor

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

const unidentified = "Unable to identify correct episode(s) using release name and scene mappings"

func TestReadsNamesThatSonarrCant(t *testing.T) {
	t.Parallel()
	is := func(show, quality, score int, episodes ...int) obj {
		all := []obj{}
		for _, id := range episodes {
			all = append(all, obj{"id": id})
		}
		return obj{
			"series": obj{"id": show}, "episodes": all, "languages": []obj{{"id": 8, "name": "Japanese"}}, "customFormatScore": score, "customFormats": []obj{{"name": "Odd"}},
			"parsedEpisodeInfo": obj{"seriesTitle": "Signal Hill", "fullSeason": true, "releaseGroup": "Grp", "quality": obj{"quality": obj{"id": quality, "name": "SDTV"}}},
		}
	}
	unknown := func(called string) obj {
		return obj{"parsedEpisodeInfo": obj{"seriesTitle": called, "fullSeason": true}}
	}
	for name, tt := range map[string]struct {
		title, folder, against string
		names                  map[string]obj
		grabbed                bool
		why                    string
		size                   int // in MB
		terms                  []obj
	}{
		"by its first part": {
			"[Grp] Signal Hill S01+OVA | Hugel (Seasons 1 + Specials)", "", unidentified, map[string]obj{"[Grp] Signal Hill S01+OVA": is(1, 3, 0, 101, 102)}, true, "", 0, nil,
		},
		"by the name of its folder": {
			"[Grp] The_Old.Name S01 [1080p]", "The Old Name (2016) {tvdb-2}", "Unknown Series",
			map[string]obj{"[Grp] The_Old.Name S01 [1080p]": unknown("The Old Name"), "[Grp] Signal Hill S01 [1080p]": is(1, 3, 0, 101, 102)},
			true, "", 0, nil,
		},
		"by another name that it gives": {
			"[Grp] Hugel S01 | Signal Hill", "", "Unknown Series", map[string]obj{"[Grp] Hugel S01": unknown("Hugel"), "[Grp] Signal Hill S01": is(1, 3, 0, 101, 102)}, true, "", 0, nil,
		},
		"by what the names of its seasons start with": {
			"[Grp] Signaal Hil S01 [1080p]", "", "Unknown Series",
			map[string]obj{"[Grp] Signaal Hil S01 [1080p]": unknown("Signaal Hil"), "[Grp] Signal Hill S01 [1080p]": is(1, 3, 0, 101, 102)},
			true, "", 0, nil,
		},
		"by a name that ends in marks": {
			"Signaal.Hil!!.S01.1080p-Grp", "", "Unknown Series",
			map[string]obj{"Signaal.Hil!!.S01.1080p-Grp": unknown("Signaal Hil!!"), "Signal Hill.S01.1080p-Grp": is(1, 3, 0, 101, 102)},
			true, "", 0, nil,
		},
		"by a name that ends in marks, before a bracket": {
			"[Grp] Signaal Hil!! (Season 1) [1080p]", "", "Unknown Series",
			map[string]obj{"[Grp] Signaal Hil!! (Season 1) [1080p]": unknown("Signaal Hil!!"), "[Grp] Signal Hill (Season 1) [1080p]": is(1, 3, 0, 101, 102)},
			true, "", 0, nil,
		},
		"without the other name, which confuses Sonarr": {
			"[Grp] Signal Hill S01 | Signaal Hil 1st Season (1080p)", "", "Unknown Series",
			map[string]obj{
				"[Grp] Signal Hill S01": is(1, 3, 0, 101, 102), "[Grp] Signal Hill S01 (1080p)": is(1, 3, 0, 101, 102),
				"[Grp] Signal Hill S01 | Signaal Hil 1st Season (1080p)": unknown("Signal Hill S01"),
			},
			true, "", 0, nil,
		},
		"not without other words": {
			"[Grp] Signal Hill S01 | Signaal Hil Doblado (1080p)", "", "Unknown Series",
			map[string]obj{
				"[Grp] Signal Hill S01": is(1, 3, 0, 101, 102), "[Grp] Signal Hill S01 (1080p)": is(1, 3, 0, 101, 102),
				"[Grp] Signal Hill S01 | Signaal Hil Doblado (1080p)": unknown("Signal Hill S01"),
			},
			false, whyNoStream, 0, nil,
		},
		"another show": {
			"[Grp] Signal Hill Two S01", "", "Unknown Series", map[string]obj{"[Grp] Signal Hill Two S01": unknown("Signal Hill Two"), "[Grp] Signal Hill S01": is(1, 3, 0, 101, 102)}, false, whyNoStream, 0, nil,
		},
		"a show that Sonarr has too": {
			"[Grp] Hugel S01 | Signal Hill", "", unidentified, map[string]obj{"[Grp] Hugel S01": is(2, 3, 0, 901)}, false, whyNoStream, 0, nil,
		},
		"still not": {"[Grp] Signal Hill Batch", "", unidentified, nil, false, whyNoStream, 0, nil},
		"a bad quality": {
			"[Grp] Signal Hill S01 | Hugel", "", unidentified,
			map[string]obj{"[Grp] Signal Hill S01": is(1, 1, 0, 101, 102)},
			false,
			"The best stream was turned down: not one of the qualities you use. Try again another day.", 0, nil,
		},
		"what the rest of the name says": {
			"[Grp] Signal Hill S01 | Doblado", "", unidentified,
			map[string]obj{"[Grp] Signal Hill S01": is(1, 3, 0, 101, 102), "[Grp] Signal Hill S01 | Doblado": is(1, 3, -5)},
			false, "The best stream was turned down: marked down by your profile: Odd. Try again another day.", 0, nil,
		},
		"a blocked one": {
			"Blocked | Signal Hill", "", unidentified,
			map[string]obj{"Blocked": is(1, 3, 0, 101, 102)},
			false,
			"The best stream was turned down: on the blocklist, as it failed before or was turned down. Try again another day.", 0, nil,
		},
		"too big": {
			"[Grp] Signal Hill S01 | Hugel", "", unidentified,
			map[string]obj{"[Grp] Signal Hill S01": is(1, 3, 0, 101, 102)},
			false,
			"The best stream was turned down: bigger than your settings allow. Try again another day.", 4100, nil,
		},
		"as big as can be": {
			"[Grp] Signal Hill S01 | Hugel", "", unidentified, map[string]obj{"[Grp] Signal Hill S01": is(1, 3, 0, 101, 102)}, true, "", 3900, nil,
		},
		"rules for words": {
			"[Grp] Signal Hill S01 | Hugel", "", unidentified,
			map[string]obj{"[Grp] Signal Hill S01": is(1, 3, 0, 101, 102)},
			false, whyNoStream, 0,
			[]obj{{"enabled": false, "ignored": []string{"x"}}, {"enabled": true, "required": []string{}, "ignored": []string{"x"}}},
		},
		"a bad score": {
			"[Grp] Signal Hill S01 | Hugel", "", unidentified,
			map[string]obj{"[Grp] Signal Hill S01": is(1, 3, -1, 101, 102)},
			false,
			"The best stream was turned down: marked down by your profile: Odd. Try again another day.", 0, nil,
		},
	} {
		d := newDisked(t, false, true, map[int]string{101: "old", 102: "old"}, nil)
		d.titles[0]["alternateTitles"] = []obj{{"title": "Signaal Hil 2nd Season", "sceneSeasonNumber": 2}}
		if tt.folder != "" {
			d.titles[0]["path"] = keptIn + tt.folder
			for _, id := range []int{101, 102} {
				d.disk[fmt.Sprintf("%s%s/%d.mkv", keptIn, tt.folder, id)] = onFile{[]int{id}, "old", 1000}
			}
			d.scan()
		}
		d.finds("new", 50, nil)
		d.season = []obj{{"guid": "new", "indexerId": 1, "title": tt.title, "seeders": 50, "infoHash": "new", "protocol": "torrent", "rejections": []string{tt.against}}}
		_, rest, more := strings.Cut(tt.title, " | ")
		for k, v := range tt.names {
			d.names[k] = v
			if whole := k + " | " + rest; more && tt.names[whole] == nil {
				d.names[whole] = v
			}
		}
		d.terms, d.blocked = tt.terms, []obj{{"seriesId": 2, "sourceTitle": tt.title}, {"seriesId": 1, "sourceTitle": "Blocked | Signal Hill"}}
		d.titles[0]["runtime"] = 20
		if tt.size != 0 {
			d.season[0]["size"] = tt.size << 20
		}
		d.gets("new", 0.5)
		var sent obj
		d.onSend = func(body obj) { sent = body }
		d.turnOff(t)
		d.goOn(3 * time.Minute)
		if got := len(d.grabs) == 1; got != tt.grabbed {
			t.Errorf("%s: grabbed %v, says %+v", name, d.grabs, d.offOf(t))
		}
		if tt.grabbed {
			quality, _ := sent["quality"].(obj)
			if languages, _ := sent["languages"].([]any); sent["shouldOverride"] != true || fmt.Sprint(sent["seriesId"], sent["episodeIds"]) != "1 [101 102]" || quality["quality"] == nil || len(languages) != 1 {
				t.Errorf("%s: sent %v", name, sent)
			}
			continue
		}
		if off := d.offOf(t); off == nil || off.Why != tt.why {
			t.Errorf("%s: says %+v", name, off)
		}
	}
}

func TestNamesOfAShow(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		title, folder string
		want          []string
	}{
		{"Signal Hill", "/tv/Signal Hill", []string{"signalhill"}},
		{"Signal Hill", "/tv/Signal Hill (2003) {tvdb-1}", []string{"signalhill", "signalhill2003"}},
		{"Signal Hill (US)", "/tv/Signal Hill (US)", []string{"signalhillus"}},
		{"Signal Hill (2003)", "/tv/Signal Hill", []string{"signalhill2003"}},
		{"Signal Hill", `D:\tv\The Old Name (2016) [tvdbid-2]`, []string{"signalhill", "theoldname", "theoldname2016"}},
		{"Signal Hill", "", []string{"signalhill"}},
	} {
		got := namesOf(arr.Series{Details: arr.Details{Title: tt.title}, Path: tt.folder})
		slices.Sort(got)
		if got = slices.Compact(got); !slices.Equal(got, tt.want) {
			t.Errorf("%s in %s goes by %q, want %q", tt.title, tt.folder, got, tt.want)
		}
	}
}

func TestTurnsDownAnotherSeason(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		called  string
		season  int
		grabbed bool
	}{
		"counted from the season's own name": {"Signal Hill: Into the Valley", 1, false},
		"the season it's named after":        {"Signal Hill: Into the Valley", 2, true},
		"no season in its name":              {"Signal Hill: Into the Valley", 0, true},
		"the show's name":                    {"Signal Hill", 1, true},
		"a name with its season in it":       {"Signal Hill S2", 1, true},
		"a season that the show hasn't got":  {"Signal Hill: The Return", 1, true},
		"a name of the whole show":           {"Signaal Hil", 1, true},
	} {
		d := newDisked(t, false, true, map[int]string{101: "old", 102: "old"}, nil)
		d.titles[0]["alternateTitles"] = []obj{
			{"title": "Signal Hill - Into the Valley", "sceneSeasonNumber": 2},
			{"title": "Signal Hill S2", "sceneSeasonNumber": 2},
			{"title": "Signal Hill: The Return", "sceneSeasonNumber": 5},
			{"title": "Signaal Hil"},
		}
		d.finds("new", 50, nil)
		d.season = []obj{with(d.season[0], obj{"mappedSeriesId": 1, "seriesTitle": tt.called, "seasonNumber": tt.season})}
		d.gets("new", 0.5)
		d.turnOff(t)
		d.goOn(3 * time.Minute)
		if got := len(d.grabs) == 1; got != tt.grabbed {
			t.Errorf("%s: grabbed %v, says %+v", name, d.grabs, d.offOf(t))
		}
	}
}

func TestNamesOfSeasons(t *testing.T) {
	t.Parallel()
	show := arr.Series{Details: arr.Details{Title: "Signal Hill", Seasons: []arr.SeasonInfo{{Number: 1}, {Number: 2}, {Number: 3}}}, Path: "/tv/Signal Hill"}
	show.Names = []arr.AltName{
		{Name: "Signaal Hil: Second Season", Season: 2},
		{Name: "Signaal Hil the Final Season", Season: 3},
		{Name: "Hugel", Season: 1},
		{Name: "Into the Valley", Season: 2},
		{Name: "Both Halves", Season: 2},
		{Name: "Both halves", Season: 3},
		{Name: "Signal Hill", Season: 3},
		{Name: "Beyond", Season: 4},
	}
	if got, want := fmt.Sprint(seasonNames(show)), "map[bothhalves:0 intothevalley:2]"; got != want {
		t.Errorf("seasons are named %s, want %s", got, want)
	}
	if got := namesOf(show); !slices.Contains(got, "signaalhil") || slices.Contains(got, "intothevalley") || slices.Contains(got, "hugel") {
		t.Errorf("goes by %q", got)
	}
}
