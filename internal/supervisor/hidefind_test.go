package supervisor

import (
	"cmp"
	"encoding/gob"
	"fmt"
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
	name                         string
	knobs                        feed.Knobs
	liked, likely                int
	most, started, listed, share float64
	each                         bool
}

// comeback is how well a hidden title came back.
type comeback struct {
	place float64 // from 0 for the first of its kind to 1 for the last
	alike float64 // the same among those that about as many people know
	pool  bool    // whether it's among the candidates
	page  bool    // whether the page shows it
}

// watcher is somebody whose titles are hidden one at a time.
type watcher struct {
	*recording
	learner *learner
	hide    map[string][]feed.Key // by where each is from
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
	out := &watcher{recording: r, learner: l, hide: map[string][]feed.Key{}}
	for key, v := range l.seen {
		_, wanted := l.wanted[key]
		from := ""
		switch {
		case r.About[key].Title.Name == "": // nobody could find it
		case v.watched && v.like(key.Kind, r.Now, config.Default().ForYou) >= 0.8:
			from = map[string]string{kindFilm: "films", kindShow: "shows"}[key.Kind]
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
	l.seen, l.wanted, l.held = without(l.seen, key), without(l.wanted, key), without(l.held, key)
	l.marks = slices.DeleteFunc(slices.Clone(l.marks), func(m store.Marked) bool { return m.Kind == key.Kind && m.ID == key.ID })
	in := v.In
	in.Now = v.Now
	in.Library, in.Listed, in.PickUp, in.Rewatch, in.Shown = without(in.Library, key), without(in.Listed, key), nil, nil, nil
	in.Tastes = nil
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
	at := map[feed.Key]*feed.Taste{}
	for i := range in.Tastes {
		at[in.Tastes[i].Key] = &in.Tastes[i]
	}
	for k, a := range v.About {
		if hidden[k] {
			continue
		}
		for _, from := range a.Similar {
			if t := at[from]; t != nil && !slices.ContainsFunc(t.Leads, func(o feed.Lead) bool { return o.Key == k }) {
				t.Leads = append(t.Leads, feed.Lead{Key: k, Strength: backStrength})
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
	_, out.pool = page[key]
	in.Titles = page
	for _, row := range feed.Build(in, feedKept) {
		for _, p := range row.Picks[:min(len(row.Picks), feedShown)] {
			out.page = out.page || p.Key == key
		}
	}
	return out
}

// run hides each title in turn. The order is the same for every trial.
func (v *watcher) run(tr trial) map[string][]comeback {
	feed.Try, maxLiked, maxLikely, likedMost, justStarted, eachKind = tr.knobs, tr.liked, tr.likely, tr.most, tr.started, tr.each
	out := map[string][]comeback{}
	var wait sync.WaitGroup
	slots := make(chan struct{}, runtime.NumCPU())
	for from, keys := range v.hide {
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

var sources = []string{"films", "shows", "watchlist", "kept"}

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

func share(all []comeback, of func(comeback) bool) float64 {
	n := 0.0
	for _, f := range all {
		if of(f) {
			n++
		}
	}
	return 100 * n / float64(max(len(all), 1))
}

func onPage(f comeback) bool { return f.page }
func inPool(f comeback) bool { return f.pool }

// swapped is how many more a trial shows than the first, and by how many standard errors.
func swapped(got, first []comeback) string {
	more, less := 0.0, 0.0
	for i := range got {
		if got[i].page && !first[i].page {
			more++
		} else if !got[i].page && first[i].page {
			less++
		}
	}
	return fmt.Sprintf("+%.0f-%.0f (%+.1f)", more, less, (more-less)/math.Sqrt(max(more+less, 1)))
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
		fmt.Fprintf(&b, "\n  %-9s page %4.1f%% %s | pool %4.1f%% | all %4.1f%% %s | same-fame %4.1f%% %s", from, share(all, onPage), swapped(all, first[from]), share(all, inPool), middle(placed), gain(all, first[from], placed), middle(among), gain(all, first[from], among))
	}
	return b.String()
}

func usual() trial {
	return trial{name: "now", knobs: feed.Now, liked: maxLiked, likely: maxLikely, most: likedMost, started: justStarted}
}

func trials() []trial {
	out := []trial{usual()}
	add := func(name string, change func(*trial)) {
		tr := usual()
		tr.name = name
		change(&tr)
		out = append(out, tr)
	}
	add("no limit on alike", func(t *trial) { t.knobs.MostAlike = 99 })
	add("rows by match", func(t *trial) { t.knobs.ByMatch = true })
	add("60, half each", func(t *trial) { t.each = true })
	add("120", func(t *trial) { t.liked = 120 })
	add("120, half each", func(t *trial) { t.liked, t.each = 120, true })
	add("240", func(t *trial) { t.liked = 240 })
	add("candidates 600", func(t *trial) { t.likely = 600 })
	add("candidates 1000", func(t *trial) { t.likely = 1000 })
	add("120, half each, candidates 600", func(t *trial) { t.liked, t.each, t.likely = 120, true, 600 })
	add("long shows up to 1.6", func(t *trial) { t.most = 1.6 })
	add("long shows up to 1.3", func(t *trial) { t.most = 1.3 })
	add("started 0.6", func(t *trial) { t.started = 0.6 })
	add("started 0.8", func(t *trial) { t.started = 0.8 })
	add("reviews 4", func(t *trial) { t.knobs.Review = 4 })
	add("people 1", func(t *trial) { t.knobs.People = 1 })
	add("people 2.5", func(t *trial) { t.knobs.People = 2.5 })
	add("near 3", func(t *trial) { t.knobs.Near = 3 })
	add("nearest 3", func(t *trial) { t.knobs.Nearest = 3 })
	add("nearest 10", func(t *trial) { t.knobs.Nearest = 10 })
	add("more variety", func(t *trial) { t.knobs.SameGenre, t.knobs.SameLead = 0.5, 0.8 })
	add("less variety", func(t *trial) { t.knobs.SameGenre, t.knobs.SameLead = 0.1, 0.2 })
	add("120, half each, candidates 600, shows up to 1.6, started 0.6", func(t *trial) { t.liked, t.each, t.likely, t.most, t.started = 120, true, 600, 1.6, 0.6 })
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
	was := usual()
	defer func() {
		feed.Try, maxLiked, maxLikely, likedMost, justStarted, eachKind = was.knobs, was.liked, was.likely, was.most, was.started, was.each
	}()
	v := r.viewer(s)
	fmt.Printf("known of: %d titles\n", len(r.About))
	for _, from := range sources {
		fmt.Printf("%s: %d titles\n", from, len(v.hide[from]))
	}
	all := trials()
	others := r.invented(s)
	names := slices.Sorted(maps.Keys(others))
	fmt.Printf("invented: %v\n", names)
	watched := func(got map[string][]comeback) []comeback { return slices.Concat(got["films"], got["shows"]) }
	var base map[string][]comeback
	theirs := map[string][]comeback{}
	for i, tr := range all {
		start := time.Now()
		got := v.run(tr)
		if i == 0 {
			base = got
		}
		fmt.Printf("\n%s%s", tr.name, line(got, base))
		for _, n := range names {
			got := watched(others[n].run(tr))
			if i == 0 {
				theirs[n] = got
			}
			fmt.Printf("\n  ~ %-12s page %3.0f%% %s | pool %3.0f%% | all %s | same-fame %s", n, share(got, onPage), swapped(got, theirs[n]), share(got, inPool), gain(got, theirs[n], placed), gain(got, theirs[n], among))
		}
		fmt.Printf("\n  (%.0f s)\n", time.Since(start).Seconds())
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
	now := v.run(usual())
	if got := mean(now["films"]); got > 0.15 {
		t.Errorf("what goes with the history comes back at %v", got)
	}
	if _, err := os.Stat(os.Getenv("HOME")); err == nil && testing.Verbose() {
		hideAndFind(r, h.Supervisor)
	}
}
