// Package supervisor decides what to fetch, and has Radarr and Sonarr do it.
package supervisor

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/logs"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

const (
	// searchBudget is how long a pass keeps starting searches, so a long backlog can't hold up
	// the watchlist.
	searchBudget = 4 * time.Minute
	// retryAfter is how long to leave something else than a search that came to nothing.
	retryAfter = 6 * time.Hour
	// newFor is how long after an episode aired releases of it still appear, so releases.retry_new goes for it.
	newFor = 48 * time.Hour
	// retryFailed is the wait after a search or grab that failed, as when an app is restarting.
	retryFailed = 15 * time.Minute
	// maxFailedGrabs is how many releases may fail to grab before a title waits for its retry.
	maxFailedGrabs = 3
	// keepDecisions is how long decisions stay in the database.
	keepDecisions = 90 * 24 * time.Hour
	// keepMetrics leaves room to look back over a year.
	keepMetrics = 400 * 24 * time.Hour
)

// Supervisor runs passes over the watchlist and the library.
type Supervisor struct {
	cfg       config.Config
	plex      *plex.Client
	radarr    *arr.Radarr   // nil when not in use
	sonarr    *arr.Sonarr   // nil when not in use
	prowlarr  *arr.Prowlarr // or nil
	torrents  *qbit.Client  // nil when not in use
	catalogue *plex.Client  // what plex.tv knows about titles
	account   *plex.Client  // the settings of the Plex account
	// accountNext is when to look at those again. Only a pass uses it.
	accountNext time.Time
	store       *store.Store
	log         *slog.Logger
	now         func() time.Time
	sleep       func(context.Context, time.Duration) error
	told        map[string]bool // what a dry run or a warning has already reported
	known       map[string]config.Details
	// shelves holds the temporary libraries by type, and is nil until they have been found.
	shelves map[string][]shelf
	// views is the latest episode that was watched of each show until viewsUntil. Only a pass uses them.
	views      map[viewKey]plex.Watched
	viewsUntil time.Time
	// leaves and viewed are what Plex last said was watched, by what the server and plex.tv call the title.
	leaves map[string]leaves
	viewed map[string]viewed
	// progress is what the log last said of each show. Only a pass uses it.
	progress map[string]string
	// searching is held by whoever searches, or waits for its turn to.
	searching chan struct{}
	// searchedAt is when the latest search ended. Only the holder of searching uses it.
	searchedAt time.Time
	// delay is that of the app being searched. Only a pass uses it.
	delay arr.Delay
	// swapped is when Swaps last ran. Only the loop that runs it and the passes uses it.
	swapped time.Time
	// unfollowed is since when the apps don't list a title that is followed, by key. Only a pass uses it.
	unfollowed map[string]time.Time
	// refused is when Plex last didn't take a language for a library, by key. Only a pass uses it.
	refused map[string]time.Time
	// checked is the last look at the files of each title. Only a pass uses it.
	checked map[titleKey]labelled
	// lookedForBetter is when the latest search for the list of better copies was. Only a pass uses it.
	lookedForBetter time.Time
	// rulesNext is when to look at the quality rules of an app again, by name. Only a pass uses it.
	rulesNext map[string]time.Time
	// gave is which apps were given the torrent client's login on supervisarr's word.
	gave map[string]bool
	// synced is when Prowlarr was last changed. Only a pass uses it.
	synced time.Time

	removing sync.Mutex           // held while titles are added and removed
	stepping sync.Mutex           // held while swaps go on
	swapLock sync.Mutex           // held to change what is saved of a swap
	offLock  sync.Mutex           // held to change what is saved of turning Keep off, and to move a title that is kept
	useLock  sync.Mutex           // held to start using a torrent, and to delete one that nothing uses
	read     map[string]readFiles // of the downloads of swaps. Only the holder of stepping uses it.
	// streams is what the searches found so far for the titles that Keep was turned off for. Only a pass uses it.
	streams map[string]*streamHunt

	siteLock   sync.Mutex // guards what Prowlarr can search, which is a long list
	sites      []arr.Site
	sitesUntil time.Time

	historyLock sync.Mutex // held while the watch history is read

	mu   sync.Mutex // guards told and the rest, which the web page uses during a pass
	last LastPass
	// history is what was watched, as of historyAt.
	history   []Viewed
	historyAt time.Time
	// health is from the latest look, which is made apart from the passes.
	health Health
	// The latest contact with Plex, which only a pass talks to.
	plexHeard contact
	// permanent is the root folder of each permanent library, by name.
	permanent map[string]string
	// found holds the titles that searches turned up, and asked those that were picked from them.
	found map[titleKey]arr.Details
	asked map[titleKey]time.Time
	hunts map[titleKey]*hunt
	// fixes is what the user did about downloads, by kind and hash.
	fixes map[string]fixing
	// rooted is every library with its folder, once those were found.
	rooted []shelf
	// onList is what the watchlist has, as far as is known.
	onList listings
	// looked holds what the files of each title are like, and opens whether an app looks into those of a shelf.
	looked map[titleKey]looked
	opens  map[shelfOf]bool
	// done is which shows that are kept the user has finished.
	done map[int]done
	// onServer is what Plex had at the latest look.
	onServer inPlex
	// late holds what is to be streamed once the client has it, by hash.
	late map[string]lateStream
	// faults is why indexers aren't in Prowlarr, by name.
	faults map[string]string
	// asking is the look at Plex that is under way, or nil.
	asking *asking
	// feedErr is why the latest try at a new feed failed.
	feedErr error
	// named holds which titles the names in watchlist.only turned out to be, and live how many are on the watchlist.
	named     map[string]map[titleKey]bool
	unsure    map[string]bool // the names that could be more than one title
	live      int
	liveKnown bool
	// full holds the kinds that the latest pass found too little free space for.
	full map[string]bool
	// pausedLock guards paused, by kind, and partly, by the key of the search.
	pausedLock sync.Mutex
	paused     map[string]pausedSet
	partly     map[string]partly
	// warned is when a warning that comes up again and again was last logged.
	warned map[string]time.Time
}

// New returns a supervisor.
func New(cfg config.Config, p *plex.Client, st *store.Store, log *slog.Logger) *Supervisor {
	s := &Supervisor{cfg: cfg, plex: p, catalogue: plex.New(plex.MetadataURL, cfg.Plex.Token), account: plex.New(plex.AccountURL, cfg.Plex.Token), store: st, log: log, now: time.Now, sleep: sleep, told: map[string]bool{}, checked: map[titleKey]labelled{}, progress: map[string]string{}, known: map[string]config.Details{}, found: map[titleKey]arr.Details{}, asked: map[titleKey]time.Time{}, named: map[string]map[titleKey]bool{}, unsure: map[string]bool{}, refused: map[string]time.Time{}, unfollowed: map[string]time.Time{}, rulesNext: map[string]time.Time{}, gave: map[string]bool{}, searching: make(chan struct{}, 1), read: map[string]readFiles{}, streams: map[string]*streamHunt{}, full: map[string]bool{}, hunts: map[titleKey]*hunt{}, fixes: map[string]fixing{}, late: map[string]lateStream{}, leaves: map[string]leaves{}, viewed: map[string]viewed{}, looked: map[titleKey]looked{}, opens: map[shelfOf]bool{}, done: map[int]done{}, paused: map[string]pausedSet{}, partly: map[string]partly{}, warned: map[string]time.Time{}}
	if _, country, ok := strings.Cut(cfg.Plex.Language, "-"); ok && len(country) == 2 {
		s.catalogue.Country = strings.ToUpper(country)
	}
	if cfg.Radarr.Enabled() {
		s.radarr = arr.NewRadarr(cfg.Radarr.URL, cfg.Radarr.APIKey)
		s.radarr.Allow = s.mayWrite
	}
	if cfg.Sonarr.Enabled() {
		s.sonarr = arr.NewSonarr(cfg.Sonarr.URL, cfg.Sonarr.APIKey)
		s.sonarr.Allow = s.mayWrite
	}
	if cfg.Prowlarr.Enabled() {
		s.prowlarr = arr.NewProwlarr(cfg.Prowlarr.URL, cfg.Prowlarr.APIKey)
		s.prowlarr.Allow = s.mayWrite
	}
	if c := cfg.Torrent; c.URL != "" {
		s.torrents = qbit.New(c.URL, c.Username, c.Password)
		s.torrents.Allow = s.mayWrite
	}
	return s
}

// Pass brings Radarr and Sonarr in line with the watchlist, then finds releases for what is
// missing. It returns an error when it couldn't see enough to act; a problem with one title is
// logged instead, and doesn't stop the rest.
func (s *Supervisor) Pass(ctx context.Context) error {
	full, err := s.pass(ctx)
	if ctx.Err() == nil {
		s.mu.Lock()
		s.last = LastPass{At: s.now(), Full: full, Err: err}
		s.mu.Unlock()
	}
	return err
}

func (s *Supervisor) pass(ctx context.Context) (full bool, err error) {
	// First, as the libraries need their folders in the apps, and whether or not plex.tv answers.
	s.setUpApps(serverWide(ctx))
	s.recheck(serverWide(ctx))
	readAt := s.now()
	items, err := s.plex.Watchlist(ctx)
	s.heard(&s.plexHeard, err)
	if err != nil {
		return false, fmt.Errorf("read the watchlist: %w", err)
	}
	if err := s.findLibraries(serverWide(ctx)); err != nil {
		return false, fmt.Errorf("find the Plex libraries: %w", err)
	}
	// Before anything is added, as Plex starts on a new title at once.
	s.checkSettings(serverWide(ctx))
	titles := s.resolve(ctx, items)
	s.log.Info("read the watchlist", "titles", len(titles))
	s.noteListed(titles, readAt)
	lib, err := s.followTitles(ctx, titles, readAt)
	if err != nil {
		return false, err
	}
	// Before anything is imported, which would be of a copy on disk.
	if err := s.streamQueued(ctx, lib); err != nil {
		s.log.Warn("could not see which torrents are to be streamed, trying again in the next pass", "err", err)
	}
	if err := s.unmonitor(ctx, lib); err != nil {
		s.log.Error("could not stop Radarr or Sonarr from fetching titles by themselves", "err", err)
	}
	// After adding, as a new show may have been watched before.
	s.followWatched(ctx, lib, titles)
	if err := s.followWatchlist(ctx, titles, lib); err != nil {
		s.log.Error("could not follow the downloads on the watchlist", "err", err)
	}
	s.logWaits(ctx, lib)
	full = lib.forMovies.full || lib.forTV.full
	s.Swaps(ctx)
	if err := s.checkQueued(ctx, lib); err != nil {
		s.log.Error("could not check the files of what is on its way", "err", err)
	}
	if err := s.swapStalled(ctx, lib); err != nil {
		s.log.Error("could not check for stalled downloads", "err", err)
	}
	if err := s.chooseQueued(ctx, lib); err != nil {
		s.log.Error("could not choose the files of the packs on their way", "err", err)
	}
	if err := s.clearPacks(ctx, lib); err != nil {
		s.log.Error("could not check for finished series packs", "err", err)
	}
	if err := s.lookForSwaps(ctx); err != nil {
		s.log.Error("could not look for copies to swap to", "err", err)
	}
	if err := s.fetch(ctx, lib); err != nil {
		return full, err
	}
	// Last, as nothing waits for them. What a file is comes first, as the other goes by it.
	if err := s.labelFiles(ctx, lib); err != nil {
		s.log.Error("could not check what the files are", "err", err)
	}
	if err := s.lookForBetter(arr.Recent(ctx)); err != nil { // by the titles that this pass began with
		s.log.Error("could not look for better copies", "err", err)
	}
	s.lookInto(ctx, lib)
	s.readDone(ctx, lib)
	return full, s.store.Prune(ctx, s.now().Add(-keepDecisions), s.now().Add(-keepMetrics))
}

// followTitles brings what Radarr and Sonarr have in line with the watchlist, and returns that.
func (s *Supervisor) followTitles(ctx context.Context, titles []title, readAt time.Time) (*library, error) {
	s.removing.Lock()
	defer s.removing.Unlock()
	lib, err := s.library(ctx, nil)
	if err != nil {
		return nil, err
	}
	s.findLive(titles, lib)
	s.mu.Lock()
	s.full[kindFilm], s.full[kindShow] = lib.forMovies.full, lib.forTV.full
	s.mu.Unlock()
	// Before anything else touches those titles.
	gone, err := s.finishRemovals(ctx, titles, readAt)
	if err != nil {
		return nil, fmt.Errorf("read which titles were removed: %w", err)
	}
	gone.drop(lib)
	titles = slices.DeleteFunc(slices.Clone(titles), gone.hides)
	// First, so that one that has left the watchlist isn't removed instead.
	if err := s.keep(ctx, lib); err != nil {
		s.log.Error("could not check for titles to keep", "err", err)
	}
	if err := s.clearStreams(ctx, lib); err != nil {
		s.log.Error("could not check for old streams of what is kept", "err", err)
	}
	if err := s.clearTorrents(ctx); err != nil {
		s.log.Warn("could not remove the downloads of deleted files yet, trying again later", "err", err)
	}
	deleted, err := s.deleted(ctx, titles, lib, gone)
	if err != nil {
		return nil, fmt.Errorf("read which titles were deleted: %w", err)
	}
	s.add(ctx, titles, lib, deleted)
	left := s.remove(ctx, titles, lib)
	if !s.cfg.DryRun {
		// Read again, for what was just added and removed, if anything was.
		if lib, err = s.library(arr.Recent(ctx), lib); err != nil {
			return nil, err
		}
		left.drop(lib)
		gone.drop(lib)
	}
	if err := s.noteKnown(ctx, titles, lib, gone); err != nil {
		return nil, fmt.Errorf("save which titles were added: %w", err)
	}
	return lib, nil
}

// act records a decision and carries it out, or only records it in a dry run, which can be of only this title. kind is empty when
// it isn't about a title.
func (s *Supervisor) act(ctx context.Context, action, kind, title, reason string, do func() error) error {
	dry := s.dry(ctx)
	if !dry && do != nil {
		if err := do(); err != nil {
			s.log.Error("could not "+action, "title", title, "err", err)
			return err
		}
	}
	if dry {
		// Nothing changed, so every pass comes to the same decisions.
		key := action + "\n" + kind + "\n" + title + "\n" + reason
		s.mu.Lock()
		told := s.told[key]
		s.told[key] = true
		s.mu.Unlock()
		if told {
			return nil
		}
	}
	err := s.store.Record(ctx, store.Decision{At: s.now(), DryRun: dry, Action: action, Kind: kind, Title: title, Reason: reason})
	logged := ctx
	if err == nil {
		logged = logs.Decided(ctx)
	}
	s.log.InfoContext(logged, action, "title", title, "reason", reason, "dry_run", dry)
	if err != nil {
		// The action itself is done, so this must not read as a failure to do it.
		s.log.Error("could not record a decision", "title", title, "err", err)
	}
	return nil
}

// place is where and how one app gets its titles.
type place struct {
	arr.Placement      // Tag is 0 until the tag exists
	full          bool // too little free space to download
}

// library is what Radarr and Sonarr have.
type library struct {
	movies           []arr.Movie
	series           []arr.Series
	forMovies, forTV place
	letGo            leftOver // those that nothing is fetched for
}

// library reads what the apps have. before is what it returned earlier in the same pass, if it did, as where titles go
// doesn't change meanwhile.
func (s *Supervisor) library(ctx context.Context, before *library) (*library, error) {
	lib := &library{}
	if before != nil {
		lib.forMovies, lib.forTV, lib.letGo = before.forMovies, before.forTV, before.letGo
	}
	var err error
	if s.radarr != nil {
		if lib.movies, err = s.radarr.Movies(ctx); err != nil {
			return nil, fmt.Errorf("radarr: %w", err)
		}
		if before == nil {
			if lib.forMovies, err = s.place(ctx, &s.radarr.Client, s.cfg.Radarr, s.shelves[config.Movies]); err != nil {
				return nil, fmt.Errorf("radarr: %w", err)
			}
		}
	}
	if s.sonarr != nil {
		if lib.series, err = s.sonarr.Series(ctx); err != nil {
			return nil, fmt.Errorf("sonarr: %w", err)
		}
		if before == nil {
			if lib.forTV, err = s.place(ctx, &s.sonarr.Client, s.cfg.Sonarr, s.shelves[config.Shows]); err != nil {
				return nil, fmt.Errorf("sonarr: %w", err)
			}
		}
	}
	return lib, nil
}

func (s *Supervisor) place(ctx context.Context, c *arr.Client, cfg config.Arr, shelves []shelf) (place, error) {
	var p place
	var err error
	if p.Tag, err = c.Tag(ctx, s.cfg.Watchlist.Tag); err != nil {
		return p, err
	}
	if p.Tag == 0 && !s.cfg.DryRun {
		if p.Tag, err = c.CreateTag(serverWide(ctx), s.cfg.Watchlist.Tag); err != nil {
			return p, err
		}
	}
	if p.Profile, err = c.QualityProfile(ctx, cfg.QualityProfile); err != nil {
		return p, err
	}
	if len(shelves) == 0 {
		root, err := c.RootFolder(ctx, cfg.RootFolder)
		p.Root, p.full = root.Path, s.isFull(root)
		return p, err
	}
	for _, l := range shelves {
		root, err := c.RootFolder(ctx, l.root)
		if err != nil {
			return p, err
		}
		p.full = s.isFull(root) || p.full
	}
	return p, nil
}

// isFull reports whether downloads must wait for free space.
func (s *Supervisor) isFull(root arr.RootFolder) bool {
	if s.cfg.Watchlist.Mode != config.Download || root.FreeSpace == nil {
		return false
	}
	free := float64(*root.FreeSpace) / 1e9
	if free >= s.cfg.Download.MinFreeSpaceGB {
		return false
	}
	s.log.Warn("not fetching: too little free space", "folder", root.Path,
		"free_gb", int(free), "min_free_space_gb", s.cfg.Download.MinFreeSpaceGB)
	return true
}

// noRoom reports whether the latest pass found too little free space for a kind of title.
func (s *Supervisor) noRoom(kind string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.full[kind]
}

// managed reports whether a title is supervisarr's.
func managed(tags []int, tag int) bool { return tag != 0 && slices.Contains(tags, tag) }
