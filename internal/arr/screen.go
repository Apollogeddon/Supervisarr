package arr

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

// Screen is what Sonarr has against releases beside their quality and score, for one show. It doesn't get to any of
// that for a release that it can't identify.
type Screen struct {
	// Terms reports whether it goes by words that must or mustn't be in a name, which aren't looked at here.
	Terms   bool
	blocked map[string]bool // the names of releases
	limits  map[int]limits  // by quality
}

type limits struct {
	Min *float64 `json:"minSize"` // in MB a minute, or nil for none
	Max *float64 `json:"maxSize"`
}

// Screen returns that for a show with a quality profile.
func (s *Sonarr) Screen(ctx context.Context, series, profile int) (Screen, error) {
	out := Screen{blocked: map[string]bool{}, limits: map[int]limits{}}
	var restrictions []struct {
		Enabled  bool            `json:"enabled"`
		Required json.RawMessage `json:"required"`
		Ignored  json.RawMessage `json:"ignored"`
	}
	if err := s.get(ctx, "releaseprofile", nil, &restrictions); err != nil {
		return out, err
	}
	for _, r := range restrictions {
		for _, terms := range []string{string(r.Required), string(r.Ignored)} {
			out.Terms = out.Terms || r.Enabled && terms != "" && terms != "[]" && terms != `""` && terms != "null"
		}
	}
	const all = 10000
	var page struct {
		Records []struct {
			Series int    `json:"seriesId"`
			Title  string `json:"sourceTitle"`
		} `json:"records"`
	}
	if err := s.get(ctx, "blocklist", url.Values{"page": {"1"}, "pageSize": {strconv.Itoa(all)}, "seriesIds": {strconv.Itoa(series)}}, &page); err != nil {
		return out, err
	}
	for _, r := range page.Records {
		if r.Series == series {
			out.blocked[r.Title] = true
		}
	}
	var definitions []struct {
		Quality struct {
			ID int `json:"id"`
		} `json:"quality"`
		limits
	}
	if err := s.get(ctx, "qualitydefinition", nil, &definitions); err != nil {
		return out, err
	}
	for _, d := range definitions {
		out.limits[d.Quality.ID] = d.limits
	}
	// Later versions have the limits in the profile.
	type item struct {
		Quality *struct {
			ID int `json:"id"`
		} `json:"quality"`
		limits
	}
	var profiles []struct {
		ID    int `json:"id"`
		Items []struct {
			item
			Items []item `json:"items"`
		} `json:"items"`
	}
	if err := s.get(ctx, "qualityprofile", nil, &profiles); err != nil {
		return out, err
	}
	for _, p := range profiles {
		for _, i := range p.Items {
			for _, q := range append(i.Items, i.item) {
				if p.ID == profile && q.Quality != nil && (q.Min != nil || q.Max != nil) {
					out.limits[q.Quality.ID] = q.limits
				}
			}
		}
	}
	return out, nil
}

// Against returns what Sonarr would have against a release with that many minutes in it, as it says it.
func (s Screen) Against(r Release, minutes int) []string {
	var out []string
	if s.blocked[r.Title] {
		out = append(out, "Release is blocklisted")
	}
	l := s.limits[r.Quality.Quality.ID]
	const mb = 1 << 20
	least, most := *cmp.Or(l.Min, new(float64))*mb*float64(minutes), *cmp.Or(l.Max, new(float64))*mb*float64(minutes)
	gb := func(bytes float64) string { return fmt.Sprintf("%.1f GB", bytes/(1<<30)) }
	switch size := float64(r.Size); {
	case r.Size == 0 || minutes == 0:
	case size < least:
		out = append(out, fmt.Sprintf("%s is smaller than minimum allowed %s (for %dmin)", gb(size), gb(least), minutes))
	case most > 0 && size > most:
		out = append(out, fmt.Sprintf("%s is larger than maximum allowed %s (for %dmin)", gb(size), gb(most), minutes))
	}
	return out
}
