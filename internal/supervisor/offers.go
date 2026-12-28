package supervisor

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// maxOffers is how many titles a search offers. The one that's meant is nearly always near the top.
const maxOffers = 12

// enoughKept is how many kept films or seasons it takes to say what one usually needs.
const enoughKept = 3

// askedFor is how long a title counts as picked. By then a pass has added it, or it went wrong.
const askedFor = 15 * time.Minute

// titleKey names a title that a search turned up.
type titleKey struct {
	kind string
	id   int
}

// Room is what keeping a title takes, in bytes.
type Room struct {
	Needs int64  // judging by what is kept already, or 0 without enough of that
	Free  *int64 // nil when Radarr or Sonarr doesn't say
}

// Offer is a title that isn't supervisarr's yet.
type Offer struct {
	Found
	ID      int    // in Radarr or Sonarr when it is There
	There   bool   // Radarr or Sonarr has it, but it isn't one of supervisarr's
	Keeping bool   // it is There, but nothing of it has been downloaded for good yet
	NotLive bool   // watchlist.only leaves it out
	Asked   bool   // it was picked, and the next pass adds it
	KeepsIn string // the permanent library it would go in, or ""
	Room    Room
}

// Offers is what a search for something new turned up.
type Offers struct {
	Titles          []Offer
	Streams, DryRun bool
	Limits          Limits
}

// Offer returns the titles that match what someone typed and that supervisarr doesn't have. It may
// return some along with an error, as when only one of the apps answers.
func (s *Supervisor) Offer(ctx context.Context, term string) (Offers, error) {
	out := Offers{Streams: s.cfg.Watchlist.Mode == config.Stream, DryRun: s.cfg.DryRun, Limits: s.limits()}
	found, err := s.Find(ctx, term)
	if len(found) == 0 {
		return out, err
	}
	kept, keptErr := s.readShelves(ctx, kindFilm, kindShow)
	keeps, keepsErr := s.store.Keeps(ctx)
	err = errors.Join(err, keptErr, keepsErr)
	for _, f := range found {
		if f.TMDB == 0 {
			continue // nothing to ask for it by
		}
		o, ours := s.offerOf(ctx, kept, keeps, f)
		if ours {
			continue
		}
		if out.Titles = append(out.Titles, o); len(out.Titles) == maxOffers {
			break
		}
	}
	return out, err
}

// offerOf says where a title that was found is, and whether it's supervisarr's already.
func (s *Supervisor) offerOf(ctx context.Context, kept shelved, keeps map[string]store.Keep, f Found) (o Offer, ours bool) {
	id, files, ours := kept.find(f)
	ctx = s.forTitle(ctx, f.Kind, f.Details)
	o = Offer{Found: f, ID: id, There: id != 0, NotLive: s.leftOut(ctx), KeepsIn: s.keepsIn(f.Kind, f.Details)}
	o.Keeping = o.There && s.keeping(ctx, keeps, f.Kind, id, files)
	o.Room = kept.room(f.Kind, f.Details, s.folderOf(o.KeepsIn))
	s.mu.Lock()
	defer s.mu.Unlock()
	o.Asked = s.now().Sub(s.asked[titleKey{f.Kind, f.TMDB}]) < askedFor && !o.There
	return o, ours
}

// Stream puts a title that a search turned up on the Plex watchlist, for the next pass to add.
func (s *Supervisor) Stream(ctx context.Context, kind string, tmdb int) error {
	if _, err := s.request(ctx, kind, tmdb, "you picked it from a search"); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked[titleKey{kind, tmdb}] = s.now()
	return nil
}

// Undo takes a title off the Plex watchlist again. If a pass has added it, the next removes it.
func (s *Supervisor) Undo(ctx context.Context, kind string, tmdb int) error {
	if s.cfg.DryRun {
		return ErrDryRun
	}
	f, err := s.LookUp(ctx, kind, tmdb)
	if err != nil {
		return err
	}
	if ctx, err = s.picked(ctx, kind, f.Details); err != nil {
		return err
	}
	key, err := s.onPlex(ctx, f)
	if err != nil {
		return err
	}
	err = s.act(ctx, "undo", kind, f.Title, "you changed your mind", func() error { return s.plex.RemoveFromWatchlist(ctx, key) })
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.asked, titleKey{kind, tmdb})
	return nil
}

// KeepNew adds a title that a search turned up to its permanent library. It never becomes one of
// supervisarr's, so it isn't on the watchlist and leaving that doesn't remove it.
func (s *Supervisor) KeepNew(ctx context.Context, kind string, tmdb int) error {
	if s.cfg.DryRun {
		return ErrDryRun
	}
	f, err := s.LookUp(ctx, kind, tmdb)
	if err != nil {
		return err
	}
	if ctx, err = s.picked(ctx, kind, f.Details); err != nil {
		return err
	}
	if id, err := s.idOf(ctx, f); err != nil {
		return err
	} else if id != 0 {
		return ErrHaveIt
	}
	name := s.keepsIn(kind, f.Details)
	root := s.folderOf(name)
	if root == "" {
		return ErrNowhereToKeep
	}
	client, cfg := s.appOf(kind)
	profile, err := client.QualityProfile(ctx, cmp.Or(cfg.KeepProfile, cfg.QualityProfile))
	if err != nil {
		return err
	}
	to := arr.Placement{Profile: profile, Root: root}
	err = s.act(ctx, "keep", kind, f.Title, "you picked it from a search; goes in "+name, func() error {
		if kind == kindFilm {
			return s.radarr.AddMovie(ctx, f.TMDB, f.Title, f.Year, to)
		}
		return s.sonarr.AddSeries(ctx, f.TVDB, to)
	})
	if err != nil {
		return err
	}
	id, err := s.idOf(ctx, f)
	if err == nil && id == 0 {
		err = ErrUnknownTitle
	}
	if err != nil {
		return err
	}
	// The next pass hands it over, and tries again if the app doesn't answer.
	return s.store.AddKeep(ctx, s.key(ctx, kind, id), store.Keep{Kind: kind, ID: id, At: s.now()})
}

func (s *Supervisor) appOf(kind string) (*arr.Client, config.Arr) {
	if kind == kindFilm {
		return &s.radarr.Client, s.cfg.Radarr
	}
	return &s.sonarr.Client, s.cfg.Sonarr
}

// folderOf returns the root folder of a permanent library, or "" until a pass has found it.
func (s *Supervisor) folderOf(library string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.permanent[library]
}

// FoundPoster returns the poster of a title that a search turned up.
func (s *Supervisor) FoundPoster(ctx context.Context, kind string, tmdb int) ([]byte, error) {
	s.mu.Lock()
	d, ok := s.found[titleKey{kind, tmdb}]
	s.mu.Unlock()
	if !ok {
		return nil, ErrUnknownTitle
	}
	return s.catalogue.Poster(ctx, d.Poster())
}

// shelved is what is kept, to judge what one more title needs.
type shelved struct {
	tag     map[string]int
	movies  []arr.Movie
	series  []arr.Series
	folders map[string][]arr.RootFolder
}

func (s *Supervisor) readShelves(ctx context.Context, kinds ...string) (shelved, error) {
	out, err := s.readTitles(ctx, kinds...)
	errs := []error{err}
	for _, kind := range kinds {
		if c := s.client(kind); c != nil {
			out.folders[kind], err = c.RootFolders(ctx)
			errs = append(errs, err)
		}
	}
	return out, errors.Join(errs...)
}

// readTitles is readShelves without the folders.
func (s *Supervisor) readTitles(ctx context.Context, kinds ...string) (shelved, error) {
	out := shelved{tag: map[string]int{}, folders: map[string][]arr.RootFolder{}}
	var errs []error
	read := func(kind string, c *arr.Client, titles func() error) {
		tag, err := c.Tag(ctx, s.cfg.Watchlist.Tag)
		out.tag[kind] = tag
		errs = append(errs, err, titles())
	}
	if s.radarr != nil && slices.Contains(kinds, kindFilm) {
		read(kindFilm, &s.radarr.Client, func() (err error) { out.movies, err = s.radarr.Movies(ctx); return err })
	}
	if s.sonarr != nil && slices.Contains(kinds, kindShow) {
		read(kindShow, &s.sonarr.Client, func() (err error) { out.series, err = s.sonarr.Series(ctx); return err })
	}
	return out, errors.Join(errs...)
}

// find returns the ID that Radarr or Sonarr has for a title, or 0, whether it has files, and whether
// it is supervisarr's.
func (h shelved) find(f Found) (id int, files, ours bool) {
	if f.Kind == kindFilm {
		for _, m := range h.movies {
			if m.TMDB == f.TMDB {
				return m.ID, m.HasFile, managed(m.Tags, h.tag[kindFilm])
			}
		}
		return 0, false, false
	}
	for _, sh := range h.series {
		if sh.TVDB == f.TVDB {
			return sh.ID, sh.Statistics.Files > 0, managed(sh.Tags, h.tag[kindShow])
		}
	}
	return 0, false, false
}

// room returns what a title is likely to need: for a film, as much for each minute as the kept ones
// take, and for a show, as much for each season.
func (h shelved) room(kind string, d arr.Details, folder string) Room {
	var r Room
	for _, f := range h.folders[kind] {
		if folder != "" && f.At(folder) {
			r.Free = f.FreeSpace
		}
	}
	var size, parts, count int64
	want := int64(d.Runtime)
	if kind == kindFilm {
		for _, m := range h.movies {
			if m.HasFile && m.Size > 0 && m.Runtime > 0 && !managed(m.Tags, h.tag[kindFilm]) {
				size, parts, count = size+m.Size, parts+int64(m.Runtime), count+1
			}
		}
	} else {
		want = 0
		for _, season := range d.Seasons {
			if season.Number > 0 {
				want++
			}
		}
		for _, sh := range h.series {
			if managed(sh.Tags, h.tag[kindShow]) {
				continue
			}
			for _, season := range sh.Seasons {
				// Only whole seasons say what a season takes.
				if st := season.Statistics; season.Number > 0 && st.Files > 0 && st.Files >= st.Episodes && st.Size > 0 {
					size, parts, count = size+st.Size, parts+1, count+1
				}
			}
		}
	}
	if count >= enoughKept {
		r.Needs = size / parts * want
	}
	return r
}

// roomFor is what keeping one of supervisarr's titles takes, going by what else its app has.
func (s *Supervisor) roomFor(ctx context.Context, h shelved, t TitleStatus) Room {
	folders, err := s.client(t.Kind).RootFolders(ctx)
	if err != nil {
		s.log.Warn("could not work out what keeping a title takes", "title", t.Title, "err", err)
		return Room{}
	}
	h.folders = map[string][]arr.RootFolder{t.Kind: folders}
	return h.room(t.Kind, t.About, s.folderOf(t.KeepsIn))
}
