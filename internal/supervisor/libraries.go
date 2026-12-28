package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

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
	server := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token)
	libraries, err := server.Libraries(ctx)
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
	var rooted []shelf
	usedBy := map[string]string{}
	var missing []shelf
	var errs []error
	find := func(l config.Library) (path string, ok bool) {
		folders, inUse := roots[l.Type]
		if !inUse {
			return "", false
		}
		path, exists, err := libraryFolder(libraries, l, folders)
		if err != nil {
			errs = append(errs, err)
			return "", false
		}
		if other, taken := usedBy[path]; taken {
			errs = append(errs, fmt.Errorf("%q and %q share the folder %s", other, l.Name, path))
		}
		usedBy[path] = l.Name
		if exists {
			s.log.Info("found a library", "library", l.Name, "folder", path)
		} else {
			missing = append(missing, shelf{Library: l, root: path})
		}
		return path, true
	}
	for _, l := range s.cfg.Libraries.Temporary {
		if path, ok := find(l); ok {
			shelves[l.Type] = append(shelves[l.Type], shelf{Library: l, root: path})
			rooted = append(rooted, shelf{Library: l, root: path})
		}
	}
	permanent := map[string]string{}
	for _, l := range s.cfg.Libraries.Permanent {
		if path, ok := find(l); ok {
			permanent[l.Name] = path
			rooted = append(rooted, shelf{Library: l, root: path})
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	// Only once everything else is right, so a mistake doesn't leave half of them behind.
	for _, l := range missing {
		for _, other := range libraries {
			if other.Shows(l.root) {
				s.log.Warn("another library shows this folder too, so its titles will be in both until you remove it there",
					"folder", l.root, "library", other.Title)
			}
		}
		err := s.act(ctx, "create library", "", l.Name, "Plex has none by that name; it will show "+l.root, func() error {
			return server.CreateLibrary(ctx, l.Name, plexType(l.Type), l.root, cmp.Or(s.cfg.Plex.Language, "en-US"))
		})
		if err != nil {
			return err
		}
	}
	s.shelves = shelves
	s.mu.Lock()
	s.permanent, s.rooted = permanent, rooted
	s.mu.Unlock()
	return nil
}

func plexType(kind string) string {
	if kind == config.Shows {
		return plex.Show
	}
	return plex.Movie
}

// libraryNames lists the configured libraries, of the apps that are in use.
func (s *Supervisor) libraryNames() []string {
	var out []string
	for _, l := range slices.Concat(s.cfg.Libraries.Temporary, s.cfg.Libraries.Permanent) {
		if l.Type == config.Movies && s.radarr != nil || l.Type == config.Shows && s.sonarr != nil {
			out = append(out, l.Name)
		}
	}
	return out
}

// libraryOf names the library whose folder a title is in, or "" when none has it. Until the folders are
// known, it's the one of these that the title would go in.
func (s *Supervisor) libraryOf(kind string, d arr.Details, path string, among []config.Library) string {
	s.mu.Lock()
	rooted := s.rooted
	s.mu.Unlock()
	if rooted == nil {
		return matching(kind, d, among)
	}
	best := shelf{}
	for _, l := range rooted {
		if root := strings.TrimRight(l.root, "/"); strings.HasPrefix(path, root+"/") && len(root) >= len(best.root) {
			best = shelf{Library: l.Library, root: root}
		}
	}
	return best.Name
}

// matching names the first library that takes a title, or "" without one.
func matching(kind string, d arr.Details, among []config.Library) string {
	of := map[string]string{kindFilm: config.Movies, kindShow: config.Shows}[kind]
	last := ""
	for _, l := range among {
		if l.Type != of {
			continue
		}
		if l.Match.Matches(config.Details{Genres: d.Genres, Language: d.Language.Name, Rating: d.Certification}) {
			return l.Name
		}
		last = l.Name // takes whatever is left
	}
	return last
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

// libraryFolder returns the root folder that a library shows, or is to show if it doesn't exist.
func libraryFolder(libraries []plex.Library, want config.Library, roots []arr.RootFolder) (path string, exists bool, err error) {
	name, kind := want.Name, plexType(want.Type)
	if want.Folder != "" {
		i := slices.IndexFunc(roots, func(r arr.RootFolder) bool { return r.At(want.Folder) })
		if i < 0 {
			return "", false, fmt.Errorf("the folder of %q, %s, is not a root folder in its app", name, want.Folder)
		}
		roots = roots[i : i+1]
	}
	for _, l := range libraries {
		if l.Title != name {
			continue
		}
		if l.Type != kind {
			return "", true, fmt.Errorf("the library %q holds %ss, not %ss", name, l.Type, kind)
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
			return found[0], true, nil
		case 0:
			if want.Folder != "" {
				return "", true, fmt.Errorf("the library %q shows %v, not its folder %s", name, shown, want.Folder)
			}
			return "", true, fmt.Errorf("the library %q shows %v, none of which is a root folder in its app", name, shown)
		default:
			return "", true, fmt.Errorf("the library %q shows more than one root folder: %v", name, found)
		}
	}
	if want.Folder != "" {
		return roots[0].Path, false, nil
	}
	return "", false, fmt.Errorf("Plex has no library called %q; give it a folder to have it created", name) //nolint:staticcheck,revive // Plex is a name
}
