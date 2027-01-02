package supervisor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/plex"
)

var (
	// ErrNoProwlarr means that there is no Prowlarr to ask.
	ErrNoProwlarr = errors.New("prowlarr isn't set up")
	// ErrNotManaged means that supervisarr isn't to change Prowlarr, or not yet.
	ErrNotManaged = errors.New("prowlarr.manage isn't on")
)

// setUp is a part of an app that is compared with the configuration, and set right.
type setUp struct {
	app, part string
	manage    config.Manage
	compare   func(context.Context) ([]arr.Difference, error)
	change    func(context.Context) error
}

// settles is how long Radarr and Sonarr may take to get the indexers, and their titles the tags.
const settles = time.Hour

// SetUpState is how the apps compare with the configuration.
type SetUpState struct {
	Manage config.Manage
	DryRun bool
	Apps   []AppRules
}

func isOn(m config.Manage) bool { return m == config.ManageOn || m == config.ManagePreview }

// inApps is what is set up in Radarr and Sonarr themselves.
func (s *Supervisor) inApps() (out []setUp) {
	for _, a := range s.arrs() {
		out = append(out, setUp{
			app: a.name, part: "apps", manage: s.cfg.Apps.Manage,
			compare: func(ctx context.Context) ([]arr.Difference, error) {
				return a.client.SetupDifferences(ctx, s.setupOf(ctx, a))
			},
			change: func(ctx context.Context) error { return s.setUpApp(ctx, a) },
		})
	}
	return out
}

// inProwlarr is what is set up in Prowlarr, and what its indexers are searched for in Radarr and Sonarr.
func (s *Supervisor) inProwlarr() (out []setUp) {
	if s.prowlarr == nil {
		return nil
	}
	want := s.prowlarrSetup()
	out = append(out, setUp{
		app: "Prowlarr", part: "prowlarr", manage: s.cfg.Prowlarr.Manage,
		compare: func(ctx context.Context) ([]arr.Difference, error) { return s.prowlarr.SetupDifferences(ctx, want) },
		change:  func(ctx context.Context) error { return s.prowlarr.SetUp(ctx, want) },
	})
	kinds := arr.Setup{SearchedFor: s.searchedFor()}
	for _, a := range s.arrs() {
		out = append(out, setUp{
			app: a.name, part: "prowlarr", manage: s.cfg.Prowlarr.Manage,
			compare: func(ctx context.Context) ([]arr.Difference, error) {
				astray, err := s.prowlarr.Astray(ctx, a.client)
				found, other := a.client.SetupDifferences(ctx, kinds)
				return append(astray, found...), errors.Join(err, other)
			},
			change: func(ctx context.Context) error {
				return errors.Join(s.prowlarr.Straighten(ctx, a.client), a.client.SetUp(ctx, kinds))
			},
		})
	}
	return out
}

func (s *Supervisor) setUpApp(ctx context.Context, a oneArr) error {
	want, trusted := s.setupOf(ctx, a), false
	if c := want.Client; c != nil && c.Works != nil {
		works := c.Works
		c.Works = func(ctx context.Context) bool {
			trusted = works(ctx)
			return trusted
		}
	}
	err := a.client.SetUp(ctx, want)
	if err == nil && trusted {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.gave[a.name] = true
	}
	return err
}

// loginWorks reports whether an app should be given the torrent client's login though it got in with neither, as
// supervisarr gets in with it. That is once for each app, as it may be turned down for something else.
func (s *Supervisor) loginWorks(ctx context.Context, app string) bool {
	s.mu.Lock()
	gave := s.gave[app]
	s.mu.Unlock()
	if gave || s.torrents == nil {
		return false
	}
	_, err := s.torrents.Version(ctx)
	return err == nil
}

type oneArr struct {
	name, holds string
	client      *arr.Client
}

func (s *Supervisor) arrs() (out []oneArr) {
	if s.radarr != nil {
		out = append(out, oneArr{"Radarr", config.Movies, &s.radarr.Client})
	}
	if s.sonarr != nil {
		out = append(out, oneArr{"Sonarr", config.Shows, &s.sonarr.Client})
	}
	return out
}

// setupOf returns how an app should be set up.
func (s *Supervisor) setupOf(ctx context.Context, a oneArr) arr.Setup {
	c := s.cfg
	out := arr.Setup{
		Folders: s.foldersFor(ctx, a), NewReleases: c.Apps.NewReleases, BlockPrograms: c.Apps.BlockPrograms, Region: c.Apps.Region,
		MaxSizeGB: c.Apps.MaxSizeGB, FilmDelayDays: c.Apps.FilmDelayDays, BurnedInSubtitles: c.Apps.BurnedInSubtitles,
	}
	if c.Plex.URL != "" {
		out.Plex = &arr.PlexLink{URL: c.Plex.URL, Token: c.Plex.Token}
	}
	category := c.Torrent.SonarrCategory
	out.Names = arr.Names{File: c.Apps.Names.Episode, Folder: c.Apps.Names.ShowFolder, Season: c.Apps.Names.SeasonFolder, Specials: c.Apps.Names.SpecialsFolder}
	if a.holds == config.Movies {
		category = c.Torrent.RadarrCategory
		out.Names = arr.Names{File: c.Apps.Names.Film, Folder: c.Apps.Names.FilmFolder}
	}
	if c.Torrent.URL != "" {
		out.Client = &arr.TorrentClient{URL: c.Torrent.URL, Username: c.Torrent.Username, Password: c.Torrent.Password, Category: category}
		out.Client.Works = func(ctx context.Context) bool { return s.loginWorks(ctx, a.name) }
	}
	return out
}

// foldersFor returns the folders that an app's titles go to: those in the configuration, and those that Plex shows in
// the libraries there.
func (s *Supervisor) foldersFor(ctx context.Context, a oneArr) (out []string) {
	root := s.cfg.Sonarr.RootFolder
	if a.holds == config.Movies {
		root = s.cfg.Radarr.RootFolder
	}
	if root != "" {
		out = append(out, root)
	}
	var unsaid []string
	for _, l := range slices.Concat(s.cfg.Libraries.Temporary, s.cfg.Libraries.Permanent) {
		switch {
		case l.Type != a.holds:
		case l.Folder != "":
			out = append(out, l.Folder)
		default:
			unsaid = append(unsaid, l.Name)
		}
	}
	if len(unsaid) == 0 {
		return out
	}
	libraries, err := plex.New(s.cfg.Plex.URL, s.cfg.Plex.Token).Libraries(ctx)
	if err != nil {
		s.log.Warn("could not see which folders the libraries in Plex have", "err", err)
		return out
	}
	for _, l := range libraries {
		// Which of several it is can't be told.
		if slices.Contains(unsaid, l.Title) && l.Type == plexType(a.holds) && len(l.Location) == 1 {
			out = append(out, l.Location[0].Path)
		}
	}
	return out
}

func (s *Supervisor) prowlarrSetup() arr.ProwlarrSetup {
	p := s.cfg.Prowlarr
	out := arr.ProwlarrSetup{Address: p.URL, Solver: p.Solver, SolverTimeout: p.SolverTimeout, Listed: p.Indexers != nil}
	if s.cfg.Radarr.Enabled() {
		out.Apps = append(out.Apps, arr.LinkedApp{Kind: "Radarr", URL: s.cfg.Radarr.URL, Key: s.cfg.Radarr.APIKey})
	}
	if s.cfg.Sonarr.Enabled() {
		out.Apps = append(out.Apps, arr.LinkedApp{Kind: "Sonarr", URL: s.cfg.Sonarr.URL, Key: s.cfg.Sonarr.APIKey})
	}
	for _, i := range p.Indexers {
		out.Indexers = append(out.Indexers, indexerSetup(i))
	}
	return out
}

func indexerSetup(i config.Indexer) arr.IndexerSetup {
	return arr.IndexerSetup{
		Name: i.Name, Definition: i.Site(), Address: i.Address, Solver: i.Solver, Packs: i.Searches == config.SeasonPacks, Priority: i.Priority, Off: i.Off, Settings: i.Settings,
	}
}

func (s *Supervisor) searchedFor() map[string]arr.SearchedFor {
	out := map[string]arr.SearchedFor{}
	for _, i := range s.cfg.Prowlarr.Indexers {
		out[i.Name+arr.FromProwlarr] = map[config.SearchFor]arr.SearchedFor{config.ForAnime: arr.Anime, config.ForNotAnime: arr.NotAnime}[i.For]
	}
	return out
}

// setUpApps sets up the apps around supervisarr, and says what changes. In a preview it only says so.
func (s *Supervisor) setUpApps(ctx context.Context) {
	for _, one := range slices.Concat(s.inProwlarr(), s.inApps()) {
		key := "set up " + one.part + " " + one.app
		if !isOn(one.manage) || s.now().Before(s.rulesNext[key]) {
			continue
		}
		s.rulesNext[key] = s.now().Add(rulesEvery)
		if one.app != "Prowlarr" && s.now().Sub(s.synced) < settles {
			s.rulesNext[key] = s.now() // the next pass looks again
		}
		found, err := one.compare(ctx)
		switch {
		case isAway(err):
			s.log.Warn("could not compare how an app is set up, trying again in the next check", "app", one.app, "err", err)
			s.rulesNext[key] = s.now() // as it may only be starting
		case err != nil:
			s.log.Error("could not compare how an app is set up", "app", one.app, "err", err)
		}
		if len(found) == 0 {
			s.keepFaults(one, err)
			continue
		}
		on := ctx
		if one.manage == config.ManagePreview {
			on = context.WithValue(ctx, previewKey{}, true)
		}
		failed := s.act(on, "set up", "", one.app, sum(found), func() error { return one.change(ctx) })
		s.keepFaults(one, errors.Join(err, failed))
		if failed != nil {
			s.rulesNext[key] = s.now().Add(retryAfter)
			if isAway(failed) {
				s.rulesNext[key] = s.now().Add(retryFailed)
			}
		}
		if one.app == "Prowlarr" && !s.dry(on) {
			// It adds the indexers to the others in its own time, and only then can they be told what those are for.
			s.synced = s.now()
		}
	}
}

// isAway reports whether an app couldn't be reached, or had a fault of its own, rather than turned something down.
func isAway(err error) bool {
	if _, ok := errors.AsType[*url.Error](err); ok {
		return true
	}
	status, ok := errors.AsType[*arr.StatusError](err)
	return ok && status.Code >= http.StatusInternalServerError
}

// keepFaults keeps why the indexers in the configuration aren't all in Prowlarr, for the page.
func (s *Supervisor) keepFaults(one setUp, err error) {
	if one.app != "Prowlarr" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = map[string]string{}
	for _, p := range arr.Parts(err) {
		s.faults[p.Part] = p.Err.Error()
	}
}

// SetUpState compares Radarr and Sonarr with the configuration now.
func (s *Supervisor) SetUpState(ctx context.Context) SetUpState {
	return s.compareAll(ctx, s.cfg.Apps.Manage, s.inApps())
}

// ProwlarrState compares Prowlarr with the configuration now.
func (s *Supervisor) ProwlarrState(ctx context.Context) SetUpState {
	return s.compareAll(ctx, s.cfg.Prowlarr.Manage, s.inProwlarr())
}

func (s *Supervisor) compareAll(ctx context.Context, manage config.Manage, all []setUp) SetUpState {
	out := SetUpState{Manage: manage, DryRun: s.cfg.DryRun, Apps: make([]AppRules, len(all))}
	var wg sync.WaitGroup
	for i, one := range all {
		wg.Go(func() {
			found, err := one.compare(serverWide(ctx))
			out.Apps[i] = AppRules{one.app, err, found}
		})
	}
	wg.Wait()
	return out
}

// --- Indexers ---

// SetIndexer is an indexer in the configuration or in Prowlarr.
type SetIndexer struct {
	config.Indexer
	// Listed is that the configuration has it, and There that Prowlarr does.
	Listed, There bool
	// Until is when Prowlarr tries it again after failures, or zero.
	Until time.Time
	// Fault is why it isn't in Prowlarr yet, when that was tried.
	Fault     string
	Addresses []string
}

// SetIndexers returns every indexer, those in the configuration first.
func (s *Supervisor) SetIndexers(ctx context.Context) ([]SetIndexer, error) {
	if s.prowlarr == nil {
		return nil, ErrNoProwlarr
	}
	there, err := s.prowlarr.Kept(ctx, s.cfg.Prowlarr.Solver)
	out := make([]SetIndexer, 0, len(s.cfg.Prowlarr.Indexers))
	s.mu.Lock()
	for _, i := range s.cfg.Prowlarr.Indexers {
		out = append(out, SetIndexer{Indexer: i, Listed: true, Fault: s.faults[i.Name]})
	}
	s.mu.Unlock()
	for _, k := range there {
		at := slices.IndexFunc(out, func(i SetIndexer) bool { return strings.EqualFold(i.Name, k.Name) })
		if at < 0 {
			searches := config.AllSearches
			if k.Packs {
				searches = config.SeasonPacks
			}
			at = len(out)
			out = append(out, SetIndexer{Indexer: config.Indexer{Name: k.Name, Definition: k.Definition, Address: k.Address, Searches: searches, Solver: k.Solver, Priority: k.Priority, Off: k.Off}})
		}
		out[at].There, out[at].Until, out[at].Addresses = true, k.Until, k.Addresses
		if out[at].Address == "" {
			out[at].Address = k.Address
		}
	}
	return out, err
}

// Sites returns what Prowlarr can search.
func (s *Supervisor) Sites(ctx context.Context) ([]arr.Site, error) {
	if s.prowlarr == nil {
		return nil, ErrNoProwlarr
	}
	s.siteLock.Lock()
	defer s.siteLock.Unlock()
	if s.now().Before(s.sitesUntil) {
		return s.sites, nil
	}
	all, err := s.prowlarr.Sites(ctx)
	if err == nil {
		s.sites, s.sitesUntil = all, s.now().Add(time.Hour)
	}
	return all, err
}

// TryIndexer has Prowlarr search an indexer once. Nothing is changed, but one that works is no longer paused.
func (s *Supervisor) TryIndexer(ctx context.Context, i config.Indexer) error {
	if s.prowlarr == nil {
		return ErrNoProwlarr
	}
	return s.prowlarr.Try(ctx, indexerSetup(i), s.cfg.Prowlarr.Solver)
}

// RemoveIndexer takes an indexer out of Prowlarr.
func (s *Supervisor) RemoveIndexer(ctx context.Context, name string) error {
	if s.prowlarr == nil {
		return ErrNoProwlarr
	}
	ctx = serverWide(ctx)
	switch {
	case s.dry(ctx):
		return ErrDryRun
	case s.cfg.Prowlarr.Manage != config.ManageOn:
		return ErrNotManaged
	}
	return s.act(ctx, "remove an indexer", "", name, "you asked for it", func() error {
		if err := s.prowlarr.Remove(ctx, name); err != nil {
			return fmt.Errorf("remove %s: %w", name, err)
		}
		return nil
	})
}
