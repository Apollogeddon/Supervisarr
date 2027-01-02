package supervisor

import (
	"context"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

// Radarr and Sonarr look into every video that they have. One that they find nothing in most likely doesn't play, which
// the user is told. Nothing is done about it, and it's over once the file is replaced or removed. For a stream, which is
// not to be seen again, watching it is enough.

// Blank is what is missing from a file, or "".
type Blank string

const (
	NoVideo   Blank = "video" // there is neither a picture nor sound
	NoPicture Blank = "picture"
)

const (
	// blankAfter is how long an app has to look into a file. It tries again with every scan, as one each day.
	blankAfter = 24 * time.Hour
	// rereadEvery is how often the files of a title are read again while its app found nothing in some.
	rereadEvery = time.Hour
)

// looked is what the files of a title were like when there were this many, of this size.
type looked struct {
	at      time.Time
	files   int
	size    int64
	speaks  []Speaks
	waits   bool           // its app found nothing in some, and may yet
	read    int            // files that it found something in
	unread  int            // those that it found nothing in, though it had the time
	missing map[Blank]bool // but not from streams that were watched
	managed bool
}

// shelfOf is a part of an app's library. What is streamed may not be open to it where the rest is.
type shelfOf struct {
	kind    string
	managed bool
}

// blankIn returns what is missing from a file.
func (s *Supervisor) blankIn(f arr.HeldFile) Blank {
	switch {
	case s.now().Sub(f.Added) < blankAfter:
		return ""
	case f.Unread():
		return NoVideo
	case f.Pictureless():
		return NoPicture
	}
	return ""
}

// trusted returns what to tell of a file: an app that finds nothing in most of them isn't looking.
func (s *Supervisor) trusted(b Blank, in shelfOf) Blank {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b == NoVideo && !s.opens[in] {
		return ""
	}
	return b
}

// blankNow returns what was missing from a title at the last pass, for the lists.
func (s *Supervisor) blankNow(kind string, id int) Blank {
	s.mu.Lock()
	known := s.looked[titleKey{kind, id}]
	s.mu.Unlock()
	var out Blank
	for b := range known.missing {
		out = worse(out, s.trusted(b, shelfOf{kind, known.managed}))
	}
	return out
}

// addBlanks says which files of a title may not play, except for streams that were watched.
func (s *Supervisor) addBlanks(d *Details, files []arr.HeldFile, managed bool) {
	d.Blank = ""
	in, blank := shelfOf{d.Kind, managed}, map[int]Blank{}
	for _, f := range files {
		blank[f.ID] = s.trusted(s.blankIn(f), in)
	}
	if d.Kind == kindFilm {
		if len(files) > 0 && (!managed || !d.Seen) {
			d.Blank = blank[files[0].ID]
		}
		return
	}
	for i := range d.Seasons {
		for j := range d.Seasons[i].Episodes {
			if e := &d.Seasons[i].Episodes[j]; e.File != 0 && (!managed || !e.Seen) {
				e.Blank = blank[e.File]
				d.Blank = worse(d.Blank, e.Blank)
			}
		}
	}
}

func worse(a, b Blank) Blank {
	if a == NoVideo || b == "" {
		return a
	}
	return b
}

// lookInto reads the files of the titles for which they have changed, or for which something was wrong with them.
func (s *Supervisor) lookInto(ctx context.Context, lib *library) {
	looks := map[string]bool{}
	for kind, c := range s.apps() {
		on, err := c.ReadsVideos(ctx)
		if err != nil {
			s.log.Debug("could not read whether an app looks into videos", "kind", kind, "err", err)
		}
		looks[kind] = on
	}
	for _, m := range lib.movies {
		files := 0
		if m.HasFile {
			files = 1
		}
		s.lookAt(ctx, looks[kindFilm], looked{files: files, size: m.Size, managed: managed(m.Tags, lib.forMovies.Tag)}, Details{TitleStatus: TitleStatus{Kind: kindFilm, ID: m.ID, Title: m.Title, About: m.Details}})
	}
	for _, sh := range lib.series {
		s.lookAt(ctx, looks[kindShow], looked{files: sh.Statistics.Files, size: sh.Statistics.Size, managed: managed(sh.Tags, lib.forTV.Tag)}, Details{TitleStatus: TitleStatus{Kind: kindShow, ID: sh.ID, Title: sh.Title, About: sh.Details}})
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	more := map[shelfOf]int{} // how many more were read than weren't
	for key, l := range s.looked {
		in := shelfOf{key.kind, l.managed}
		more[in] += l.read - l.unread
	}
	clear(s.opens)
	for in, n := range more {
		s.opens[in] = looks[in.kind] && n > 0
	}
}

func (s *Supervisor) lookAt(ctx context.Context, looks bool, now looked, d Details) {
	key := titleKey{d.Kind, d.ID}
	s.mu.Lock()
	known := s.looked[key]
	if now.files == 0 {
		delete(s.looked, key)
	}
	s.mu.Unlock()
	wanted := s.cfg.Languages.Of(d.About.Language.Name)
	again := s.blankNow(d.Kind, d.ID) != "" || known.waits && looks && s.now().Sub(known.at) >= rereadEvery
	same := known.files == now.files && known.size == now.size && known.managed == now.managed && !again
	if now.files == 0 || same || !looks && !wanted.Any() || ctx.Err() != nil {
		return
	}
	files, err := s.filesOf(ctx, d.Kind, d.ID)
	if err == nil {
		now.at, now.speaks = s.now(), speaksIn(wanted, d.Kind, files, d.About)
		err = s.findBlanks(ctx, &now, d, files)
	}
	if err != nil { // the next pass tries again
		s.log.Warn("could not read the files of a title", "title", d.Title, "err", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.looked[key] = now
}

// findBlanks fills in which of a title's files have nothing in them, whether or not that is to be believed.
func (s *Supervisor) findBlanks(ctx context.Context, now *looked, d Details, files []arr.HeldFile) error {
	blank := map[int]Blank{}
	now.missing = map[Blank]bool{}
	for _, f := range files {
		if now.waits = now.waits || f.Unread(); f.Media != (arr.Media{}) {
			now.read++
		}
		if b := s.blankIn(f); b != "" {
			if blank[f.ID] = b; b == NoVideo {
				now.unread++
			}
		}
	}
	if len(blank) == 0 {
		return nil
	}
	if d.Kind == kindShow {
		episodes, err := s.sonarr.Episodes(ctx, d.ID)
		if err != nil {
			return err
		}
		for _, e := range episodes {
			if e.Season > 0 && blank[e.FileID] != "" {
				d.Seasons = append(d.Seasons, Season{Number: e.Season, Episodes: []Episode{{ID: e.ID, Number: e.Number, File: e.FileID}}})
			}
		}
	}
	if now.managed {
		s.addSeen(s.forTitle(ctx, d.Kind, d.About), &d)
	}
	if d.Kind == kindFilm && !d.Seen {
		now.missing[blank[files[0].ID]] = true
	}
	for _, one := range d.Seasons {
		if e := one.Episodes[0]; !e.Seen {
			now.missing[blank[e.File]] = true
		}
	}
	return nil
}
