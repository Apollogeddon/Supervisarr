package supervisor

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

// Uploaders often put other names of a show after a "|", and what those say of seasons and specials can keep Sonarr
// from telling which episodes a release has. It reads the first part well by itself.

const nameParts = " | "

var (
	folderYear = regexp.MustCompile(`\s*[([{].*$`) // and IDs, as in "Show (2020) {tvdb-1}"
	wordBreaks = regexp.MustCompile(`[^\pL\pN]+`)
)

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
		if p.Series == id && len(p.Episodes) > 0 {
			out[i] = judged(r, p, profiles, show.Profile)
		}
	}
	return out
}

// identify has Sonarr read the first part of a release's name, by the show's own title if it goes by another there.
func (s *Supervisor) identify(ctx context.Context, show arr.Series, name string) (arr.Parsed, error) {
	parts := strings.Split(name, nameParts)
	p, err := s.sonarr.Parse(ctx, parts[0])
	if err != nil || p.Series != 0 || p.Show == "" {
		return p, err
	}
	// The user's folder can still have the title that the show once had.
	known := []string{plain(show.Title), plain(folderYear.ReplaceAllString(path.Base(strings.ReplaceAll(show.Path, `\`, "/")), ""))}
	if !slices.ContainsFunc(append([]string{p.Show}, parts[1:]...), func(n string) bool { return plain(n) != "" && slices.Contains(known, plain(n)) }) {
		return p, nil
	}
	words := wordBreaks.Split(p.Show, -1)
	for i := range words {
		words[i] = regexp.QuoteMeta(words[i])
	}
	at := regexp.MustCompile(`(?i)` + strings.Join(words, `[^\pL\pN]+`)).FindStringIndex(parts[0])
	if at == nil {
		return p, nil
	}
	return s.sonarr.Parse(ctx, parts[0][:at[0]]+show.Title+parts[0][at[1]:])
}

// judged is a release with what Sonarr made of its name, and what the show's profile has against that. Sonarr didn't
// get to its other rules.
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
