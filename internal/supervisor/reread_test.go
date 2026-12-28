package supervisor

import (
	"fmt"
	"testing"
	"time"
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
	}{
		"by its first part": {
			"[Grp] Signal Hill S01+OVA | Hugel (Seasons 1 + Specials)", "", unidentified, map[string]obj{"[Grp] Signal Hill S01+OVA": is(1, 3, 0, 101, 102)}, true, "",
		},
		"by the name of its folder": {
			"[Grp] The_Old.Name S01 [1080p]", "The Old Name (2016) {tvdb-2}", "Unknown Series",
			map[string]obj{"[Grp] The_Old.Name S01 [1080p]": unknown("The Old Name"), "[Grp] Signal Hill S01 [1080p]": is(1, 3, 0, 101, 102)},
			true, "",
		},
		"by another name that it gives": {
			"[Grp] Hugel S01 | Signal Hill", "", "Unknown Series", map[string]obj{"[Grp] Hugel S01": unknown("Hugel"), "[Grp] Signal Hill S01": is(1, 3, 0, 101, 102)}, true, "",
		},
		"another show": {
			"[Grp] Signal Hill Two S01", "", "Unknown Series", map[string]obj{"[Grp] Signal Hill Two S01": unknown("Signal Hill Two"), "[Grp] Signal Hill S01": is(1, 3, 0, 101, 102)}, false, whyNoStream,
		},
		"a show that Sonarr has too": {
			"[Grp] Hugel S01 | Signal Hill", "", unidentified, map[string]obj{"[Grp] Hugel S01": is(2, 3, 0, 901)}, false, whyNoStream,
		},
		"still not": {"[Grp] Signal Hill Batch", "", unidentified, nil, false, whyNoStream},
		"a bad quality": {
			"[Grp] Signal Hill S01 | Hugel", "", unidentified,
			map[string]obj{"[Grp] Signal Hill S01": is(1, 1, 0, 101, 102)},
			false,
			"The best stream was turned down: not one of the qualities you use. Try again another day.",
		},
		"a bad score": {
			"[Grp] Signal Hill S01 | Hugel", "", unidentified,
			map[string]obj{"[Grp] Signal Hill S01": is(1, 3, -1, 101, 102)},
			false,
			"The best stream was turned down: marked down by your profile: Odd. Try again another day.",
		},
	} {
		d := newDisked(t, false, true, map[int]string{101: "old", 102: "old"}, nil)
		if tt.folder != "" {
			d.titles[0]["path"] = keptIn + tt.folder
			for _, id := range []int{101, 102} {
				d.disk[fmt.Sprintf("%s%s/%d.mkv", keptIn, tt.folder, id)] = onFile{[]int{id}, "old", 1000}
			}
			d.scan()
		}
		d.finds("new", 50, nil)
		d.season = []obj{{"guid": "new", "indexerId": 1, "title": tt.title, "seeders": 50, "infoHash": "new", "protocol": "torrent", "rejections": []string{tt.against}}}
		for k, v := range tt.names {
			d.names[k] = v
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
