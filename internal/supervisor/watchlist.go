package supervisor

import (
	"context"
	"slices"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// maxRemovals is how much smaller than the library the watchlist may be before that looks like
// a bad reply from Plex rather than titles the user removed.
const maxRemovals = 10

// title is a watchlist item with the ID its app knows it by, 0 when that is unknown.
type title struct {
	plex.Item
	id int
}

// resolve finds each item's TMDB or TVDB ID, for the apps in use.
func (s *Supervisor) resolve(ctx context.Context, items []plex.Item) []title {
	var out []title
	for _, item := range items {
		if item.Type == plex.Movie && s.radarr == nil || item.Type == plex.Show && s.sonarr == nil {
			continue
		}
		if item.Type != plex.Movie && item.Type != plex.Show {
			continue
		}
		tmdb, tvdb, err := s.plexIDs(ctx, item.RatingKey)
		if err != nil {
			s.log.Error("could not read IDs from Plex", "title", item.Title, "err", err)
		}
		t := title{Item: item, id: tmdb}
		if item.Type == plex.Show {
			t.id = tvdb
		}
		out = append(out, t)
	}
	return out
}

func (s *Supervisor) plexIDs(ctx context.Context, ratingKey string) (tmdb, tvdb int, err error) {
	tmdb, tvdb, ok, err := s.store.PlexIDs(ctx, ratingKey)
	if ok || err != nil {
		return tmdb, tvdb, err
	}
	if tmdb, tvdb, err = s.plex.IDs(ctx, ratingKey); err != nil || tmdb == 0 && tvdb == 0 {
		return tmdb, tvdb, err
	}
	return tmdb, tvdb, s.store.SavePlexIDs(ctx, ratingKey, tmdb, tvdb)
}

// add adds the titles that Radarr and Sonarr don't have. One they have is left alone, tagged or
// not, so a title in the permanent library stays there. Those that were deleted there don't come back.
func (s *Supervisor) add(ctx context.Context, titles []title, lib *library, deleted map[store.TitleKey]bool) {
	have := map[string]map[int]bool{plex.Movie: {}, plex.Show: {}}
	for _, m := range lib.movies {
		have[plex.Movie][m.TMDB] = true
	}
	for _, sh := range lib.series {
		have[plex.Show][sh.TVDB] = true
	}
	for _, t := range titles {
		if t.id == 0 {
			s.log.Warn("no TMDB or TVDB ID yet", "title", t.Title, "type", t.Type)
			continue
		}
		if have[t.Type][t.id] || deleted[store.TitleKey{Kind: kindOf(t.Type), ID: t.id}] {
			continue
		}
		have[t.Type][t.id] = true
		to := lib.forMovies.Placement
		if t.Type == plex.Show {
			to = lib.forTV.Placement
		}
		reason := "on the watchlist"
		on, ok, err := s.choose(ctx, t)
		if err != nil {
			s.log.Error("could not look up which library a title goes in", "title", t.Title, "err", err)
			continue
		}
		if ok {
			to.Root = on.root
			reason += "; goes in " + on.Name
		}
		// Errors are logged by act, and the next pass tries again.
		kind := kindOf(t.Type)
		ctx := s.forID(ctx, kind, t.id, t.Title)
		_ = s.act(ctx, "add "+t.Type, kind, t.Title, reason, func() error {
			if t.Type == plex.Movie {
				return s.radarr.AddMovie(ctx, t.id, t.Title, t.Year, to)
			}
			return s.sonarr.AddSeries(ctx, t.id, to)
		})
	}
}

// tagged is a title with the tag, as remove sees it.
type tagged struct {
	arr.Details
	kind  string
	id    int
	files bool
	letGo bool // before this pass
}

// remove lets go of titles that left the watchlist. One without files leaves Radarr or Sonarr, and lib, so that a dry
// run doesn't go on to fetch it. One with files stays, and lib notes that nothing is to be fetched for it. It returns
// those that are only gone in a dry run, and so still there when the apps are read again.
func (s *Supervisor) remove(ctx context.Context, titles []title, lib *library) (dry leftOver) {
	wanted := map[string]map[int]bool{plex.Movie: {}, plex.Show: {}}
	for _, t := range titles {
		if t.id == 0 {
			s.log.Warn("not removing anything: a title on the watchlist has no ID, so it would look removed", "title", t.Title)
			return nil
		}
		wanted[t.Type][t.id] = true
	}

	all, err := s.tagged(ctx, lib)
	if err != nil {
		s.log.Error("not removing anything: could not see what was let go before", "err", err)
		return nil
	}
	lib.letGo = leftOver{}
	tracked := 0
	for _, t := range all {
		if !t.letGo {
			tracked++
		} else if t.files {
			lib.letGo[titleKey{t.kind, t.id}] = true // whatever is doubtful below
		}
	}
	if tracked > 0 && len(titles) == 0 || tracked-len(titles) > maxRemovals {
		s.log.Warn("not removing anything: the watchlist is suspiciously short", "watchlist", len(titles), "managed", tracked)
		return nil
	}

	offs, err := s.seeKeepOffs(ctx, func(kind string, id int) bool { return wanted[plexTypeOf(kind)][id] })
	if err != nil {
		s.log.Error("not removing anything: could not see what is on its way to being a stream", "err", err)
		return nil
	}
	// One that is kept is only out of supervisarr's hands once its copy is saved.
	savings, err := s.store.Savings(ctx)
	if err != nil {
		s.log.Error("not removing anything: could not see what is being saved", "err", err)
		return nil
	}
	for _, r := range savings {
		if r.Active() {
			offs[titleKey{r.Kind, r.ID}] = true
		}
	}

	gone, dry := leftOver{}, leftOver{}
	for _, t := range all {
		key, ctx := titleKey{t.kind, t.id}, s.forTitle(ctx, t.kind, t.Details)
		on := wanted[plexTypeOf(t.kind)][appID(t.kind, t.Details)]
		switch {
		case on && t.letGo:
			// Errors are logged by act, and the next pass tries again.
			if s.act(ctx, "go on with", t.kind, t.Title, "on the watchlist again", func() error {
				return s.store.ForgetSearches(ctx, s.letGoKey(ctx, t.kind, t.id))
			}) == nil {
				delete(lib.letGo, key)
			}
		case on || offs[key]:
		case !t.files:
			gone[key], dry[key] = true, s.dry(ctx)
			_ = s.act(ctx, "remove "+plexTypeOf(t.kind), t.kind, t.Title, "no longer on the watchlist", func() error { return s.leave(ctx, t) })
		case t.letGo:
			if err := s.noteLetGo(ctx, t.kind, t.id); err != nil {
				s.log.Warn("could not note that a title is let go, trying again in the next pass", "title", t.Title, "err", err)
			}
		default:
			lib.letGo[key] = true
			_ = s.act(ctx, "let go", t.kind, t.Title, "no longer on the watchlist; files kept", func() error {
				if err := s.forgetKnown(ctx, t); err != nil {
					return err
				}
				return s.noteLetGo(ctx, t.kind, t.id)
			})
		}
	}
	gone.drop(lib)
	return dry
}

// tagged returns the titles in lib with the tag.
func (s *Supervisor) tagged(ctx context.Context, lib *library) ([]tagged, error) {
	var out []tagged
	for _, m := range lib.movies {
		if managed(m.Tags, lib.forMovies.Tag) {
			out = append(out, tagged{Details: m.Details, kind: kindFilm, id: m.ID, files: m.HasFile})
		}
	}
	for _, sh := range lib.series {
		if managed(sh.Tags, lib.forTV.Tag) {
			out = append(out, tagged{Details: sh.Details, kind: kindShow, id: sh.ID, files: sh.Statistics.Files > 0})
		}
	}
	for i, t := range out {
		var err error
		if out[i].letGo, err = s.isLetGo(s.forTitle(ctx, t.kind, t.Details), t.kind, t.id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// leave takes a title out of its app.
func (s *Supervisor) leave(ctx context.Context, t tagged) error {
	// First, or putting it back on the watchlist soon wouldn't add it.
	if err := s.forgetKnown(ctx, t); err != nil {
		return err
	}
	if err := s.store.ForgetSearches(ctx, s.letGoKey(ctx, t.kind, t.id)); err != nil {
		return err
	}
	if t.kind == kindFilm {
		return s.radarr.RemoveMovie(ctx, t.id)
	}
	return s.sonarr.RemoveSeries(ctx, t.id)
}

func (s *Supervisor) forgetKnown(ctx context.Context, t tagged) error {
	return s.store.ForgetKnown(ctx, store.TitleKey{Kind: t.kind, ID: appID(t.kind, t.Details)})
}

// leftOver is titles that left the watchlist, by the IDs that the apps have them under.
type leftOver map[titleKey]bool

func (l leftOver) drop(lib *library) {
	lib.movies = slices.DeleteFunc(lib.movies, func(m arr.Movie) bool { return l[titleKey{kindFilm, m.ID}] })
	lib.series = slices.DeleteFunc(lib.series, func(sh arr.Series) bool { return l[titleKey{kindShow, sh.ID}] })
}
