package supervisor

import (
	"context"
	"slices"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/lang"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// held is a copy that the user has of an episode, or of a film, or that is on its way to them.
type held struct {
	arr.Episode      // empty for a film
	file        int  // its ID, or 0 for a download
	download    bool // it's still on its way
	names       []string
	from        arr.Origin
	weight      int
	score       int
	size        int64
	channels    float64
	quality     arr.Quality
	languages   []byte
	speaks      lang.Tracks
	group       string
	formats     []int  // the IDs of its custom formats
	named       bool   // the app knows which release it is
	nameless    bool   // nothing tells which release it is
	unrated     bool   // it matched nothing that is scored, maybe as its name is lost
	called      string // its quality, going by the name of the release when the app got it wrong
}

// copies is what there is of a title.
type copies struct {
	arr.Details
	kind     string
	id       int
	have     []held // by season and number
	past     arr.Past
	episodes map[int]arr.Episode // all there are of a show, by ID
	theirs   bool                // its app looks after it
	folder   string
	profile  int
}

// of returns the copy of an episode, or of a film with 0.
func (o copies) of(episode int) (held, bool) {
	i := slices.IndexFunc(o.have, func(h held) bool { return h.ID == episode })
	if i < 0 {
		return held{}, false
	}
	return o.have[i], true
}

// copiesOf reads what there is of a title.
func (s *Supervisor) copiesOf(ctx context.Context, kind string, id int) (copies, error) {
	switch {
	case kind == kindFilm && s.radarr != nil:
		return s.filmCopies(ctx, id)
	case kind == kindShow && s.sonarr != nil:
		return s.showCopies(ctx, id)
	}
	return copies{}, ErrUnknownTitle
}

func (h *held) is(f arr.HeldFile, w arr.Weights, original string) {
	h.speaks = f.Speaks(original)
	h.weight, h.score, h.size, h.channels = w.Of(f.Quality), f.Score, f.Size, f.Media.Channels
	h.quality, h.languages, h.group, h.called = f.Quality, f.Languages, f.Group, f.Called()
	h.named = f.Name != ""
	h.nameless = !h.named && f.Group == ""
	h.unrated = !h.named && len(f.Formats) == 0
	h.formats = nil
	for _, one := range f.Formats {
		h.formats = append(h.formats, one.ID)
	}
}

func (s *Supervisor) filmCopies(ctx context.Context, id int) (copies, error) {
	tag, err := s.radarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return copies{}, err
	}
	m, err := s.movie(ctx, id)
	if err != nil {
		return copies{}, err
	}
	o := copies{Details: m.Details, kind: kindFilm, id: id, theirs: !managed(m.Tags, tag), folder: m.Path, profile: m.Profile}
	if o.past, err = s.radarr.Past(ctx, id); err != nil {
		return o, err
	}
	if m.HasFile {
		files, err := s.radarr.Files(ctx, id)
		if err != nil {
			return o, err
		}
		profiles, err := s.radarr.Profiles(ctx)
		if err != nil {
			return o, err
		}
		weights := profiles.Weights(m.Profile)
		h := held{file: m.File.ID, quality: m.File.Quality, names: o.past.Names(0, ""), from: o.past.Origin(0)}
		for _, f := range files {
			if f.ID == h.file {
				h.is(f, weights, m.Language.Name)
			}
		}
		o.have = []held{h}
		return o, nil
	}
	queued, err := s.radarr.QueuedMovies(ctx)
	if d, ok := queued[id]; ok {
		o.have = []held{stillToCome(d, o.past.Names(0, d.Hash))}
	}
	return o, err
}

func stillToCome(d arr.Download, names []string) held {
	if len(names) == 0 && d.Name != "" {
		names = []string{d.Name}
	}
	return held{download: true, names: names, size: int64(d.Size), from: arr.Origin{Hash: d.Hash}}
}

func (s *Supervisor) showCopies(ctx context.Context, id int) (copies, error) {
	tag, err := s.sonarr.Tag(ctx, s.cfg.Watchlist.Tag)
	if err != nil {
		return copies{}, err
	}
	shows, err := s.sonarr.Series(ctx)
	if err != nil {
		return copies{}, err
	}
	i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == id })
	if i < 0 {
		return copies{}, ErrUnknownTitle
	}
	o := copies{Details: shows[i].Details, kind: kindShow, id: id, theirs: !managed(shows[i].Tags, tag), folder: shows[i].Path, profile: shows[i].Profile}
	files, err := s.sonarr.Files(ctx, id)
	if err != nil {
		return o, err
	}
	profiles, err := s.sonarr.Profiles(ctx)
	if err != nil {
		return o, err
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		return o, err
	}
	queued, err := s.sonarr.QueuedEpisodes(ctx)
	if err != nil {
		return o, err
	}
	// After the files, or it could lack where one is from that was imported in between.
	if o.past, err = s.sonarr.Past(ctx, id); err != nil {
		return o, err
	}
	had, err := s.had(ctx, id)
	if err != nil {
		return o, err
	}
	weights := profiles.Weights(o.profile)
	slices.SortFunc(episodes, inOrder)
	o.episodes = map[int]arr.Episode{}
	for _, e := range episodes {
		o.episodes[e.ID] = e
		if e.Season == 0 {
			continue
		}
		if d, ok := queued[e.ID]; !e.HasFile {
			if ok && !had[e.ID] && o.past.GrabbedFor(e.ID, d.Hash) {
				h := stillToCome(d, o.past.Names(e.ID, d.Hash))
				h.Episode = e
				o.have = append(o.have, h)
			}
			continue
		}
		h := held{Episode: e, file: e.FileID, names: o.past.Names(e.ID, ""), from: o.past.Origin(e.ID)}
		for _, f := range files {
			if f.ID == h.file {
				h.is(f, weights, o.Language.Name)
			}
		}
		o.have = append(o.have, h)
	}
	return o, nil
}

// inSwap is every download that a swap waits for, by its hash in lower case. The swap sees to those.
func (s *Supervisor) inSwap(ctx context.Context) (map[string]bool, error) {
	swaps, err := s.store.Replacing(ctx)
	return waitedFor(swaps), err
}

func waitedFor(swaps map[string]store.Replacing) map[string]bool {
	out := map[string]bool{}
	for _, r := range swaps {
		for _, p := range r.Parts {
			if !p.Ended && p.Hash != "" {
				out[strings.ToLower(p.Hash)] = true
			}
		}
	}
	return out
}

// moving is the start of replacing a copy.
func (h held) moving() store.Moving {
	return store.Moving{
		Episode: h.ID, Season: h.Season, Number: h.Number, File: h.file, Old: h.names, Hash: h.from.Hash, Path: h.from.Path,
		Quality: h.quality, Languages: h.languages,
	}
}
