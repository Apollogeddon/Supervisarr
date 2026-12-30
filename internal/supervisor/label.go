package supervisor

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Radarr and Sonarr score a file by the name of its release. They don't keep one with spaces, or without a group that
// they know, and forget the rest when a title moves. A file that they don't know then passes for a poor copy, so
// they're told again what their own history says that it is.

// labelsEach is how many titles are looked at in one pass. The changed ones go first, then those looked at longest ago.
const labelsEach = 20

// labelled is the last look at the files of a title.
type labelled struct {
	at     time.Time
	size   int64
	lacked string // the files that nothing is known of, so that the history isn't read for them again
}

// vague is a quality that an app falls back on when a name doesn't say what the source is.
var vague = regexp.MustCompile(`^(Unknown|SDTV|HDTV.*)?$`)

// labelFiles tells the apps what the files of some titles are, and has Better copies look again at those that are rated
// in another way than when it compared them.
func (s *Supervisor) labelFiles(ctx context.Context, lib *library) error {
	if !s.cfg.BetterCopies {
		return nil
	}
	type one struct {
		titleKey
		arr.Details
		size int64
		tags []int
	}
	var all []one
	for _, m := range lib.movies {
		if m.HasFile {
			all = append(all, one{titleKey{kindFilm, m.ID}, m.Details, m.Size, m.Tags})
		}
	}
	for _, sh := range lib.series {
		if sh.Statistics.Files > 0 {
			all = append(all, one{titleKey{kindShow, sh.ID}, sh.Details, sh.Statistics.Size, sh.Tags})
		}
	}
	there := map[titleKey]bool{}
	for _, t := range all {
		there[t.titleKey] = true
	}
	for key := range s.checked {
		if !there[key] {
			delete(s.checked, key)
		}
	}
	slices.SortStableFunc(all, func(a, b one) int {
		x, y := s.checked[a.titleKey], s.checked[b.titleKey]
		return cmp.Or(rankOf(x.size != a.size)-rankOf(y.size != b.size), x.at.Compare(y.at))
	})
	swaps, err := s.store.Replacing(ctx)
	if err != nil {
		return err
	}
	offs, err := s.store.KeepOffs(ctx)
	if err != nil {
		return err
	}
	looks, err := s.store.Better(ctx)
	if err != nil {
		return err
	}
	for _, t := range all[:min(len(all), labelsEach)] {
		ctx := forTheirs(s.forTitle(ctx, t.kind, t.Details), !managed(t.tags, map[string]int{kindFilm: lib.forMovies.Tag, kindShow: lib.forTV.Tag}[t.kind]))
		key := s.key(ctx, t.kind, t.id)
		last := s.checked[t.titleKey]
		if r, ok := swaps[key]; ok && !r.Settled() || underway(offs[key]) && offs[key].ID != 0 {
			continue // its files are on their way out
		}
		files, lacked, err := s.labelTitle(ctx, t.titleKey, t.Title, last.lacked)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.checked[t.titleKey] = labelled{s.now(), t.size, lacked}
		if err != nil {
			s.log.Warn("could not check whether its app knows what the files of a title are", "title", t.Title, "err", err)
			continue
		}
		if err := s.compareAgain(ctx, t.titleKey, files, looks); err != nil {
			return err
		}
	}
	return nil
}

// rated is how the files of a season, or of a film, are rated. It changes with their labels.
func rated(files []arr.HeldFile, season int) string {
	var out []string
	for _, f := range files {
		if f.Season == season {
			out = append(out, fmt.Sprintf("%s %d", f.Quality.Quality.Name, f.Score))
		}
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

// compareAgain drops the looks for a better copy that went by another rating.
func (s *Supervisor) compareAgain(ctx context.Context, t titleKey, files []arr.HeldFile, looks map[string]store.Better) error {
	seasons := map[int]bool{}
	for _, f := range files {
		seasons[f.Season] = true
	}
	for season := range seasons {
		key := betterOf{kind: t.kind, id: t.id, season: season}.key()
		look, ok := looks[key]
		now := rated(files, season)
		if !ok || look.Rated == now {
			continue
		}
		if look.Rated != "" {
			if err := s.store.DropBetter(ctx, key); err != nil {
				return err
			}
			continue
		}
		look.Rated = now // it's from before this was noted
		if err := s.store.SetBetter(ctx, key, look); err != nil {
			return err
		}
	}
	return nil
}

// labelTitle tells the app what it can of the files of a title, and returns the files, and which nothing is known of.
func (s *Supervisor) labelTitle(ctx context.Context, t titleKey, title, before string) (files []arr.HeldFile, lacked string, err error) {
	app := s.offApp(t.kind)
	if files, err = app.Files(ctx, t.id); err != nil {
		return nil, before, err
	}
	var bare []string
	for _, f := range files {
		if f.Name == "" {
			bare = append(bare, fmt.Sprintf("%d/%d", f.ID, f.Size))
		}
	}
	slices.Sort(bare)
	if lacked = strings.Join(bare, ","); lacked == "" || lacked == before {
		return files, lacked, nil
	}
	episodes := map[int]int{} // by the file
	var past arr.Past
	if t.kind == kindFilm {
		past, err = s.radarr.Past(ctx, t.id)
	} else {
		var all []arr.Episode
		if all, err = s.sonarr.Episodes(ctx, t.id); err != nil {
			return nil, before, err
		}
		for _, e := range all {
			episodes[e.FileID] = e.ID
		}
		past, err = s.sonarr.Past(ctx, t.id)
	}
	if err != nil {
		return nil, before, err
	}
	labels, known := map[int]arr.Label{}, map[string]arr.Parsed{}
	for _, f := range files {
		if f.Name != "" || t.kind == kindShow && episodes[f.ID] == 0 {
			continue
		}
		from := past.Source(episodes[f.ID], f)
		if from.Path == "" {
			continue
		}
		l, ok, err := s.labelFor(ctx, t, f, from.Path, past.Names(episodes[f.ID], from.Hash), known)
		if err != nil {
			return nil, before, err
		}
		if ok {
			labels[f.ID] = l
		}
	}
	if len(labels) == 0 {
		return files, lacked, nil
	}
	reason := fmt.Sprintf("%d of its files had lost the name of their release", len(labels))
	if err := s.act(ctx, "label", t.kind, title, reason, func() error { return app.Relabel(ctx, labels) }); err != nil {
		return nil, before, err
	}
	if files, err = app.Files(ctx, t.id); err != nil {
		return nil, before, err
	}
	return files, lacked, nil
}

// labelFor returns what a file is, going by its name in the download that it came from, or by the names that this was
// grabbed under when they say more. It isn't ok if that is no more than the app knows.
func (s *Supervisor) labelFor(ctx context.Context, t titleKey, f arr.HeldFile, dropped string, releases []string, known map[string]arr.Parsed) (out arr.Label, ok bool, err error) {
	parse := func(name string) (arr.Parsed, error) {
		if p, ok := known[name]; ok {
			return p, nil
		}
		p, err := s.client(t.kind).Parse(ctx, name)
		if err == nil {
			known[name] = p
		}
		return p, err
	}
	file := dropped[strings.LastIndexAny(dropped, `/\\`)+1:]
	names := []string{strings.TrimSuffix(file, path.Ext(file))}
	group := f.Group
	for _, r := range releases {
		// What comes after is another name for it.
		r, _, _ = strings.Cut(r, nameParts)
		names = append(names, r)
		if group == "" {
			p, err := parse(arr.Dotted(r))
			if err != nil {
				return out, false, err
			}
			group = p.Group
		}
	}
	best := arr.Parsed{}
	for _, name := range names {
		name = arr.Dotted(name)
		p, err := parse(name)
		if err != nil {
			return out, false, err
		}
		if p.Group == "" && group != "" {
			// The apps refuse a name without one.
			name += ".[" + group + "]"
			if p, err = parse(name); err != nil {
				return out, false, err
			}
		}
		if p.Group == "" || p.Quality.Quality.Name == "" || p.Quality.Quality.Name == "Unknown" || max(p.Movie, p.Series) != t.id {
			continue
		}
		if out.Name == "" || p.Score > best.Score {
			best, out.Name = p, name
		}
	}
	// The app already goes by the name of the file, which can say more than that of the pack it came in.
	if out.Name == "" || best.Score < f.Score || f.Group != "" && best.Score == f.Score {
		return arr.Label{}, false, nil
	}
	out.Quality, out.Group, out.Edition = f.Quality, cmp.Or(f.Group, best.Group), f.Edition
	if !vague.MatchString(best.Quality.Quality.Name) {
		out.Quality = best.Quality
	}
	return out, true, nil
}

// ratedNow is rated for what was read to compare it.
func (o copies) ratedNow(season int) string {
	var files []arr.HeldFile
	seen := map[int]bool{}
	for _, h := range o.have {
		if h.file != 0 && !seen[h.file] {
			seen[h.file] = true
			files = append(files, arr.HeldFile{Season: h.Season, Quality: h.quality, Score: h.score})
		}
	}
	return rated(files, season)
}
