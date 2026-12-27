package supervisor

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// newKept is newLiving for a title that its app looks after, with its downloads in a client of their own.
// The other client is returned too.
func newKept(t *testing.T, film bool, episodes map[int]string) (*living, *fakeTorrents) {
	t.Helper()
	streams := &fakeTorrents{more: map[string][]obj{}}
	l := livingWith(t, film, false, episodes, obj{"tags": []int{}, "monitored": true, "path": "/tv/One"}, func(l *living, c *config.Config) {
		c.TorrentClient.URL, c.PermanentTorrentClient.URL = streams.serve(t), l.client.serve(t)
	})
	l.client.apps = []*fakeArr{l.fakeArr}
	for _, e := range l.episodes {
		e["monitored"] = true
	}
	return l, streams
}

// orders is what the app was told to do about a title, and nothing else.
func (l *living) orders() string {
	var out []string
	for i, w := range l.writes {
		b := l.bodies[i]
		switch {
		case w == "PUT episode/monitor":
			out = append(out, fmt.Sprintf("monitored %v %v", b["monitored"], b["episodeIds"]))
		case w == "PUT movie/editor":
			out = append(out, fmt.Sprintf("monitored %v %v", b["monitored"], b["movieIds"]))
		case w == "POST command" && strings.HasSuffix(fmt.Sprint(b["name"]), "Search"):
			out = append(out, fmt.Sprintf("%v %v%v%v", b["name"], b["episodeIds"], b["movieIds"], b["seasonNumber"]))
		}
	}
	return strings.ReplaceAll(strings.Join(out, "; "), "<nil>", "")
}

func TestSwapsAFilmThatIsKept(t *testing.T) {
	t.Parallel()
	l, streams := newKept(t, true, map[int]string{0: "old"})
	streams.more["old"] = lists(1, "old.mkv")
	l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
	l.sends("new", 0.5, []int{0}, "new/new.mkv")
	l.inPack = []obj{{"path": "/dl/new/new.mkv", "movie": obj{"id": 1}, "size": 5}}
	key := l.swapTo(t, partOf("new", 0))
	l.goOn(time.Hour)
	if l.from(t, 0) != "old" || len(l.client.deleted) != 0 || l.orders() != "" {
		t.Fatalf("before it arrived: file from %q, deleted %v, told Radarr %q", l.from(t, 0), l.client.deleted, l.orders())
	}
	l.arrives("new")
	l.goOn(time.Minute)
	if _, there := l.pending(t, key); there || l.from(t, 0) != "new" {
		t.Errorf("file from %q, still swapping: %v", l.from(t, 0), there)
	}
	if !slices.Equal(l.client.deleted, []string{"old"}) || len(streams.deleted) != 0 {
		t.Errorf("deleted %v, and %v of the streams", l.client.deleted, streams.deleted)
	}
	if got := l.orders(); got != "monitored false [1]" {
		t.Errorf("told Radarr %q", got)
	}
}

func TestSwapsEpisodesThatAreKept(t *testing.T) {
	t.Parallel()
	l, _ := newKept(t, false, map[int]string{101: "old", 102: "old", 103: "other"})
	l.sends("new", 1, []int{101, 102}, "new/101.mkv", "new/102.mkv")
	l.named(101, 102)
	l.swapTo(t, partOf("new", 101, 102))
	l.arrives("new")
	l.goOn(2 * time.Minute)
	if l.from(t, 101) != "new" || l.from(t, 102) != "new" || l.from(t, 103) != "other" {
		t.Errorf("files from %q, %q and %q: %q", l.from(t, 101), l.from(t, 102), l.from(t, 103), l.told(t))
	}
	if !slices.Equal(l.client.deleted, []string{"old"}) {
		t.Errorf("deleted %v", l.client.deleted)
	}
	if got := l.orders(); strings.Contains(got, "true") || strings.Contains(got, "103") || !strings.Contains(got, "101") || !strings.Contains(got, "102") {
		t.Errorf("told Sonarr %q", got)
	}
}

// Without its hash in the app's history, a torrent may be somebody's own.
func TestLeavesTheTorrentsThatNoAppGrabbed(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*living){
		"nobody grabbed it": func(l *living) {
			l.history = slices.DeleteFunc(l.history, func(o obj) bool { return o["eventType"] == "grabbed" })
		},
		"it was there before": func(l *living) {
			if err := l.noteTorrent(forTheirs(t.Context(), true), "old", true); err != nil {
				t.Error(err)
			}
		},
	} {
		l, _ := newKept(t, true, map[int]string{0: "old"})
		change(l)
		l.sends("new", 1, []int{0}, "new/new.mkv")
		l.names["new"] = obj{"title": "new", "movie": obj{"id": 1}}
		l.inPack = []obj{{"path": "/dl/new/new.mkv", "movie": obj{"id": 1}, "size": 5}}
		l.swapTo(t, partOf("new", 0))
		l.arrives("new")
		l.goOn(2 * time.Minute)
		if l.from(t, 0) != "new" || len(l.client.deleted) != 0 {
			t.Errorf("%s: file from %q, deleted %v", name, l.from(t, 0), l.client.deleted)
		}
	}
}

func TestGivesUpOnAKeptSwapThatStalls(t *testing.T) {
	t.Parallel()
	l, _ := newKept(t, true, map[int]string{0: "old"})
	l.sends("new", 0.5, []int{0}, "new/new.mkv")
	key := l.swapTo(t, partOf("new", 0))
	for range 80 {
		l.clock = l.clock.Add(5 * time.Minute)
		l.pass(t)
	}
	r, _ := l.pending(t, key)
	if !r.Troubled() || l.from(t, 0) != "old" || l.client.more["new"] != nil || l.orders() != "" {
		t.Errorf("left %+v, told Radarr %q", r, l.orders())
	}
}

// A title that moves between the libraries has other rules from then on.
func TestDropsASwapWhenTheTitleIsNoLongerKept(t *testing.T) {
	t.Parallel()
	l, _ := newKept(t, true, map[int]string{0: "old"})
	l.sends("new", 0.5, []int{0}, "new/new.mkv")
	key := l.swapTo(t, partOf("new", 0))
	l.goOn(time.Minute)
	l.titles[0]["tags"] = []int{7}
	l.goOn(5 * time.Minute)
	if r, there := l.pending(t, key); there && !r.Settled() || l.from(t, 0) != "old" {
		t.Errorf("still swapping: %+v, file from %q", r, l.from(t, 0))
	}
}

func TestOffersCopiesOfWhatIsKept(t *testing.T) {
	t.Parallel()
	for free, want := range map[int64]error{1 << 40: nil, 1: ErrNoRoom} {
		l, _ := newKept(t, true, map[int]string{0: "old"})
		l.free = free
		l.single = map[string][]obj{"movie": {with(release("new", 50), obj{"infoHash": "new", "size": 5000})}}
		var o Offered
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			var err error
			if o, err = l.OfferSwap(t.Context(), kindFilm, 1, "", 0); err != nil {
				t.Fatal(err)
			}
			if !o.Searching {
				break
			}
		}
		if len(o.Choices) != 1 || !o.Ours["old"] {
			t.Fatalf("offered %+v", o)
		}
		if err := l.Swap(t.Context(), kindFilm, 1, Picked{Choice: o.Choices[0].ID}); !errors.Is(err, want) {
			t.Errorf("with %d free: %v", free, err)
		}
		r, there := l.pending(t, "movie/1")
		if there != (want == nil) || there && !r.Theirs {
			t.Errorf("with %d free: noted %+v", free, r)
		}
	}
}

func TestGetsWhatIsMissingOfATitleThatIsKept(t *testing.T) {
	t.Parallel()
	show := func(change func(l *living)) *living {
		l, _ := newKept(t, false, map[int]string{101: "old", 102: "old", 103: "", 104: ""})
		l.episodes[1]["hasFile"], l.episodes[1]["episodeFileId"], l.episodes[1]["monitored"] = false, 0, false // deleted
		l.episodes[3]["monitored"] = false                                                                     // never wanted
		change(l)
		return l
	}
	for name, c := range map[string]struct {
		l    *living
		kind string
		want string
		err  error
	}{
		"episodes": {show(func(*living) {}), kindShow, "monitored true [102 103]; SeasonSearch 1", nil},
		"beside a copy that was picked": {
			show(func(l *living) { l.episodes[0]["monitored"] = false }), kindShow, "monitored true [102 103]; EpisodeSearch [102 103]", nil,
		},
		"of a show that is off": {
			show(func(l *living) { l.titles[0]["monitored"] = false }), kindShow, "monitored true [102]; monitored false [101 103 104]; EpisodeSearch [102]", nil,
		},
		"nothing": {
			show(func(l *living) {
				l.episodes = l.episodes[:1]
			}), kindShow, "", ErrNothingToGet,
		},
	} {
		if err := c.l.GetAgain(t.Context(), c.kind, 1); !errors.Is(err, c.err) {
			t.Errorf("%s: %v", name, err)
		}
		if got := c.l.orders(); got != c.want {
			t.Errorf("%s: told the app %q", name, got)
		}
	}
	l, _ := newKept(t, true, nil)
	if err := l.GetAgain(t.Context(), kindFilm, 1); err != nil || l.orders() != "monitored true [1]; MoviesSearch [1]" {
		t.Errorf("a film: %v, told Radarr %q", err, l.orders())
	}
	l, _ = newKept(t, true, map[int]string{0: "old"})
	if err := l.GetAgain(t.Context(), kindFilm, 1); !errors.Is(err, ErrNothingToGet) || l.orders() != "" {
		t.Errorf("a film that is there: %v, told Radarr %q", err, l.orders())
	}
}

func TestLooksAgainForWhatAKeptSwapLost(t *testing.T) {
	t.Parallel()
	l, _ := newKept(t, false, map[int]string{101: "old"})
	m := &mover{Supervisor: l.Supervisor, swap: store.Replacing{Kind: kindShow, ID: 1, Theirs: true}}
	if err := m.findAgainByApp(serverWide(t.Context()), []store.Moving{{Episode: 101}}); err != nil {
		t.Fatal(err)
	}
	if got := l.orders(); got != "monitored true [101]; EpisodeSearch [101]" {
		t.Errorf("told Sonarr %q", got)
	}
}
