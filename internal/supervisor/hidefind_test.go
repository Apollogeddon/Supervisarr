package supervisor

import (
	"cmp"
	"encoding/gob"
	"fmt"
	"hash/fnv"
	"maps"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// trial is one way to weigh and rank.
type trial struct {
	name  string
	w     weights
	knobs feed.Knobs
	hubs  float64 // how much less a title counts that is listed as similar to many
	hop   float64 // how much what is similar to something similar counts
	back  float64 // how much it counts that a candidate lists a title that was liked, rather than the other way
}

// comeback is how well a hidden title came back.
type comeback struct {
	place float64 // from 0 for the first of its kind to 1 for the last
	alike float64 // the same among those that about as many people know
	page  bool    // whether the page shows it
}

// watcher is somebody whose titles are hidden one at a time.
type watcher struct {
	*recording
	learner *learner
	hide    map[string][]feed.Key // by where each is from
	listed  map[feed.Key]int      // how many titles list each as similar
	usual   float64               // how many do as a rule
}

func (r *recording) viewer(s *Supervisor) *watcher {
	l := &learner{Supervisor: s, marks: r.Marks, seen: map[feed.Key]*viewing{}, wanted: r.Wanted, held: r.Held, kept: r.Kept, owned: map[owned]bool{}}
	for key, v := range r.Seen {
		x := &viewing{name: v.Name, year: v.Year, at: v.At, viewed: v.Count, views: v.Views, out: v.Out, each: v.Each, part: v.Part, rating: v.Rating, all: v.All, watched: v.Watched, played: v.Played, marked: v.Marked, episodes: map[spot]bool{}, done: map[spot]bool{}}
		for i := range v.History {
			x.episodes[spot{1, i}] = true
		}
		l.seen[key] = x
	}
	out := &watcher{recording: r, learner: l, hide: map[string][]feed.Key{}, listed: map[feed.Key]int{}}
	all := 0
	for _, a := range r.About {
		for _, k := range a.Similar {
			out.listed[k]++
			all++
		}
	}
	out.usual = float64(all) / float64(max(len(out.listed), 1))
	for key, v := range l.seen {
		_, wanted := l.wanted[key]
		from := ""
		switch {
		case r.About[key].Title.Name == "": // nobody could find it
		case v.watched && v.like(key.Kind, r.Now, config.Default().ForYou) >= 0.8:
			from = "history"
		case v.watched || v.part > 0:
		case wanted:
			from = "watchlist"
		case l.kept[key]:
			from = "kept"
		case l.held[key]:
			from = "streamed"
		}
		if from != "" {
			out.hide[from] = append(out.hide[from], key)
		}
	}
	for _, keys := range out.hide {
		slices.SortFunc(keys, func(a, b feed.Key) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID)) })
	}
	return out
}

func without[V any](m map[feed.Key]V, key feed.Key) map[feed.Key]V {
	out := maps.Clone(m)
	delete(out, key)
	return out
}

func (v *watcher) find(tr trial, key feed.Key) comeback {
	l := *v.learner
	l.weigh = &tr.w
	l.seen, l.wanted, l.held = without(l.seen, key), without(l.wanted, key), without(l.held, key)
	l.marks = slices.DeleteFunc(slices.Clone(l.marks), func(m store.Marked) bool { return m.Kind == key.Kind && m.ID == key.ID })
	in := v.In
	in.Now = v.Now
	in.Library, in.Listed, in.PickUp, in.Rewatch, in.Shown = without(in.Library, key), without(in.Listed, key), nil, nil, nil
	in.Tastes = nil
	liked := map[feed.Key]*feed.Taste{}
	for _, t := range l.tastes() {
		a, ok := v.About[t.Key]
		if !ok {
			continue
		}
		t.Title = a.Title
		for _, k := range a.Similar {
			t.Leads = append(t.Leads, feed.Lead{Key: k, Strength: 1})
		}
		if t.How == feed.Watched || t.How == feed.Rated {
			for _, k := range v.Credits[t.ID] {
				if k != t.Key && !slices.ContainsFunc(t.Leads, func(o feed.Lead) bool { return o.Key == k }) {
					t.Leads = append(t.Leads, feed.Lead{Key: k, Strength: creditStrength, Credits: true})
				}
			}
		}
		in.Tastes = append(in.Tastes, t)
	}
	hidden := l.hidden()
	if tr.back > 0 {
		for i := range in.Tastes {
			liked[in.Tastes[i].Key] = &in.Tastes[i]
		}
		for k, a := range v.About {
			if hidden[k] {
				continue
			}
			for _, from := range a.Similar {
				if t := liked[from]; t != nil && !slices.ContainsFunc(t.Leads, func(o feed.Lead) bool { return o.Key == k }) {
					t.Leads = append(t.Leads, feed.Lead{Key: k, Strength: tr.back})
				}
			}
		}
	}
	if tr.hop > 0 {
		for i := range in.Tastes {
			t := &in.Tastes[i]
			if t.Like <= 0 {
				continue
			}
			direct := map[feed.Key]bool{t.Key: true}
			for _, x := range t.Leads {
				direct[x.Key] = true
			}
			far := map[feed.Key]float64{}
			for _, x := range v.About[t.Key].Similar {
				for _, k := range v.About[x].Similar {
					if !direct[k] && !hidden[k] {
						far[k] += tr.hop
					}
				}
			}
			for k, much := range far {
				t.Leads = append(t.Leads, feed.Lead{Key: k, Strength: min(much, 1)})
			}
		}
	}
	if tr.hubs > 0 {
		for i := range in.Tastes {
			for j := range in.Tastes[i].Leads {
				x := &in.Tastes[i].Leads[j]
				x.Strength *= min(max(math.Pow(v.usual/float64(max(v.listed[x.Key], 1)), tr.hubs), 0.3), 2)
			}
		}
	}
	// Against everything that is known of, which is the same for each trial.
	in.Titles = map[feed.Key]feed.Title{}
	for k, a := range v.About {
		if !hidden[k] {
			in.Titles[k] = a.Title
		}
	}
	var out comeback
	out.place, out.alike = feed.Place(in, key)
	// And as the page does it, with only what the tastes lead to.
	page := map[feed.Key]feed.Title{}
	for _, k := range slices.Concat(l.likely(in, hidden), in.Popular) {
		if a, ok := v.About[k]; ok {
			page[k] = a.Title
		}
	}
	for k, t := range v.In.Titles {
		if t.Released.After(v.Now) {
			page[k] = t
		}
	}
	in.Titles = page
	for _, row := range feed.Build(in, feedKept) {
		for _, p := range row.Picks[:min(len(row.Picks), feedShown)] {
			out.page = out.page || p.Key == key
		}
	}
	return out
}

// run hides each title in turn. Each half has the same titles for every trial.
func (v *watcher) run(tr trial, half int) map[string][]comeback {
	feed.Try = tr.knobs
	out := map[string][]comeback{}
	var wait sync.WaitGroup
	slots := make(chan struct{}, runtime.NumCPU())
	for from, keys := range v.hide {
		keys = slices.DeleteFunc(slices.Clone(keys), func(k feed.Key) bool { return half >= 0 && halfOf(k) != half })
		got := make([]comeback, len(keys))
		out[from] = got
		for i, key := range keys {
			wait.Add(1)
			slots <- struct{}{}
			go func() {
				defer func() { <-slots; wait.Done() }()
				got[i] = v.find(tr, key)
			}()
		}
	}
	wait.Wait()
	return out
}

func halfOf(k feed.Key) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(k.ID))
	return int(h.Sum32()>>7) % 2
}

var sources = []string{"history", "watchlist", "kept", "streamed"}

func worth(place float64) float64 { return -math.Log(place + 0.002) } // the top counts the most

// gain is how much better a trial did than the first, and by how many standard errors.
func gain(got, first []comeback, of func(comeback) float64) string {
	n, sum, squares := float64(len(got)), 0.0, 0.0
	for i, f := range got {
		d := worth(of(f)) - worth(of(first[i]))
		sum += d
		squares += d * d
	}
	mean := sum / max(n, 1)
	if math.Abs(mean) < 1e-9 {
		return "+0.000 (+0.0)"
	}
	return fmt.Sprintf("%+5.3f (%+.1f)", mean, mean/math.Sqrt(max(squares/n-mean*mean, 1e-12)/n))
}

func shown(all []comeback) float64 {
	n := 0.0
	for _, f := range all {
		if f.page {
			n++
		}
	}
	return 100 * n / float64(max(len(all), 1))
}

func placed(f comeback) float64 { return f.place }
func among(f comeback) float64  { return f.alike }

func line(got, first map[string][]comeback) string {
	var b strings.Builder
	for _, from := range sources {
		all := got[from]
		if len(all) < 5 {
			continue
		}
		middle := func(of func(comeback) float64) float64 {
			var out []float64
			for _, f := range all {
				out = append(out, of(f))
			}
			slices.Sort(out)
			return 100 * out[len(out)/2]
		}
		fmt.Fprintf(&b, " | %s page %.1f%% all %.1f%% %s same-fame %.1f%% %s", from, shown(all), middle(placed), gain(all, first[from], placed), middle(among), gain(all, first[from], among))
	}
	return b.String()
}

// before is how what was watched was weighed up to 0.42.
func before(now time.Time) func(feed.Taste, *viewing) feed.Taste {
	return func(t feed.Taste, v *viewing) feed.Taste {
		episodes := len(v.episodes)
		if !v.played {
			episodes = v.count()
		}
		watched := 1.0
		if t.Kind == kindFilm {
			if v.part > 0 {
				t.Like = 0
				return t
			}
			if v.views > 1 {
				watched = 1.3
			}
		} else if liked := float64(episodes) / 6; liked > 1 {
			watched = min(1+math.Log2(liked)/4, likedMost)
		} else if !v.all {
			watched = liked
			if episodes <= episodesTried && now.Sub(v.at) > 60*24*time.Hour {
				watched = 0
			}
		}
		switch ticked := !v.played && (v.marked || now.Sub(v.at) < learnFrom); {
		case v.rating >= 8:
			t.Like = max(watched, 1) + 0.5
		case v.rating >= 6:
			t.Like = max(watched, 1)
		case v.rating > 0:
		case ticked:
			t.Like, t.At = min(watched, 0.3)*0.5, now
		default:
			t.Like = watched
		}
		return t
	}
}

func trials(now time.Time) []trial {
	as := func(name string, change func(*trial)) trial {
		tr := trial{name: name, w: weighNow, knobs: feed.Now}
		if change != nil {
			change(&tr)
		}
		return tr
	}
	lib := weights{listed: likeListed, kept: 0.2, most: 150, share: 0.5}
	both := lib
	both.listed = 0.3
	out := []trial{
		as("now", nil),
		as("as in 0.42", func(t *trial) { t.w.viewed = before(now) }),
		as("library 0.2", func(t *trial) { t.w = lib }),
		as("library 0.2, watchlist 0.3", func(t *trial) { t.w = both }),
		as("rows by match", func(t *trial) { t.knobs.ByMatch = true }),
	}
	alone := map[string]func(*trial){
		"known x1.5": func(t *trial) { t.knobs.Known = 1.5 }, "known x2": func(t *trial) { t.knobs.Known = 2 },
		"reviews x1.5": func(t *trial) { t.knobs.Review = 1.5 }, "reviews x2": func(t *trial) { t.knobs.Review = 2 },
		"leads half 2": func(t *trial) { t.knobs.Half = 2 }, "leads half 3": func(t *trial) { t.knobs.Half = 3 }, "leads half 3 x1.3": func(t *trial) { t.knobs.Half, t.knobs.Lead = 3, 1.3 },
		"both ways 0.5": func(t *trial) { t.back = 0.5 }, "both ways 1, half 2": func(t *trial) { t.back, t.knobs.Half = 1, 2 },
		"hubs 0.25": func(t *trial) { t.hubs = 0.25 }, "hubs 0.5": func(t *trial) { t.hubs = 0.5 },
		"two steps 0.1": func(t *trial) { t.hop = 0.1 }, "two steps 0.2, half 2": func(t *trial) { t.hop, t.knobs.Half = 0.2, 2 },
		"near 1": func(t *trial) { t.knobs.Near = 1 }, "near 2": func(t *trial) { t.knobs.Near = 2 }, "near 2, genres x0.5": func(t *trial) { t.knobs.Near, t.knobs.Genre = 2, 0.5 }, "near 3, genres x0": func(t *trial) { t.knobs.Near, t.knobs.Genre = 3, 0 },
	}
	for _, name := range slices.Sorted(maps.Keys(alone)) {
		out = append(out, as(name, alone[name]))
	}
	// Together, each with the library and the watchlist.
	with := func(name string, change func(*trial)) {
		out = append(out, as("all: "+name, func(t *trial) { t.w = both; change(t) }))
	}
	with("half 2", func(t *trial) { t.knobs.Half = 2 })
	with("half 2, reviews x1.5", func(t *trial) { t.knobs.Half, t.knobs.Review = 2, 1.5 })
	with("half 2, reviews x1.5, known x1.5", func(t *trial) { t.knobs.Half, t.knobs.Review, t.knobs.Known = 2, 1.5, 1.5 })
	with("half 2, reviews x1.5, both ways 0.5", func(t *trial) { t.knobs.Half, t.knobs.Review, t.back = 2, 1.5, 0.5 })
	with("half 2, reviews x1.5, near 2, genres x0.5", func(t *trial) { t.knobs.Half, t.knobs.Review, t.knobs.Near, t.knobs.Genre = 2, 1.5, 2, 0.5 })
	with("half 2, reviews x1.5, both ways 0.5, near 2, genres x0.5", func(t *trial) {
		t.knobs.Half, t.knobs.Review, t.back, t.knobs.Near, t.knobs.Genre = 2, 1.5, 0.5, 2, 0.5
	})
	with("half 2, reviews x1.5, two steps 0.1, both ways 0.5", func(t *trial) { t.knobs.Half, t.knobs.Review, t.hop, t.back = 2, 1.5, 0.1, 0.5 })
	return out
}

// invented is viewers made from the same titles, who like something else, as nothing may suit just one person.
func (r *recording) invented(s *Supervisor) map[string]*watcher {
	by := map[string][]feed.Key{}
	keys := slices.SortedFunc(maps.Keys(r.About), func(a, b feed.Key) int {
		return cmp.Or(cmp.Compare(r.About[b].Title.Votes, r.About[a].Title.Votes), cmp.Compare(a.ID, b.ID))
	})
	for _, k := range keys {
		t := r.About[k].Title
		if t.Released.IsZero() || t.Released.After(r.Now) {
			continue
		}
		for _, g := range t.Genres {
			by[g] = append(by[g], k)
		}
	}
	out := map[string]*watcher{}
	make1 := func(name string, from []feed.Key, watched, library int) {
		if len(from) < 3*(watched+library)/2 {
			return
		}
		x := *r
		x.Seen, x.Wanted, x.Held, x.Kept, x.Marks = map[feed.Key]taped{}, map[feed.Key]int{}, map[feed.Key]bool{}, map[feed.Key]bool{}, nil
		x.In.Library, x.In.Listed, x.In.Waiting = map[feed.Key]feed.Title{}, map[feed.Key]bool{}, map[string]time.Time{}
		// Most like what is well known, and not all of it.
		for i, k := range from {
			if i%3 == 2 {
				continue
			}
			t := x.About[k].Title
			v := taped{Name: t.Name, Year: t.Year, At: r.Now.AddDate(0, 0, -11*len(x.Seen))}
			if len(x.Seen) < watched {
				v.Watched, v.Played, v.Count, v.History, v.Out, v.Views = true, true, 10, 10, 10, 1
			} else if len(x.Seen) < watched+library {
				x.Held[k], x.Kept[k] = true, true
			} else {
				break
			}
			x.Seen[k] = v
		}
		out[name] = x.viewer(s)
	}
	for _, g := range []string{"Horror", "Romance", "Crime", "Children", "Documentary", "Sci-Fi", "Comedy", "Anime", "Family"} {
		make1(g, by[g], 30, 20)
	}
	make1("somebody new", by["Thriller"], 4, 20)
	return out
}

// TestHideAndFind hides each title that somebody watched, wants or has, and looks whether For You would suggest it. It
// needs a file that SUPERVISARR_RECORD made, and prints only numbers.
func TestHideAndFind(t *testing.T) {
	name := os.Getenv("SUPERVISARR_RECORDING")
	if name == "" {
		t.Skip("there is no recording")
	}
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var r recording
	if err := gob.NewDecoder(f).Decode(&r); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, &fakeArr{}, &fakeArr{}, nil, nil)
	h.Supervisor.now = func() time.Time { return r.Now }
	hideAndFind(&r, h.Supervisor)
}

func hideAndFind(r *recording, s *Supervisor) {
	defer func() { feed.Try = feed.Now }()
	v := r.viewer(s)
	fmt.Printf("known of: %d titles\n", len(r.About))
	for _, from := range sources {
		tune := 0
		for _, k := range v.hide[from] {
			tune += 1 - halfOf(k)
		}
		fmt.Printf("%s: %d titles, %d to tune on\n", from, len(v.hide[from]), tune)
	}
	all := trials(r.Now)
	others := r.invented(s)
	names := slices.Sorted(maps.Keys(others))
	fmt.Printf("invented: %v\n", names)
	base := [2]map[string][]comeback{v.run(all[0], 0), v.run(all[0], 1)}
	theirs := map[string]map[string][]comeback{}
	for _, n := range names {
		theirs[n] = others[n].run(all[0], -1)
	}
	for _, tr := range all {
		fmt.Printf("\n%s\n  tune %s\n  prove%s\n  others", tr.name, line(v.run(tr, 0), base[0]), line(v.run(tr, 1), base[1]))
		for _, n := range names {
			got, was := others[n].run(tr, -1)["history"], theirs[n]["history"]
			fmt.Printf(" | %s page %.0f%% all %s same-fame %s", n, shown(got), gain(got, was, placed), gain(got, was, among))
		}
		fmt.Println()
	}
}

// TestReplay makes sure that a recording finds what it should.
func TestReplay(t *testing.T) {
	f, h := some(t, nil)
	_ = f
	r := &recording{Now: testNow, Seen: map[feed.Key]taped{}, Wanted: map[feed.Key]int{}, Held: map[feed.Key]bool{}, Kept: map[feed.Key]bool{}, About: map[feed.Key]described{}}
	// Two circles of titles that list one another: one that was watched, and one that is only in the library.
	for i := range 600 {
		circle := i % 20
		k := feed.Key{Kind: kindFilm, ID: fmt.Sprint(i)}
		d := described{Title: feed.Title{Key: k, Name: "Title " + k.ID, Year: 2020, Released: testNow.AddDate(-2, 0, 0), Score: 7.5, Votes: 30000, Genres: []string{"Drama"}}}
		for j := range 9 {
			d.Similar = append(d.Similar, feed.Key{Kind: kindFilm, ID: fmt.Sprint((i + 20*(j+1)) % 600)})
		}
		r.About[k] = d
		switch {
		case circle == 1 && i%3 == 0:
			r.Seen[k] = taped{Name: d.Title.Name, Watched: true, Played: true, Views: 1, At: testNow.AddDate(0, 0, -i)}
		case circle == 2 && i%3 == 0:
			r.Seen[k], r.Held[k], r.Kept[k] = taped{Name: d.Title.Name}, true, true
		}
	}
	for key, x := range r.Seen { // as the app keeps of everything
		r.Marks = append(r.Marks, store.Marked{Kind: key.Kind, ID: key.ID, Title: x.Name, Mark: store.Had})
	}
	v := r.viewer(h.Supervisor)
	mean := func(all []comeback) (out float64) {
		for _, x := range all {
			out += x.place / float64(len(all))
		}
		return out
	}
	now := v.run(trial{w: weighNow, knobs: feed.Now}, -1)
	if got := mean(now["history"]); got > 0.15 {
		t.Errorf("what goes with the history comes back at %v", got)
	}
	with := v.run(trial{w: weights{kept: 0.2, most: 60, share: 1}, knobs: feed.Now}, -1)
	if a, b := mean(now["kept"]), mean(with["kept"]); b > a/2 || len(now["kept"]) != 10 {
		t.Errorf("what goes with the library comes back at %v, and %v when that counts", a, b)
	}
	if _, err := os.Stat(os.Getenv("HOME")); err == nil && testing.Verbose() {
		hideAndFind(r, h.Supervisor)
	}
}

func TestRecordsWhatAFeedIsMadeFrom(t *testing.T) {
	to := t.TempDir() + "/recording"
	t.Setenv("SUPERVISARR_RECORD", to)
	f := &fakeCatalogue{
		held:      []obj{film("f1", obj{"viewCount": 1, "lastViewedAt": lastSeen(3)}), film("f2", nil)},
		watchlist: []string{"f3"},
		similar:   map[string][]string{"f1": {"f4", "f5", "f6"}, "f2": {"f7", "f8", "f9"}},
	}
	h := f.harness(t, &fakeArr{}, nil, nil)
	h.refresh(t)
	file, err := os.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var r recording
	if err := gob.NewDecoder(file).Decode(&r); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"f1", "f2", "f3", "f4", "f7"} { // the last is only led to by the library
		if r.About[feed.Key{Kind: kindFilm, ID: id}].Title.Name == "" {
			t.Errorf("nothing about %s", id)
		}
	}
	v := r.viewer(h.Supervisor)
	if len(v.hide["history"]) != 1 || len(v.hide["watchlist"]) != 1 || len(v.hide["kept"]) != 1 {
		t.Errorf("hides %v", v.hide)
	}
}
