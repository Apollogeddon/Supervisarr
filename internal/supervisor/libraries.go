package supervisor

import (
	"context"
	"errors"
	"fmt"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// shelf is a library for titles from the watchlist, and the root folder it shows.
type shelf struct {
	config.Library
	root string
}

// findLibraries finds the root folder of each configured library. It looks once, so that the Plex
// server being down later doesn't stop anything. The permanent libraries are checked too, so that
// a mistake shows up now rather than when a title is kept.
func (s *Supervisor) findLibraries(ctx context.Context) error {
	if s.shelves != nil || s.cfg.Libraries.Empty() {
		return nil
	}
	libraries, err := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token).Libraries(ctx)
	if err != nil {
		return err
	}
	// Only the types whose app is in use have an entry.
	roots := map[string][]arr.RootFolder{}
	if s.radarr != nil {
		if roots[config.Movies], err = s.radarr.RootFolders(ctx); err != nil {
			return fmt.Errorf("radarr: %w", err)
		}
	}
	if s.sonarr != nil {
		if roots[config.Shows], err = s.sonarr.RootFolders(ctx); err != nil {
			return fmt.Errorf("sonarr: %w", err)
		}
	}

	shelves := map[string][]shelf{}
	usedBy := map[string]string{}
	var errs []error
	find := func(l config.Library) (path string, ok bool) {
		folders, inUse := roots[l.Type]
		if !inUse {
			return "", false
		}
		path, err := libraryFolder(libraries, l, folders)
		if err != nil {
			errs = append(errs, err)
			return "", false
		}
		if other, taken := usedBy[path]; taken {
			errs = append(errs, fmt.Errorf("%q and %q share the folder %s", other, l.Name, path))
		}
		usedBy[path] = l.Name
		s.log.Info("found a library", "library", l.Name, "folder", path)
		return path, true
	}
	for _, l := range s.cfg.Libraries.Temporary {
		if path, ok := find(l); ok {
			shelves[l.Type] = append(shelves[l.Type], shelf{Library: l, root: path})
		}
	}
	for _, l := range s.cfg.Libraries.Permanent {
		find(l)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	s.shelves = shelves
	return nil
}

// choose returns the shelf for a title, or false when no libraries are configured for its type.
func (s *Supervisor) choose(ctx context.Context, t title) (shelf, bool, error) {
	shelves := s.shelves[config.Movies]
	if t.Type == plex.Show {
		shelves = s.shelves[config.Shows]
	}
	if len(shelves) == 0 {
		return shelf{}, false, nil
	}
	last := shelves[len(shelves)-1] // takes whatever is left, which the config is checked for
	if len(shelves) == 1 {
		return last, true, nil
	}
	details, err := s.details(ctx, t)
	if err != nil {
		return shelf{}, false, err
	}
	for _, l := range shelves {
		if l.Match.Matches(details) {
			return l, true, nil
		}
	}
	return last, true, nil
}

// details looks a title up, once, as a dry run asks again on every pass.
func (s *Supervisor) details(ctx context.Context, t title) (config.Details, error) {
	key := fmt.Sprintf("%s/%d", t.Type, t.id)
	if d, ok := s.known[key]; ok {
		return d, nil
	}
	var found arr.Details
	var err error
	if t.Type == plex.Movie {
		found, err = s.radarr.LookUp(ctx, t.id)
	} else {
		found, err = s.sonarr.LookUp(ctx, t.id)
	}
	if err != nil {
		return config.Details{}, err
	}
	d := config.Details{Genres: found.Genres, Language: found.Language.Name, Rating: found.Certification}
	s.known[key] = d
	return d, nil
}

// libraryFolder returns the root folder that a library shows.
func libraryFolder(libraries []plex.Library, want config.Library, roots []arr.RootFolder) (string, error) {
	name, kind := want.Name, plex.Movie
	if want.Type == config.Shows {
		kind = plex.Show
	}
	for _, l := range libraries {
		if l.Title != name {
			continue
		}
		if l.Type != kind {
			return "", fmt.Errorf("the library %q holds %ss, not %ss", name, l.Type, kind)
		}
		var found, shown []string
		for _, at := range l.Location {
			shown = append(shown, at.Path)
			for _, r := range roots {
				if r.At(at.Path) {
					found = append(found, r.Path)
				}
			}
		}
		switch len(found) {
		case 1:
			return found[0], nil
		case 0:
			return "", fmt.Errorf("the library %q shows %v, none of which is a root folder in its app", name, shown)
		default:
			return "", fmt.Errorf("the library %q shows more than one root folder: %v", name, found)
		}
	}
	return "", fmt.Errorf("Plex has no library called %q", name) //nolint:staticcheck,revive // Plex is a name
}
