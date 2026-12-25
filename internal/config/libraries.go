package config

import (
	"fmt"
	"slices"
	"strings"
)

// What a library holds.
const (
	Movies = "movies"
	Shows  = "shows"
)

// Libraries names the Plex libraries that titles are sorted into. Each one's folder must be a root
// folder in Radarr or Sonarr. In each list a title goes to the first library that matches it.
type Libraries struct {
	// Temporary is where titles from the watchlist go.
	Temporary []Library `yaml:"temporary"`
	// Permanent is where titles that are kept go.
	Permanent []Library `yaml:"permanent"`
}

// Library is a Plex library, and which titles go in it.
type Library struct {
	Name  string `yaml:"name"`
	Type  string `yaml:"type"` // Movies or Shows
	Match Match  `yaml:"match"`
	// Folder is optional. With it, the library is created when Plex doesn't have it.
	Folder string `yaml:"folder"`
}

// Match picks titles by what Radarr or Sonarr know about them. Every rule that is set must hold,
// by any one of its values. One without rules matches everything.
type Match struct {
	Genre    Values `yaml:"genre"`
	Language Values `yaml:"language"`
	Rating   Values `yaml:"rating"`
}

// Details is what a title is matched on.
type Details struct {
	Genres   []string
	Language string
	Rating   string
}

// Values is one value or a list of them.
type Values []string

// UnmarshalYAML reads either form.
func (v *Values) UnmarshalYAML(unmarshal func(any) error) error {
	var one string
	if unmarshal(&one) == nil {
		*v = Values{one}
		return nil
	}
	var many []string
	err := unmarshal(&many)
	*v = many
	return err
}

func (v Values) allow(have ...string) bool {
	return len(v) == 0 || slices.ContainsFunc(have, func(h string) bool {
		return slices.ContainsFunc(v, func(want string) bool { return strings.EqualFold(h, want) })
	})
}

// Everything reports whether there are no rules.
func (m Match) Everything() bool { return len(m.Genre)+len(m.Language)+len(m.Rating) == 0 }

// Matches reports whether a title fits the rules, ignoring case.
func (m Match) Matches(d Details) bool {
	return m.Genre.allow(d.Genres...) && m.Language.allow(d.Language) && m.Rating.allow(d.Rating)
}

// Empty reports whether no library is named.
func (l Libraries) Empty() bool { return len(l.Temporary)+len(l.Permanent) == 0 }

func hasType(list []Library, kind string) bool {
	return slices.ContainsFunc(list, func(l Library) bool { return l.Type == kind })
}

func (l Libraries) validate() []error {
	var errs []error
	seen := map[string]bool{}
	for _, group := range []struct {
		key  string
		list []Library
	}{{"temporary", l.Temporary}, {"permanent", l.Permanent}} {
		rest := map[string]string{} // the library of each type that takes everything left
		for i, lib := range group.list {
			at := fmt.Sprintf("libraries.%s[%d]", group.key, i)
			switch {
			case lib.Name == "":
				errs = append(errs, fmt.Errorf("%s has no name", at))
			case seen[lib.Name]:
				errs = append(errs, fmt.Errorf("%s: %q is named twice", at, lib.Name))
			case lib.Type != Movies && lib.Type != Shows:
				errs = append(errs, fmt.Errorf("%s: the type of %q is %q, not movies or shows", at, lib.Name, lib.Type))
			case rest[lib.Type] != "":
				errs = append(errs, fmt.Errorf("%s: %q would never be used, as %q comes first and takes every title", at, lib.Name, rest[lib.Type]))
			case lib.Match.Everything():
				rest[lib.Type] = lib.Name
			}
			seen[lib.Name] = true
		}
		for _, kind := range []string{Movies, Shows} {
			if hasType(group.list, kind) && rest[kind] == "" {
				errs = append(errs, fmt.Errorf("libraries.%s needs a %s library without a match, last, for titles that fit no other", group.key, kind))
			}
		}
	}
	return errs
}
