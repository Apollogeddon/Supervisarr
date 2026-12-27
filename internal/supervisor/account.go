package supervisor

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// checkAccountEvery is how often the account's settings are looked at, as they hardly ever change.
const checkAccountEvery = 24 * time.Hour

// yourAccount is what a change to the account is about, where others have a title.
const yourAccount = "your Plex account"

func noDeleting(settings []plex.Setting) bool {
	return slices.ContainsFunc(settings, func(x plex.Setting) bool { return x.ID == mediaDeletion && !x.On() })
}

// allowDeleting has the server let the user delete titles, which is how one is thrown away.
func (s *Supervisor) allowDeleting(ctx context.Context, server *plex.Client) {
	settings, err := server.ServerSettings(ctx)
	if err != nil {
		s.log.Error("could not check whether Plex allows deleting", "err", err)
		return
	}
	if !noDeleting(settings) {
		return
	}
	_ = s.act(ctx, "allow deleting", "", "the whole server", "so that you can delete titles in Plex", func() error {
		if err := server.ChangeServer(ctx, map[string]string{mediaDeletion: "1"}); err != nil {
			return err
		}
		settings, err := server.ServerSettings(ctx)
		if err == nil && noDeleting(settings) {
			return errStillOn
		}
		return err
	})
}

// checkAccount sets what Plex shows besides the libraries.
func (s *Supervisor) checkAccount(ctx context.Context) {
	if !s.cfg.Plex.Discover && !s.cfg.Plex.HideChannels || s.now().Before(s.accountNext) {
		return
	}
	s.accountNext = s.now().Add(retryAfter)
	sources, id, err := s.account.Sources(ctx)
	if err != nil {
		s.log.Error("could not check what your Plex account shows", "err", err)
		return
	}
	if s.cfg.Plex.Discover {
		err = s.setSources(ctx, id, sources, "show discover", "so that you can find titles there for your watchlist", plex.SourceOn, plex.DiscoverSource, plex.SearchSource)
		if sources[plex.HistorySource] == plex.SourceOff {
			s.warnOnce("Plex doesn't keep your watch history with your account, so what it suggests doesn't go by that; syncing watch state and ratings, in your account settings, turns that on")
		}
	}
	if s.cfg.Plex.HideChannels {
		err = errors.Join(err, s.setSources(ctx, id, sources, "hide channels", "leaves your own libraries and Discover", plex.SourceOff, plex.FreeSource, plex.LiveSource))
	}
	if err == nil {
		s.accountNext = s.now().Add(checkAccountEvery)
	}
}

// setSources sets those sources that are set to something else. act logs what goes wrong.
func (s *Supervisor) setSources(ctx context.Context, id string, sources map[string]string, action, reason, to string, names ...string) error {
	// On is anything but off, as one that is only off for managed users is on for the owner.
	wrong := func(is map[string]string) []string {
		return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return (is[name] == plex.SourceOff) == (to == plex.SourceOff) })
	}
	found := wrong(sources)
	if len(found) == 0 {
		return nil
	}
	return s.act(ctx, action, "", yourAccount, reason, func() error {
		for _, name := range found {
			if err := s.account.SetSource(ctx, id, name, to); err != nil {
				return err
			}
		}
		after, _, err := s.account.Sources(ctx)
		if err == nil && len(wrong(after)) > 0 {
			return errStillOn
		}
		return err
	})
}
