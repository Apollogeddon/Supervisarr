package supervisor

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

// Plex reads a whole file to find intros or make thumbnails. On a stream that downloads all of it,
// for every title that is added, and pushes what is being watched out of the client's cache.

// scan is something Plex reads whole files for.
type scan struct {
	setting string
	off     string // the value that turns it off, for the whole server
	name    string
}

// libraryScans can be turned off for one library.
var libraryScans = []scan{
	{setting: "enableBIFGeneration", name: "preview thumbnails"},
	{setting: "enableIntroMarkerGeneration", name: "intro detection"},
	{setting: "enableCreditsMarkerGeneration", name: "credits detection"},
	{setting: "enableAdMarkerGeneration", name: "ad detection"},
	{setting: "enableVoiceActivityGeneration", name: "voice detection"},
}

// serverScans can only be turned off for every library.
var serverScans = []scan{
	{"GenerateChapterThumbBehavior", "never", "chapter thumbnails"},
	{"LoudnessAnalysisBehavior", "never", "loudness analysis"},
	{"ButlerTaskDeepMediaAnalysis", "0", "extensive media analysis"},
}

var errStillOn = errors.New("plex accepted the change but didn't make it")

func names(scans []scan) string {
	var out []string
	for _, x := range scans {
		out = append(out, x.name)
	}
	return strings.Join(out, ", ")
}

// on returns which scans are turned on.
func on(scans []scan, settings []plex.Setting) []scan {
	return slices.DeleteFunc(slices.Clone(scans), func(x scan) bool {
		return !slices.ContainsFunc(settings, func(s plex.Setting) bool { return s.ID == x.setting && s.On() })
	})
}

// stopScans keeps Plex from reading whole files in the libraries for streams. It checks on every
// pass, as a new library starts with all of it on. A failure is only logged, as it must not hold up
// the rest.
func (s *Supervisor) stopScans(ctx context.Context) {
	if s.cfg.Watchlist.Mode != config.Stream || len(s.cfg.Libraries.Temporary) == 0 {
		return
	}
	server := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token)
	libraries, err := server.Libraries(ctx)
	if err != nil {
		s.log.Error("could not check what Plex scans", "err", err)
		return
	}
	for _, l := range libraries {
		streams := func(want config.Library) bool { return want.Name == l.Title && plexType(want.Type) == l.Type }
		if !slices.ContainsFunc(s.cfg.Libraries.Temporary, streams) {
			continue
		}
		s.stopLibraryScans(ctx, server, l)
	}
	s.stopServerScans(ctx, server)
}

func (s *Supervisor) stopLibraryScans(ctx context.Context, server *plex.Client, l plex.Library) {
	settings, err := server.Settings(ctx, l)
	if err != nil {
		s.log.Error("could not check what Plex scans", "library", l.Title, "err", err)
		return
	}
	found := on(libraryScans, settings)
	if len(found) == 0 {
		return
	}
	var ids []string
	for _, x := range found {
		ids = append(ids, x.setting)
	}
	// act logs what goes wrong.
	_ = s.act(ctx, "stop scans", "", l.Title, "turned off "+names(found), func() error {
		if err := server.TurnOff(ctx, l, ids...); err != nil {
			return err
		}
		return stillOn(server.Settings(ctx, l))(libraryScans)
	})
}

func (s *Supervisor) stopServerScans(ctx context.Context, server *plex.Client) {
	settings, err := server.ServerSettings(ctx)
	if err != nil {
		s.log.Error("could not check what Plex scans", "err", err)
		return
	}
	found := on(serverScans, settings)
	if len(found) == 0 {
		return
	}
	if !s.cfg.Plex.TurnOffAnalysis {
		if !s.toldScans {
			s.log.Warn("Plex still reads whole files for some things, which downloads streams in full; set plex.turn_off_analysis to turn them off for the whole server",
				"for", names(found))
			s.toldScans = true
		}
		return
	}
	off := map[string]string{}
	for _, x := range found {
		off[x.setting] = x.off
	}
	_ = s.act(ctx, "stop scans", "", "the whole server", "turned off "+names(found), func() error {
		if err := server.ChangeServer(ctx, off); err != nil {
			return err
		}
		return stillOn(server.ServerSettings(ctx))(serverScans)
	})
}

// stillOn checks settings that were read again after a change.
func stillOn(settings []plex.Setting, err error) func([]scan) error {
	return func(scans []scan) error {
		if err == nil && len(on(scans, settings)) > 0 {
			return errStillOn
		}
		return err
	}
}
