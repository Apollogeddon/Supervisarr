package config

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Manage is whether supervisarr sets the quality rules in Radarr and Sonarr.
type Manage string

// The ways to manage them. A preview only says what it would change.
const (
	ManageOff     Manage = "off"
	ManagePreview Manage = "preview"
	ManageOn      Manage = "on"
)

// Quality is how Radarr and Sonarr choose one release over another. What is left out stays as it is in them.
type Quality struct {
	Manage Manage `yaml:"manage"`
	// Upgrades is whether they replace files by themselves.
	Upgrades *bool `yaml:"upgrades"`
	// StopAt is the score that is good enough to look no further.
	StopAt *int `yaml:"stop_at"`
	// Least is the lowest score that is taken at all.
	Least *int `yaml:"least"`
	// ScoreRepacks has a repack judged by its score, rather than always taken over what it fixes.
	ScoreRepacks *bool `yaml:"score_repacks"`
	// StayDeleted has them stop looking for what you delete.
	StayDeleted *bool `yaml:"stay_deleted"`
	// Wait is how long they leave a new release for a better one to turn up, unless it scores StopAt.
	Wait *time.Duration `yaml:"wait"`
	// StreamWait is that for titles with the watchlist's tag.
	StreamWait *time.Duration `yaml:"stream_wait"`
	Radarr     AppQuality     `yaml:"radarr"`
	Sonarr     AppQuality     `yaml:"sonarr"`
	Formats    []Format       `yaml:"formats"`
}

// AppQuality is what differs between Radarr and Sonarr, as they don't have the same qualities.
type AppQuality struct {
	Profiles []Profile `yaml:"profiles"`
	// Sizes are in megabytes a minute, by quality.
	Sizes map[string]Size `yaml:"sizes"`
}

// Profile is which qualities to take. Any other isn't.
type Profile struct {
	Name string `yaml:"name"`
	// Equal are as good as each other, so the score decides between them.
	Equal Values `yaml:"equal"`
	// Better each beat those before them, whatever they score.
	Better Values `yaml:"better"`
	// Leave are never fetched, and never replaced when they're there.
	Leave Values `yaml:"leave"`
}

// Size is how big a file of a quality may be. A Max of 0 is no limit.
type Size struct {
	Min       float64 `yaml:"min"`
	Preferred float64 `yaml:"preferred"`
	Max       float64 `yaml:"max"`
}

// Format is something about a release that counts for or against it. It has to fit every kind of rule here.
type Format struct {
	Name  string `yaml:"name"`
	Score int    `yaml:"score"`
	// Title and Group are patterns, of which one has to fit, and those with Not are ones that mustn't.
	Title        Values `yaml:"title"`
	NotTitle     Values `yaml:"not_title"`
	Group        Values `yaml:"group"`
	NotGroup     Values `yaml:"not_group"`
	Languages    Values `yaml:"languages"`
	NotLanguages Values `yaml:"not_languages"`
}

func (q Quality) validate(radarr, sonarr bool) error {
	var errs []error
	check := func(ok bool, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf("quality."+format, args...))
		}
	}
	check(slices.Contains([]Manage{"", ManageOff, ManagePreview, ManageOn}, q.Manage), "manage is %q, not off, preview or on", q.Manage)
	check(q.StopAt == nil || q.Least == nil || *q.StopAt >= *q.Least, "stop_at is under least")
	for name, wait := range map[string]*time.Duration{"wait": q.Wait, "stream_wait": q.StreamWait} {
		check(wait == nil || *wait >= 0 && *wait <= 30*24*time.Hour && *wait%time.Minute == 0, "%s must be in whole minutes, up to 720h", name)
	}
	names := map[string]bool{}
	for i, f := range q.Formats {
		if f.Name == "" {
			check(false, "formats: number %d has no name", i+1)
			continue
		}
		key := strings.ToLower(f.Name)
		check(!names[key], "formats: there are two called %q", f.Name)
		names[key] = true
		check(len(f.Title)+len(f.NotTitle)+len(f.Group)+len(f.NotGroup)+len(f.Languages)+len(f.NotLanguages) > 0, "formats: %q has no rules", f.Name)
		for _, p := range slices.Concat(f.Title, f.NotTitle, f.Group, f.NotGroup) {
			check(p != "" && balanced(p), "formats: %q has a pattern that can't be read: %s", f.Name, p)
		}
		// The apps would take either as enough.
		check(len(f.NotTitle) == 0 || len(f.Title) < 2, "formats: %q can only have one title with not_title", f.Name)
		check(len(f.NotGroup) == 0 || len(f.Group) < 2, "formats: %q can only have one group with not_group", f.Name)
		check(len(f.NotLanguages) == 0 || len(f.Languages) < 2, "formats: %q can only have one language with not_languages", f.Name)
	}
	for app, a := range map[string]AppQuality{"radarr": q.Radarr, "sonarr": q.Sonarr} {
		on := map[string]bool{"radarr": radarr, "sonarr": sonarr}[app]
		check(on || len(a.Profiles) == 0 && len(a.Sizes) == 0, "%s needs %s.url", app, app)
		seen := map[string]bool{}
		for i, p := range a.Profiles {
			check(p.Name != "", "%s.profiles: number %d has no name", app, i+1)
			check(!seen[strings.ToLower(p.Name)], "%s.profiles: there are two called %q", app, p.Name)
			seen[strings.ToLower(p.Name)] = true
			check(len(p.Equal)+len(p.Better) > 0, "%s.profiles: %q takes nothing", app, p.Name)
			all := slices.Concat(p.Equal, p.Better, p.Leave)
			for j, one := range all {
				check(!slices.ContainsFunc(all[:j], func(o string) bool { return strings.EqualFold(o, one) }), "%s.profiles: %q has %s twice", app, p.Name, one)
			}
		}
		for name, s := range a.Sizes {
			check(s.Min >= 0 && s.Preferred >= 0 && s.Max >= 0 && (s.Max == 0 || s.Min <= s.Max && s.Preferred <= s.Max) && (s.Preferred == 0 || s.Min <= s.Preferred),
				"%s.sizes: those of %s aren't in order", app, name)
		}
	}
	return errors.Join(errs...)
}

// lookaround is what the apps' patterns can have and Go's can't.
var lookaround = regexp.MustCompile(`\(\?(<?[=!])`)

// balanced reports whether a pattern can be right.
func balanced(pattern string) bool {
	_, err := regexp.Compile(lookaround.ReplaceAllString(pattern, "(?:"))
	return err == nil
}
