package supervisor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/lang"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// recentDecisions is how many decisions are read to explain titles.
const recentDecisions = 1000

// usualOver is how far back Status looks for how long titles usually take.
const usualOver = 30 * 24 * time.Hour

// ErrUnknownTitle means that a title isn't one supervisarr manages.
var ErrUnknownTitle = errors.New("not a title supervisarr manages")

// State is where a title or episode is up to.
type State string

// The states. Later is an episode that isn't wanted yet, and Past one from before where the user is up to.
const (
	Looking  State = "looking"
	Coming   State = "coming"
	Ready    State = "ready"
	Unaired  State = "unaired"
	Deleted  State = "deleted"
	Later    State = "later"
	Past     State = "past"
	Stuck    State = "stuck"   // downloaded, but its app can't import it
	Skipped  State = "skipped" // of a title that its app looks after, but doesn't fetch this of
	kindFilm       = "movie"
	kindShow       = "series"
)

// LastPass is how the latest pass went. At is zero before the first one ends.
type LastPass struct {
	At   time.Time
	Full bool // too little free space to download
	Err  error
}

// Season is the episodes of a season, in order.
type Season struct {
	Number   int
	Episodes []Episode
}

// Episode is an episode of a season. Aired is nil when there's no date for it yet.
type Episode struct {
	ID     int
	Number int
	Title  string
	State  State
	Aired  *time.Time
	Seen   bool // watched, or marked as watched
	File   int  // the ID of its file, or 0. Only Details and Kept know it, and what follows.
	Size   int64
	From   string          // the torrent that the file is from, while the client has that
	Blank  Blank           // what is missing from the file
	Lacks  []lang.Language // that it lacks and other episodes have
}

// TitleStatus is a managed title.
type TitleStatus struct {
	Kind    string // movie or series
	ID      int
	Title   string
	State   State
	Seasons []Season // of a show, with the episodes that are still to air
	Reason  string   // why the last search came to nothing
	// TurnedDown is the most common reason for turning releases down in that search.
	TurnedDown string
	Next       time.Time
	// Since is when it could first have been found: for a show, its oldest missing episode.
	Since   time.Time
	Quality string // of a movie's file
	Runtime int    // of a movie, in minutes
	// Download is how far everything on its way is, together.
	Download arr.Download
	Grab     *store.Grab // the latest, if one was recorded
	Upcoming *Upcoming
	// Arrived is about when the latest of it could be watched, or zero when nobody knows.
	Arrived time.Time
	// Watched is the latest episode that the user watched, or nil.
	Watched  *store.Place
	Seen     bool        // whether a film was watched, or marked as watched
	From     store.Place // where the user is up to, watched or picked
	CanStart bool        // whether the user can pick which episode to start from
	Library  string      // the one that it's in, or ""
	KeepsIn  string      // the permanent library it would go in, or ""
	Keeping  bool        // the user asked to keep it, and nothing has been downloaded for good yet
	NotLive  bool        // whether it is one that watchlist.only leaves out
	// NoIndexer means that it's being looked for while no indexer of its app works.
	NoIndexer bool
	Added     time.Time
	About     arr.Details
	OnDisk    int64 // what its files take, as its app sees them
	Listing   Listing
	LetGo     bool     // it left the watchlist, and nothing more is fetched for it
	Lacks     []Speaks // the languages by season, as far as they were read
	Blank     Blank    // what is missing from a file that wasn't watched
}

// Upcoming is the next movie release or episode. Season and Episode are 0 for a movie.
type Upcoming struct {
	At              time.Time
	Season, Episode int
}

// Count returns how many episodes are in a state.
func (t TitleStatus) Count(state State) int {
	n := 0
	for _, season := range t.Seasons {
		for _, e := range season.Episodes {
			if e.State == state {
				n++
			}
		}
	}
	return n
}

// Has reports whether the title, or any episode of it, is ready, on its way or being looked for. In
// the other states it's the title as a whole that counts.
func (t TitleStatus) Has(state State) bool {
	switch state {
	case Ready, Coming, Looking:
		return t.State == state || t.Count(state) > 0
	}
	return t.State == state
}

// Aired returns the seasons with only the episodes that have aired.
func (t TitleStatus) Aired() []Season {
	var out []Season
	for _, season := range t.Seasons {
		var aired []Episode
		for _, e := range season.Episodes {
			if e.State != Unaired {
				aired = append(aired, e)
			}
		}
		if len(aired) > 0 {
			out = append(out, Season{season.Number, aired})
		}
	}
	return out
}

// CanGetAgain reports whether the title has something the user deleted.
func (t TitleStatus) CanGetAgain() bool { return t.State == Deleted || t.Count(Deleted) > 0 }

// CanSwap reports whether the title has a file or a download.
func (t TitleStatus) CanSwap() bool {
	return t.Has(Ready) || t.Has(Coming)
}

// CanSearch reports whether the title is waiting for a search.
func (t TitleStatus) CanSearch() bool { return t.Has(Looking) }

// Status is what the web page shows.
type Status struct {
	Follow  config.Follow // watchlist.follow
	DryRun  bool
	Streams bool // whether titles are streamed, and not downloaded
	Limits  Limits
	Last    LastPass
	Titles  []TitleStatus // newest first
	// Libraries are the names of those in the configuration.
	Libraries []string
	Problems  []error // apps that could not be read
	// Connections is how each app that supervisarr uses is doing.
	Connections []Connection
	Health      Health
	// Usual is the median time that recent titles took to arrive, or 0 without any.
	Usual time.Duration
}

// Status reads where every managed title is up to. It's safe to call during a pass.
func (s *Supervisor) Status(ctx context.Context) (Status, error) {
	s.mu.Lock()
	out := Status{Follow: s.cfg.Watchlist.Follow, DryRun: s.cfg.DryRun, Streams: s.cfg.Watchlist.Mode == config.Stream, Last: s.last, Health: s.health}
	s.mu.Unlock()
	out.Health.Refused = slices.DeleteFunc(slices.Clone(out.Health.Refused), func(r Refused) bool { return s.dealtWith(r.Kind, r.Hash, out.Health.At) })
	out.Limits, out.Libraries = s.limits(), s.libraryNames()
	connections := make(chan []Connection, 1)
	go func() { connections <- s.connections(ctx) }()
	decisions, err := s.Decisions(ctx, recentDecisions)
	if err != nil {
		return out, err
	}
	why := waitReasons(decisions)
	if s.radarr != nil {
		movies, err := s.managedMovies(ctx)
		var of []TitleStatus
		if err == nil {
			of, err = s.movieStatuses(ctx, why, movies)
		}
		if err != nil {
			out.Problems = append(out.Problems, fmt.Errorf("radarr: %w", err))
		}
		out.Titles = append(out.Titles, of...)
	}
	if s.sonarr != nil {
		shows, err := s.managedShows(ctx)
		var of []TitleStatus
		if err == nil {
			of, err = s.showStatuses(ctx, why, shows)
		}
		if err != nil {
			out.Problems = append(out.Problems, fmt.Errorf("sonarr: %w", err))
		}
		out.Titles = append(out.Titles, of...)
	}
	slices.SortStableFunc(out.Titles, func(a, b TitleStatus) int { return b.Added.Compare(a.Added) })
	out.Connections = <-connections
	if err := s.addRecords(ctx, &out); err != nil {
		return out, err
	}
	for i := range out.Titles {
		out.Titles[i].About = s.asPlexShows(ctx, out.Titles[i].Kind, out.Titles[i].About)
	}
	return out, nil
}

// Details is everything about one title.
type Details struct {
	TitleStatus
	DryRun  bool
	Kept    bool             // Radarr or Sonarr has it for good, and supervisarr leaves it alone
	Streams bool             // whether files are streams, which stay until there is a copy to keep
	Room    Room             // what keeping it takes
	Took    time.Duration    // until it could first be watched, or 0 if that wasn't recorded
	History []store.Decision // newest first
	Swap    *SwapState       // nil without a swap
	Size    int64            // of the files of a title that is kept
	Idle    bool             // its app doesn't look for it
	Waiting []Waiting        // its downloads that are on their way, or can't be imported
	Without int              // how many episodes Sonarr is to have of it and hasn't, as the list counts them
	Missing int              // how much of a title that is kept getting it again would look for
	Follow  *store.Follow    // nil when it isn't followed for being on the watchlist
	Off     *Off             // how turning Keep off goes, or nil
	Saves   bool             // whether keeping it can keep the copy that is there
	Saving  *Saving          // how that goes, or nil
	Frees   bool             // whether turning it off removes the download too
	// Previewed is set for one that would be followed, while watchlist.follow is only a preview.
	Previewed bool
	Removing  bool     // the user removed it, and it goes at the next pass
	Wants     *Wants   // what Sonarr is to have of a show that it looks after
	Speaks    []Speaks // the languages by season, when some are wanted
	Specials  Specials
	Following config.Follow // watchlist.follow
	Leaves    bool          // the title leaves its app when all of its files are removed
}

// Specials are the episodes of a show that no season has, and which have a file.
type Specials struct {
	Files int
	Size  int64
}

// Details reads where one title is up to and what was done about it.
func (s *Supervisor) Details(ctx context.Context, kind string, id int) (Details, error) {
	out := Details{Following: s.cfg.Watchlist.Follow, DryRun: s.cfg.DryRun, Streams: s.cfg.Watchlist.Mode == config.Stream}
	if id <= 0 {
		return out, ErrUnknownTitle
	}
	decisions, err := s.Decisions(ctx, recentDecisions)
	if err != nil {
		return out, err
	}
	why := waitReasons(decisions)
	all, err := s.readTitles(ctx, kind)
	if err != nil {
		return out, err
	}
	var found []TitleStatus
	if kind == kindFilm {
		found, err = s.movieStatuses(ctx, why, slices.DeleteFunc(slices.Clone(all.movies), func(m arr.Movie) bool { return m.ID != id || !managed(m.Tags, all.tag[kind]) }))
	} else {
		found, err = s.showStatuses(ctx, why, slices.DeleteFunc(slices.Clone(all.series), func(sh arr.Series) bool { return sh.ID != id || !managed(sh.Tags, all.tag[kind]) }))
	}
	if err != nil {
		return out, err
	}
	if len(found) == 0 {
		return out, ErrUnknownTitle
	}
	st := Status{Titles: found}
	if err := s.addRecords(ctx, &st); err != nil {
		return out, err
	}
	out.TitleStatus = st.Titles[0]
	ctx = s.forTitle(ctx, kind, out.About)
	if out.Removing, err = s.beingRemoved(ctx, kind, id); err != nil {
		return out, err
	}
	waits, err := s.store.Waits(ctx)
	if err != nil {
		return out, err
	}
	if w := waits[s.key(ctx, kind, id)]; !w.Ready.IsZero() {
		out.Took = w.Ready.Sub(w.Since)
	}
	if out.Swap, err = s.swapState(ctx, kind, id); err != nil {
		return out, err
	}
	if out.Off, err = s.offState(ctx, kind, id); err != nil {
		return out, err
	}
	out.Saves = s.saves() && out.OnDisk > 0
	out.Leaves = out.Listing == OffList
	t := out.TitleStatus
	parts := []func() error{
		func() (err error) { out.Saving, err = s.savingState(ctx, kind, id); return err },
		func() (err error) { out.Waiting, err = s.stuck(ctx, t); return err },
		func() error { out.About = s.asPlexShows(ctx, kind, t.About); return nil },
	}
	if t.KeepsIn != "" {
		parts = append(parts, func() error { out.Room = s.roomFor(ctx, all, t); return nil })
	}
	if t.OnDisk > 0 {
		parts = append(parts, func() error { out.Speaks = s.speaks(ctx, kind, id, t.About); return nil })
	}
	if err := together(len(parts), func(i int) error { return parts[i]() }); err != nil {
		return out, err
	}
	out.Blank = ""
	if t.OnDisk > 0 { // not with the others, which read the episodes that it changes
		if err := s.addFiles(ctx, &out, false); err != nil {
			return out, err
		}
	}
	out.History, err = s.store.DecisionsAbout(ctx, kind, out.Title, recentDecisions)
	return out, err
}

// stuck returns the downloads for one of supervisarr's titles that can't be imported. A swap sees to its own.
func (s *Supervisor) stuck(ctx context.Context, t TitleStatus) ([]Waiting, error) {
	if !t.Has(Coming) {
		return nil, nil
	}
	swapping, err := s.inSwap(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.waitingFor(ctx, t.Kind, t.ID, nil)
	return slices.DeleteFunc(all, func(w Waiting) bool { return !w.Refused || swapping[strings.ToLower(w.Hash)] }), err
}

// addRecords fills in what only the database knows.
func (s *Supervisor) addRecords(ctx context.Context, st *Status) error {
	keeps, err := s.store.Keeps(ctx)
	if err != nil {
		return err
	}
	grabs, err := s.store.LatestGrabs(ctx)
	if err != nil {
		return err
	}
	searches, err := s.store.LatestRejections(ctx)
	if err != nil {
		return err
	}
	waits, err := s.store.Waits(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	health := s.health
	s.mu.Unlock()
	for i := range st.Titles {
		t := &st.Titles[i]
		t.NoIndexer = t.CanSearch() && !health.Searchable(map[string]string{kindFilm: "Radarr", kindShow: "Sonarr"}[t.Kind])
		ctx := s.forTitle(ctx, t.Kind, t.About)
		t.NotLive = s.leftOut(ctx)
		t.Listing, t.Lacks, t.Blank = s.listing(ctx, t.Kind, t.About), s.lackingNow(t.Kind, t.ID), s.blankNow(t.Kind, t.ID)
		_, t.Keeping = keeps[s.key(ctx, t.Kind, t.ID)]
		key := store.TitleKey{Kind: t.Kind, ID: t.ID}
		if g, ok := grabs[key]; ok {
			t.Grab = &g
		}
		if ready := waits[s.key(ctx, t.Kind, t.ID)].Ready; ready.After(t.Arrived) {
			t.Arrived = ready
		}
		// Only the first episode's arrival is recorded. Later ones come soon after they're chosen.
		if t.Kind == kindShow && t.Count(Ready) > 0 && t.Grab != nil && t.Grab.At.After(t.Arrived) && t.Count(Coming) == 0 {
			t.Arrived = t.Grab.At
		}
		if t.Reason != "" {
			t.TurnedDown = searches[key]
		}
	}
	took, err := s.store.Took(ctx, s.now().Add(-usualOver))
	if err != nil || len(took) == 0 {
		return err
	}
	slices.Sort(took)
	st.Usual = took[len(took)/2]
	return nil
}

// Poster returns the poster of a title as an image.
func (s *Supervisor) Poster(ctx context.Context, kind string, id int) ([]byte, error) {
	switch {
	case kind == kindFilm && s.radarr != nil:
		return s.radarr.Poster(ctx, id)
	case kind == kindShow && s.sonarr != nil:
		return s.sonarr.Poster(ctx, id)
	}
	return nil, ErrUnknownTitle
}

// Decisions returns the latest decisions, newest first.
func (s *Supervisor) Decisions(ctx context.Context, limit int) ([]store.Decision, error) {
	return s.store.Decisions(ctx, limit)
}

var episodeSuffix = regexp.MustCompile(` S\d+E\d+$`)

type about struct{ kind, title string }

// reasons is why the latest searches came to nothing, and live only those that were for real.
type reasons struct{ all, live map[about]string }

// of leaves out what a dry run couldn't find for a title that is live: that wasn't searched for yet.
func (r reasons) of(kind, title string, dry bool) string {
	from := r.live
	if dry {
		from = r.all
	}
	if why, ok := from[about{kind, title}]; ok {
		return why
	}
	return from[about{"", title}] // from before decisions had a kind
}

// waitReasons maps a title to why its latest search came to nothing. Decisions are newest first.
func waitReasons(decisions []store.Decision) reasons {
	out := reasons{map[about]string{}, map[about]string{}}
	for _, d := range decisions {
		name, why := about{d.Kind, d.Title}, ""
		if d.Action == "wait" {
			name.title, why = episodeSuffix.ReplaceAllString(d.Title, ""), d.Reason
		}
		if _, seen := out.all[name]; !seen {
			out.all[name] = why
		}
		if _, seen := out.live[name]; !seen && !d.DryRun {
			out.live[name] = why
		}
	}
	return out
}

// movieStatuses returns where movies are up to.
func (s *Supervisor) movieStatuses(ctx context.Context, why reasons, movies []arr.Movie) ([]TitleStatus, error) {
	if len(movies) == 0 {
		return nil, nil
	}
	queued, err := s.radarr.QueuedMovies(ctx)
	if err != nil {
		return nil, err
	}
	waits, err := s.store.Waits(ctx)
	if err != nil {
		return nil, err
	}
	var out []TitleStatus
	for _, m := range movies {
		ctx := s.forTitle(ctx, kindFilm, m.Details)
		t := TitleStatus{Kind: kindFilm, ID: m.ID, Title: m.Title, State: Looking, Added: m.Added, Since: m.Added, Runtime: m.Runtime, KeepsIn: s.keepsIn(kindFilm, m.Details), About: m.Details, OnDisk: m.Size}
		t.Library = s.libraryOf(kindFilm, m.Details, m.Path, s.cfg.Libraries.Temporary)
		if t.LetGo, err = s.isLetGo(ctx, kindFilm, m.ID); err != nil {
			return out, err
		}
		if t.Seen, err = s.filmSeen(ctx, m); err != nil {
			return out, err
		}
		switch {
		case m.HasFile:
			t.State, t.Quality, t.Arrived = Ready, arr.Called(m.File.Quality.Quality.Name, m.File.Name), m.File.Added
		case queued.Has(m.ID):
			t.State, t.Download = Coming, queued[m.ID]
		case t.Seen:
			t.State = Deleted
		case !m.IsAvailable:
			t.State, t.Upcoming = Unaired, s.release(m)
		default:
			key := s.key(ctx, kindFilm, m.ID)
			since, err := s.store.WantedAgain(ctx, key)
			if err != nil {
				return out, err
			}
			deleted, err := s.radarr.MovieHadFile(ctx, m.ID, since)
			if err != nil {
				return out, err
			}
			if deleted {
				t.State = Deleted
				break
			}
			t.Reason = why.of(kindFilm, m.Title, s.dry(ctx))
			// A movie added before its release has only been waiting since then.
			if w, ok := waits[key]; ok {
				t.Since = w.Since
			}
			if t.Next, err = s.next(ctx, key, nil); err != nil {
				return out, err
			}
		}
		out = append(out, t)
	}
	return out, nil
}

// release is when a movie that isn't out yet comes out for home viewing, or nil if nobody knows.
func (s *Supervisor) release(m arr.Movie) *Upcoming {
	var first *Upcoming
	for _, at := range []*time.Time{m.Digital, m.Physical} {
		if at != nil && at.After(s.now()) && (first == nil || at.Before(first.At)) {
			first = &Upcoming{At: *at}
		}
	}
	return first
}

// showStatuses returns where shows are up to.
func (s *Supervisor) showStatuses(ctx context.Context, why reasons, shows []arr.Series) ([]TitleStatus, error) {
	if len(shows) == 0 {
		return nil, nil
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TitleStatus, len(shows))
	err = together(len(shows), func(i int) error {
		ctx := s.forTitle(ctx, kindShow, shows[i].Details)
		t, err := s.showStatus(ctx, shows[i], queued)
		if err == nil && t.CanSearch() {
			t.Reason = why.of(kindShow, t.Title, s.dry(ctx))
		}
		if err == nil {
			out[i] = t
		}
		return err
	})
	return slices.DeleteFunc(out, func(t TitleStatus) bool { return t.ID == 0 }), err
}

func (s *Supervisor) showStatus(ctx context.Context, sh arr.Series, queued arr.Queue) (TitleStatus, error) {
	t := TitleStatus{Kind: kindShow, ID: sh.ID, Title: sh.Title, State: Unaired, Added: sh.Added, Since: sh.Added, KeepsIn: s.keepsIn(kindShow, sh.Details), About: sh.Details, OnDisk: sh.Statistics.Size}
	t.Library = s.libraryOf(kindShow, sh.Details, sh.Path, s.cfg.Libraries.Temporary)
	episodes, err := s.sonarr.Episodes(ctx, sh.ID)
	if err != nil {
		return t, err
	}
	from, err := s.upTo(ctx, sh.ID)
	if err != nil {
		return t, err
	}
	var had map[int]bool
	var asked map[int]time.Time
	// The history only says something about episodes without a file, and it's long.
	if slices.ContainsFunc(episodes, func(e arr.Episode) bool { return e.Season != 0 && !e.HasFile && s.isOut(e) }) {
		if had, asked, err = s.hadAndAsked(ctx, sh.ID); err != nil {
			return t, err
		}
	}
	// Sonarr lists every episode that the name of a pack claims, and a swap only takes some.
	swapping, err := s.inSwap(ctx)
	if err != nil {
		return t, err
	}
	if len(swapping) > 0 {
		mine, err := s.swappingNow(ctx, kindShow, sh.ID)
		if err != nil {
			return t, err
		}
		queued = maps.Clone(queued)
		maps.DeleteFunc(queued, func(id int, d arr.Download) bool { return swapping[strings.ToLower(d.Hash)] && !mine[id] })
	}
	seen, err := s.seen(ctx, sh.ID)
	if err != nil {
		return t, err
	}
	p := s.plan(episodes, had, asked, seen, from)
	if t.LetGo, err = s.isLetGo(ctx, kindShow, sh.ID); err != nil {
		return t, err
	}
	if t.LetGo {
		p.missing = nil
	}
	t.CanStart, t.From = s.ahead() > 0, from
	if from.Seen {
		t.Watched = &from
	}
	missing := map[int]bool{}
	estimated := true
	var oldest time.Time
	for _, e := range p.missing {
		missing[e.ID] = true
		if queued.Has(e.ID) {
			continue
		}
		since := *e.Aired
		// Nobody was looking for an old episode until it was asked for.
		if at := asked[e.ID]; p.extra[e.ID] && at.After(since) {
			since = at
		}
		if oldest.IsZero() || since.Before(oldest) {
			oldest = since
		}
		next, err := s.next(ctx, s.key(ctx, "episode", e.ID), e.Aired)
		if err != nil {
			return t, err
		}
		if t.Next.IsZero() || next.Before(t.Next) {
			t.Next = next
		}
	}
	if oldest.After(t.Since) {
		t.Since = oldest
	}
	slices.SortFunc(episodes, inOrder)
	for _, e := range episodes {
		if e.Season == 0 {
			continue
		}
		if e.Aired != nil && e.Aired.After(s.now()) && (t.Upcoming == nil || e.Aired.Before(t.Upcoming.At)) {
			t.Upcoming = &Upcoming{At: *e.Aired, Season: e.Season, Episode: e.Number}
		}
		state := Later
		switch {
		case e.HasFile:
			state = Ready
		case e.Aired == nil || e.Aired.After(s.now()):
			state = Unaired
		case seen[e.ID]:
			state = Past
		case p.deleted[e.ID]:
			state = Deleted // even when it's in a series pack that is on its way
		case queued.Has(e.ID):
			state = Coming
			t.Download.Size += queued[e.ID].Size
			t.Download.Left += queued[e.ID].Left
			t.Download.TimeLeft = max(t.Download.TimeLeft, queued[e.ID].TimeLeft)
			estimated = estimated && (queued[e.ID].TimeLeft > 0 || queued[e.ID].Finished())
		case missing[e.ID]:
			state = Looking
		case s.ahead() > 0 && from.Past(e.Season, e.Number):
			state = Past
		}
		if n := len(t.Seasons); n == 0 || t.Seasons[n-1].Number != e.Season {
			t.Seasons = append(t.Seasons, Season{Number: e.Season})
		}
		last := &t.Seasons[len(t.Seasons)-1]
		last.Episodes = append(last.Episodes, Episode{ID: e.ID, Number: e.Number, Title: e.Title, State: state, Aired: e.Aired, Seen: seen[e.ID] || from.Seen && from.Season == e.Season && from.Episode == e.Number, File: e.FileID})
	}
	if !estimated {
		t.Download.TimeLeft = 0 // the one without an estimate may take longer
	}
	// What still needs doing says most about a show.
	for _, state := range []State{Coming, Looking, Ready, Deleted} {
		if t.Count(state) > 0 {
			t.State = state
			break
		}
	}
	return t, nil
}

// next is when key is due for a search, which is in the past when it's due now.
func (s *Supervisor) next(ctx context.Context, key string, aired *time.Time) (time.Time, error) {
	last, err := s.store.LastSearch(ctx, key)
	if err != nil {
		return time.Time{}, err
	}
	return last.Add(s.wait(aired)), nil
}

func (s *Supervisor) managedMovies(ctx context.Context) ([]arr.Movie, error) {
	tag, err := s.radarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return nil, err
	}
	movies, err := s.radarr.Movies(ctx)
	return slices.DeleteFunc(movies, func(m arr.Movie) bool { return !managed(m.Tags, tag) }), err
}

func (s *Supervisor) managedShows(ctx context.Context) ([]arr.Series, error) {
	tag, err := s.sonarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return nil, err
	}
	shows, err := s.sonarr.Series(ctx)
	return slices.DeleteFunc(shows, func(sh arr.Series) bool { return !managed(sh.Tags, tag) }), err
}

// SearchNow makes a title due, so that the next pass searches for what it lacks.
func (s *Supervisor) SearchNow(ctx context.Context, kind string, id int) error {
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	switch {
	case kind == kindFilm && s.radarr != nil:
		movies, err := s.managedMovies(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(movies, func(m arr.Movie) bool { return m.ID == id }) {
			return ErrUnknownTitle
		}
		return s.store.ForgetSearches(ctx, s.key(ctx, kindFilm, id))
	case kind == kindShow && s.sonarr != nil:
		shows, err := s.managedShows(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(shows, func(sh arr.Series) bool { return sh.ID == id }) {
			return ErrUnknownTitle
		}
		episodes, err := s.sonarr.Episodes(ctx, id)
		if err != nil {
			return err
		}
		var keys []string
		for _, e := range episodes {
			keys = append(keys, s.key(ctx, "episode", e.ID))
		}
		return s.store.ForgetSearches(ctx, keys...)
	}
	return ErrUnknownTitle
}

// GetAgain forgets that the user deleted a title or any of its episodes, and makes it due.
func (s *Supervisor) GetAgain(ctx context.Context, kind string, id int) error {
	ctx, err := s.pressed(ctx, kind, id)
	if err != nil {
		return err
	}
	if err := s.SearchNow(ctx, kind, id); errors.Is(err, ErrUnknownTitle) && s.client(kind) != nil {
		return s.getMissing(ctx, kind, id)
	} else if err != nil {
		return err
	}
	if kind == kindShow {
		if err := s.startAtDeleted(ctx, id); err != nil {
			return err
		}
	}
	return s.store.WantAgain(ctx, s.key(ctx, kind, id), s.now())
}
