package supervisor

import (
	"context"
	"slices"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

var autoTrash = []scan{{"autoEmptyTrash", "0", "emptying the trash after every scan"}}

const mediaDeletion = "allowMediaDeletion"

// checkSettings keeps the other apps set up for streams. It checks on every pass, as a new library
// starts with everything on. A failure is only logged, as it must not hold up the rest.
func (s *Supervisor) checkSettings(ctx context.Context) {
	if s.cfg.Plex.Ratings != "" {
		s.useRatings(ctx, plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token))
	}
	if s.cfg.Plex.Language != "" && s.cfg.Plex.URL != "" && !s.cfg.Libraries.Empty() {
		s.useLanguage(ctx, plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token))
	}
	if s.cfg.Plex.AllowDeleting {
		s.allowDeleting(ctx, plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token))
	}
	s.checkAccount(ctx)
	s.checkRules(ctx)
	if s.cfg.Watchlist.Mode != config.Stream {
		return
	}
	if s.radarr != nil {
		s.useHardLinks(ctx, "Radarr", &s.radarr.Client)
	}
	if s.sonarr != nil {
		s.useHardLinks(ctx, "Sonarr", &s.sonarr.Client)
	}
	if len(s.cfg.Libraries.Temporary) == 0 {
		return
	}
	server := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token)
	s.checkLibraries(ctx, server)
	s.checkServer(ctx, server)
}

// ratingsSource is the setting of whose ratings a film library uses. Libraries of shows have none, as
// Plex only has TMDB's for them.
const ratingsSource = "ratingsSource"

var plexRatings = map[config.Ratings]string{config.TMDB: "themoviedb", config.IMDB: "imdb", config.RottenTomatoes: "rottentomatoes"}

// useRatings has every film library show and sort by the ratings that the user picked.
func (s *Supervisor) useRatings(ctx context.Context, server *plex.Client) {
	want := plexRatings[s.cfg.Plex.Ratings]
	libraries, err := server.Libraries(ctx)
	if err != nil {
		s.log.Error("could not check whose ratings Plex uses", "err", err)
		return
	}
	for _, l := range libraries {
		if l.Type != plex.Movie {
			continue
		}
		settings, err := server.Settings(ctx, l)
		if err != nil {
			s.log.Error("could not check whose ratings Plex uses", "library", l.Title, "err", err)
			continue
		}
		differs := func(x plex.Setting) bool { return x.ID == ratingsSource && x.Value != any(want) }
		if !slices.ContainsFunc(settings, differs) {
			continue
		}
		_ = s.act(ctx, "use ratings", "", l.Title, "refresh the library's metadata in Plex to see them on what it has already", func() error {
			if err := server.Change(ctx, l, ratingsSource, want); err != nil {
				return err
			}
			settings, err := server.Settings(ctx, l)
			if err == nil && slices.ContainsFunc(settings, differs) {
				return errStillOn
			}
			return err
		})
	}
}

// useLanguage has the libraries that supervisarr knows by name use the language that the user picked.
func (s *Supervisor) useLanguage(ctx context.Context, server *plex.Client) {
	want := s.cfg.Plex.Language
	libraries, err := server.Libraries(ctx)
	if err != nil {
		s.log.Error("could not check which language Plex uses", "err", err)
		return
	}
	for _, l := range libraries {
		ours := func(o config.Library) bool {
			return o.Name == l.Title && plexType(o.Type) == l.Type && (o.Type == config.Movies && s.radarr != nil || o.Type == config.Shows && s.sonarr != nil)
		}
		if !slices.ContainsFunc(slices.Concat(s.cfg.Libraries.Temporary, s.cfg.Libraries.Permanent), ours) || strings.EqualFold(l.Language, want) {
			continue
		}
		// One that Plex won't take isn't sent on every pass.
		if s.now().Sub(s.refused[l.Key]) < retryAfter {
			continue
		}
		if err := s.act(ctx, "use language", "", l.Title, "refresh the library's metadata in Plex to see "+want+" on what it has already", func() error {
			if err := server.SetLanguage(ctx, l, want); err != nil {
				return err
			}
			after, err := server.Libraries(ctx)
			if err == nil && !slices.ContainsFunc(after, func(x plex.Library) bool { return x.Key == l.Key && strings.EqualFold(x.Language, want) }) {
				return errStillOn
			}
			return err
		}); err != nil {
			s.refused[l.Key] = s.now()
		}
	}
}

// useHardLinks has an app link what it imports. Copying a stream would download all of it.
func (s *Supervisor) useHardLinks(ctx context.Context, name string, app *arr.Client) {
	linked, err := app.HardLinks(ctx)
	if err != nil {
		s.log.Error("could not check for hard links", "app", name, "err", err)
		return
	}
	if linked {
		return
	}
	// act logs what goes wrong.
	_ = s.act(ctx, "use hard links", "", name, "a copy would download the whole stream", func() error { return app.UseHardLinks(ctx) })
}

func (s *Supervisor) checkLibraries(ctx context.Context, server *plex.Client) {
	libraries, err := server.Libraries(ctx)
	if err != nil {
		s.log.Error("could not check what Plex scans", "err", err)
		return
	}
	for _, l := range libraries {
		streams := func(want config.Library) bool { return want.Name == l.Title && plexType(want.Type) == l.Type }
		if slices.ContainsFunc(s.cfg.Libraries.Temporary, streams) {
			s.stopLibraryScans(ctx, server, l)
		}
	}
}

func (s *Supervisor) checkServer(ctx context.Context, server *plex.Client) {
	settings, err := server.ServerSettings(ctx)
	if err != nil {
		s.log.Error("could not check the Plex server's settings", "err", err)
		return
	}
	s.stopServerScans(ctx, server, settings)
	if found := on(autoTrash, settings); len(found) > 0 {
		if s.cfg.Plex.TurnOffAutoTrash {
			s.turnOffServer(ctx, server, "keep offline titles", "a scan while the streams are offline would drop them all", found)
		} else {
			s.warnOnce("Plex empties its trash after every scan, so one while the streams are offline drops them all; set plex.turn_off_auto_trash to stop that")
		}
	}
	// Only a warning unless it was asked for, as it's a permission.
	if !s.cfg.Plex.AllowDeleting && noDeleting(settings) {
		s.warnOnce("Plex doesn't allow deleting media, so you can't delete titles there; set plex.allow_deleting to turn that on")
	}
}

// turnOffServer turns off settings for the whole server.
func (s *Supervisor) turnOffServer(ctx context.Context, server *plex.Client, action, reason string, found []scan) {
	off := map[string]string{}
	for _, x := range found {
		off[x.setting] = x.off
	}
	_ = s.act(ctx, action, "", "the whole server", reason, func() error {
		if err := server.ChangeServer(ctx, off); err != nil {
			return err
		}
		return stillOn(server.ServerSettings(ctx))(found)
	})
}

// warnOnce logs a warning the first time that it comes up, rather than on every pass.
func (s *Supervisor) warnOnce(msg string, args ...any) {
	s.mu.Lock()
	told := s.told[msg]
	s.told[msg] = true
	s.mu.Unlock()
	if !told {
		s.log.Warn(msg, args...)
	}
}
