package supervisor

import (
	"context"
	"errors"
	"fmt"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// findLibraries turns the configured library names into the root folders titles are added to. It
// looks once, so that the Plex server being down later doesn't stop anything. The permanent
// libraries are checked too, so that a mistake shows up now rather than when a title is kept.
func (s *Supervisor) findLibraries(ctx context.Context) error {
	if s.placed || len(s.cfg.Libraries.Names()) == 0 {
		return nil
	}
	libraries, err := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token).Libraries(ctx)
	if err != nil {
		return err
	}
	var movieRoots, showRoots []arr.RootFolder
	if s.radarr != nil {
		if movieRoots, err = s.radarr.RootFolders(ctx); err != nil {
			return fmt.Errorf("radarr: %w", err)
		}
	}
	if s.sonarr != nil {
		if showRoots, err = s.sonarr.RootFolders(ctx); err != nil {
			return fmt.Errorf("sonarr: %w", err)
		}
	}

	temporary, permanent := s.cfg.Libraries.Temporary, s.cfg.Libraries.Permanent
	movies, shows := s.cfg.Radarr.RootFolder, s.cfg.Sonarr.RootFolder
	usedBy := map[string]string{}
	var errs []error
	for _, l := range []struct {
		name, kind string
		inUse      bool
		roots      []arr.RootFolder
		folder     *string // where to put the answer, if it's needed yet
	}{
		{temporary.Movies, plex.Movie, s.radarr != nil, movieRoots, &movies},
		{temporary.Shows, plex.Show, s.sonarr != nil, showRoots, &shows},
		{permanent.Movies, plex.Movie, s.radarr != nil, movieRoots, nil},
		{permanent.Shows, plex.Show, s.sonarr != nil, showRoots, nil},
		{permanent.Anime, plex.Show, s.sonarr != nil, showRoots, nil},
	} {
		if l.name == "" || !l.inUse {
			continue
		}
		path, err := libraryFolder(libraries, l.name, l.kind, l.roots)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if other, ok := usedBy[path]; ok {
			errs = append(errs, fmt.Errorf("%q and %q share the folder %s", other, l.name, path))
		}
		usedBy[path] = l.name
		if l.folder != nil {
			*l.folder = path
		}
		s.log.Info("found a library", "library", l.name, "folder", path)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	s.cfg.Radarr.RootFolder, s.cfg.Sonarr.RootFolder, s.placed = movies, shows, true
	return nil
}

// libraryFolder returns the root folder that the library called name shows.
func libraryFolder(libraries []plex.Library, name, kind string, roots []arr.RootFolder) (string, error) {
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
