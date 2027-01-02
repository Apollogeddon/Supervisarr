package supervisor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

var (
	readWell  = obj{"videoCodec": "h264", "resolution": "1920x1080", "audioStreamCount": 1}
	onlySound = obj{"videoCodec": "", "resolution": "0x0", "audioStreamCount": 1}
)

// holds gives the files of a show what its app found in them, and the title four files.
func (l *living) holds(media ...obj) {
	l.scored(3, make([]int, len(media))...)
	for i, m := range media {
		l.files[i]["seasonNumber"], l.files[i]["relativePath"] = 1+i/2, fmt.Sprintf("%d.mkv", i)
		if m != nil {
			l.files[i]["mediaInfo"] = m
		}
	}
	l.titles[0]["statistics"] = obj{"episodeFileCount": len(media), "sizeOnDisk": 5 * len(media)}
	for i, e := range l.episodes {
		e["episodeFileId"] = 101 + i
	}
}

// watches marks an episode as watched.
func (l *living) watches(id int) {
	_ = l.MarkWatched(context.Background(), kindShow, 1, Stretch{Some: []int{id}}, true)
}

// says is what the list and the page say of a show.
func (l *living) says(t *testing.T) (list Blank, page []Blank) {
	t.Helper()
	lib, err := l.library(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	l.lookInto(t.Context(), lib)
	d, err := l.Kept(t.Context(), kindShow, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range d.Seasons {
		for _, e := range s.Episodes {
			page = append(page, e.Blank)
		}
	}
	if list = l.blankNow(kindShow, 1); list != d.Blank {
		t.Errorf("the list says %q and the page %q", list, d.Blank)
	}
	return list, page
}

func TestTellsOfFilesWithNothingInThem(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		media []obj
		also  func(*living)
		list  Blank
		page  string
	}{
		"all fine":              {[]obj{readWell, readWell, readWell, readWell}, nil, "", "[   ]"},
		"one has nothing":       {[]obj{readWell, nil, readWell, readWell}, nil, NoVideo, "[ video  ]"},
		"one has no picture":    {[]obj{readWell, readWell, onlySound, readWell}, nil, NoPicture, "[  picture ]"},
		"both":                  {[]obj{readWell, readWell, onlySound, nil}, nil, NoVideo, "[  picture video]"},
		"most have nothing":     {[]obj{nil, nil, readWell, onlySound}, nil, NoPicture, "[   picture]"},
		"its app doesn't look":  {[]obj{readWell, nil, readWell, readWell}, func(l *living) { l.blind = true }, "", "[   ]"},
		"it has only just come": {[]obj{readWell, nil, readWell, readWell}, func(l *living) { l.files[1]["dateAdded"] = l.clock.Add(-time.Hour) }, "", "[   ]"},
		"the image of a disc":   {[]obj{readWell, nil, readWell, readWell}, func(l *living) { l.files[1]["relativePath"] = "1.ISO" }, "", "[   ]"},
		"a download, watched":   {[]obj{readWell, nil, readWell, readWell}, func(l *living) { l.watches(102) }, NoVideo, "[ video  ]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newCompared(t, false)
			l.cfg.Languages = config.Languages{}
			l.holds(c.media...)
			if c.also != nil {
				c.also(l)
			}
			list, page := l.says(t)
			if got := fmt.Sprint(page); list != c.list || got != c.page {
				t.Errorf("says %q and %s, want %q and %s", list, got, c.list, c.page)
			}
			if len(l.grabs)+len(l.writes) != 0 {
				t.Errorf("did something: %v, %v", l.grabs, l.writes)
			}
		})
	}
}

// What the lists say goes by the last pass, and so that has to notice what changes.
func TestNoticesThatAFileIsFine(t *testing.T) {
	t.Parallel()
	l := newCompared(t, false)
	l.holds(readWell, nil, readWell, readWell)
	l.files[1]["dateAdded"] = l.clock.Add(-blankAfter + time.Minute)
	for i, step := range []struct {
		do   func()
		want Blank
	}{
		{func() {}, ""},
		{func() { l.clock = l.clock.Add(rereadEvery) }, NoVideo},
		{func() { l.files[1]["mediaInfo"] = readWell }, ""}, // its app tried again
		{func() {
			delete(l.files[1], "mediaInfo")
			l.files[1]["size"], l.titles[0]["statistics"] = 6, obj{"episodeFileCount": 4, "sizeOnDisk": 21}
		}, NoVideo},
		{func() { l.watches(102) }, NoVideo}, // it's still there to be seen again
		{func() { l.titles[0]["statistics"] = obj{"episodeFileCount": 0} }, ""},
	} {
		step.do()
		lib, err := l.library(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if l.lookInto(t.Context(), lib); l.blankNow(kindShow, 1) != step.want {
			t.Errorf("step %d: says %q, want %q", i, l.blankNow(kindShow, 1), step.want)
		}
	}
}

func TestTellsOfAFilmWithNothingInIt(t *testing.T) {
	t.Parallel()
	l := newCompared(t, true)
	l.scored(3, 0)
	l.files[0]["mediaInfo"] = onlySound
	l.titles[0]["hasFile"] = true
	says := func(want Blank) {
		t.Helper()
		lib, err := l.library(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		l.lookInto(t.Context(), lib)
		d, err := l.Kept(t.Context(), kindFilm, 1)
		if err != nil || d.Blank != want || l.blankNow(kindFilm, 1) != want {
			t.Errorf("says %q on the page and %q in the list, want %q: %v", d.Blank, l.blankNow(kindFilm, 1), want, err)
		}
	}
	says(NoPicture)
	if err := l.MarkWatched(t.Context(), kindFilm, 1, Stretch{}, true); err != nil {
		t.Fatal(err)
	}
	says(NoPicture)
}

// A stream isn't to be seen again, and so one that was watched doesn't matter.
func TestTellsNothingOfAWatchedStream(t *testing.T) {
	t.Parallel()
	for _, streams := range []bool{false, true} {
		l := newCompared(t, false)
		l.holds(readWell, nil, readWell, readWell)
		l.watches(102)
		d, err := l.Kept(t.Context(), kindShow, 1)
		if err != nil {
			t.Fatal(err)
		}
		files, err := l.filesOf(t.Context(), kindShow, 1)
		if err != nil {
			t.Fatal(err)
		}
		now := looked{managed: streams}
		if err := l.findBlanks(t.Context(), &now, Details{TitleStatus: TitleStatus{Kind: kindShow, ID: 1, About: d.About}}, files); err != nil {
			t.Fatal(err)
		}
		l.mu.Lock()
		l.opens[shelfOf{kindShow, streams}] = true
		l.mu.Unlock()
		for i := range d.Seasons {
			for j := range d.Seasons[i].Episodes {
				d.Seasons[i].Episodes[j].Blank = ""
			}
		}
		l.addBlanks(&d, files, streams)
		if now.missing[NoVideo] == streams || (d.Blank == "") != streams {
			t.Errorf("streams %v: the list has %v and the page %q", streams, now.missing, d.Blank)
		}
	}
}
