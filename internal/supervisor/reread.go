package supervisor

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

// Uploaders often put other names of a show after a "|", and what those say of seasons and specials can keep Sonarr
// from telling which episodes a release has. It reads the first part well by itself.

const nameParts = " | "

var (
	folderIDs = regexp.MustCompile(`\s*[[{][^]}]*[]}]`) // as in "Show (2020) {tvdb-1}"
	// qualifiers tell shows of the same name apart: a year or a country.
	qualifiers = regexp.MustCompile(`\s*\([^)]*\)\s*$`)
	// itsSeason ends a name that is of one season, as in "Show Second Season", "Show S2" and "Show 3rd Season".
	itsSeason = regexp.MustCompile(`(?i)[\s:-]+(?:(?:the\s+)?(?:final|second|third|fourth|fifth|sixth|\d+(?:st|nd|rd|th))\s+season|season\s*\d+|s\d+)$`)
)

// rightSeason turns down the releases that Sonarr takes for another season than they are. Some seasons have a name of
// their own, and uploaders count from there: the "S02" of such a name isn't the show's second season.
func (s *Supervisor) rightSeason(ctx context.Context, releases []arr.Release, err error) ([]arr.Release, error) {
	of := slices.IndexFunc(releases, func(r arr.Release) bool { return r.Series != 0 && r.Season > 0 })
	if err != nil || of < 0 {
		return releases, err
	}
	show, err := s.sonarr.One(ctx, releases[of].Series)
	if err != nil {
		return nil, err
	}
	seasons := seasonNames(show)
	for i, r := range releases {
		if n := seasons[plain(r.Show)]; n != 0 && r.Series == show.ID && r.Season > 0 && r.Season != n {
			releases[i].Approved = false
			releases[i].Rejections = append(slices.Clone(r.Rejections), fmt.Sprintf("Named after season %d, but Sonarr takes it for season %d", n, r.Season))
		}
	}
	return releases, nil
}

// seasonNames returns the later season that each name is of, for those that don't say which themselves.
func seasonNames(show arr.Series) map[string]int {
	out, whole := map[string]int{}, namesOf(show)
	for _, n := range show.Names {
		name := plain(n.Name)
		// Sonarr can count seasons that the show doesn't have, and those say nothing here.
		has := slices.ContainsFunc(show.Seasons, func(s arr.SeasonInfo) bool { return s.Number == n.Season })
		if n.Season < 2 || !has || itsSeason.MatchString(n.Name) || slices.Contains(whole, name) {
			continue
		}
		if at, twice := out[name]; twice && at != n.Season {
			n.Season = 0 // of both
		}
		out[name] = n.Season
	}
	return out
}

// readAgain has Sonarr judge the releases that it couldn't identify by the part of their name that counts. Those that
// it still can't stay as they are.
func (s *Supervisor) readAgain(ctx context.Context, id int, releases []arr.Release) []arr.Release {
	if !slices.ContainsFunc(releases, arr.Release.Unidentified) {
		return releases
	}
	show, err := s.sonarr.One(ctx, id)
	if err != nil {
		s.log.Warn("could not read the names of releases again", "err", err)
		return releases
	}
	profiles, err := s.sonarr.Profiles(ctx)
	if err != nil {
		s.log.Warn("could not read the names of releases again", "title", show.Title, "err", err)
		return releases
	}
	screen, err := s.sonarr.Screen(ctx, id, show.Profile)
	if err != nil {
		s.log.Warn("could not read the names of releases again", "title", show.Title, "err", err)
		return releases
	}
	if screen.Terms {
		s.log.Debug("not reading the names of releases again, as Sonarr has rules for the words in them", "title", show.Title)
		return releases
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		s.log.Warn("could not read the names of releases again", "title", show.Title, "err", err)
		return releases
	}
	out := slices.Clone(releases)
	for i, r := range out {
		if !r.Unidentified() || r.Series != 0 && r.Series != id {
			continue
		}
		p, err := s.identify(ctx, show, r.Title)
		if err != nil {
			s.log.Warn("could not read the name of a release again", "title", show.Title, "release", r.Title, "err", err)
			return out
		}
		if p.Series != id || len(p.Episodes) == 0 {
			continue
		}
		minutes := 0
		for _, e := range episodes {
			if slices.Contains(p.Episodes, e.ID) {
				minutes += cmp.Or(e.Runtime, show.Runtime)
			}
		}
		r = judged(r, p, profiles, show.Profile)
		r.Rejections = append(r.Rejections, screen.Against(r, minutes)...)
		out[i] = r
	}
	return out
}

// identify has Sonarr read the first part of a release's name, by the show's own title if it goes by another there.
// What the rest says of languages and the like counts as well.
func (s *Supervisor) identify(ctx context.Context, show arr.Series, name string) (arr.Parsed, error) {
	first, rest, more := strings.Cut(name, nameParts)
	p, err := s.sonarr.Parse(ctx, first)
	if err != nil {
		return p, err
	}
	if p.Series == 0 {
		called := append([]string{p.Show}, strings.Split(rest, nameParts)...)
		if p.Show == "" || !slices.ContainsFunc(called, func(n string) bool { return slices.Contains(namesOf(show), plain(n)) }) {
			return p, nil
		}
		at := nameAt(p.Show, first)
		if at == nil {
			return p, nil
		}
		first = first[:at[0]] + show.Title + first[at[1]:]
		if p, err = s.sonarr.Parse(ctx, first); err != nil {
			return p, err
		}
	}
	if !more || p.Series != show.ID {
		return p, nil
	}
	whole, err := s.sonarr.Parse(ctx, first+nameParts+rest)
	if err == nil && whole.Series != show.ID {
		// Without the other name, if that's all that is left out.
		if at := strings.IndexAny(rest, "[("); at > 0 && slices.Contains(namesOf(show), plain(itsSeason.ReplaceAllString(strings.TrimSpace(rest[:at]), ""))) {
			whole, err = s.sonarr.Parse(ctx, first+" "+rest[at:])
		}
	}
	if err != nil || whole.Series != show.ID {
		return arr.Parsed{}, err // nobody knows what it's worth then
	}
	p.Languages, p.Score, p.Formats = whole.Languages, whole.Score, whole.Formats
	return p, nil
}

// nameAt returns where a show's name is in a release's, which may have other marks between the words. What follows the
// name stays out of it, as Sonarr can't read "Show!!S01".
func nameAt(show, release string) []int {
	words := strings.FieldsFunc(show, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) == 0 {
		return nil
	}
	end := show[strings.LastIndex(show, words[len(words)-1])+len(words[len(words)-1]):]
	for i := range words {
		words[i] = regexp.QuoteMeta(words[i])
	}
	return regexp.MustCompile(`(?i)` + strings.Join(words, `[^\pL\pN]+`) + `(?:` + regexp.QuoteMeta(strings.TrimSpace(end)) + `)?`).FindStringIndex(release)
}

// namesOf returns what a show goes by: its title, what the names of its seasons start with, and what its folder has if
// that is another name, as the title may have been that once. A folder that only lacks the year or country of the title
// could be any show of that name.
func namesOf(show arr.Series) []string {
	short := func(n string) string { return plain(qualifiers.ReplaceAllString(n, "")) }
	folder := folderIDs.ReplaceAllString(path.Base(strings.ReplaceAll(show.Path, `\`, "/")), "")
	names := []string{plain(show.Title), plain(folder)}
	if short(folder) != short(show.Title) {
		names = append(names, short(folder))
	} else if plain(folder) == short(show.Title) {
		names = names[:1]
	}
	for _, n := range show.Names {
		if name := itsSeason.ReplaceAllString(n.Name, ""); name != n.Name {
			names = append(names, plain(name))
		}
	}
	return slices.DeleteFunc(names, func(n string) bool { return n == "" })
}

// judged is a release with what Sonarr made of its name, and what the show's profile has against that.
func judged(r arr.Release, p arr.Parsed, profiles arr.Profiles, profile int) arr.Release {
	r.Reread, r.Rejections = true, nil
	r.Series, r.FullSeason, r.Score, r.Quality, r.Languages = p.Series, p.FullSeason, p.Score, p.Quality, p.Languages
	r.Group, r.Weight = p.Group, profiles.Weights(profile).Of(p.Quality)
	r.Episodes = nil
	for _, id := range p.Episodes {
		r.Episodes = append(r.Episodes, struct {
			ID int `json:"id"`
		}{id})
	}
	if !profiles.Allowed(profile)[p.Quality.Quality.ID] {
		r.Rejections = append(r.Rejections, p.Quality.Quality.Name+" is not wanted in profile")
	}
	if _, least := profiles.Scores(profile); p.Score < least {
		r.Rejections = append(r.Rejections, "Custom Formats ["+strings.Join(p.Formats, ", ")+"] have score "+strconv.Itoa(p.Score)+" below Series' profile minimum "+strconv.Itoa(least))
	}
	return r
}
