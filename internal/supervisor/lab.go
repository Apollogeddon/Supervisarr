package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/feedold"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// Lab prints what the old and new rules suggest. It is for trying them out, and won't be merged.
func (s *Supervisor) Lab(ctx context.Context, w io.Writer) error {
	if !s.cfg.DryRun {
		return errors.New("the lab only runs dry")
	}
	marks, err := s.store.Marks(ctx)
	if err != nil {
		return err
	}
	l := &learner{Supervisor: s, marks: marks, seen: map[feed.Key]*viewing{}, wanted: map[feed.Key]int{}, held: map[feed.Key]bool{}, owned: map[owned]bool{}}
	if err := l.learn(ctx); err != nil {
		return err
	}
	old, err := l.oldInput(ctx)
	if err != nil {
		return err
	}
	in, err := l.input(ctx)
	if err != nil {
		return err
	}
	rows, genres, err := l.build(ctx, &in)
	if err != nil {
		return err
	}
	var before, after, alone []labRow
	for i, r := range feedold.Build(old, feedold.Sizes{Top: 30, Row: 18}) {
		most := 12
		if i == 0 {
			most = 20
		}
		row := labRow{heading: r.Heading}
		for _, p := range r.Picks[:min(len(r.Picks), most)] {
			row.picks = append(row.picks, labPick(p.Kind, p.Name, p.Year, p.Score, p.Reason))
		}
		before = append(before, row)
	}
	convert := func(rows []feed.Row) []labRow {
		var out []labRow
		for _, r := range rows {
			row := labRow{heading: r.Heading}
			for _, p := range r.Picks[:min(len(r.Picks), feedShown)] {
				row.picks = append(row.picks, labPick(p.Kind, p.Name, p.Year, p.Score, p.Reason))
			}
			out = append(out, row)
		}
		return out
	}
	after, alone = convert(rows), convert(feed.Alone(in, feedShown))

	p := &printer{w: w}
	p.line("# What it learned from\n\nOld rules: %d titles, %d candidates. New rules: %d titles, %d candidates, %d in the library to watch.\n", len(old.Tastes), len(old.Titles), len(in.Tastes), len(in.Titles), len(in.Library))
	p.line("| How much it counts now | Old rules | New rules |\n| :-- | :-- | :-- |")
	var was, now []string
	for _, t := range old.Tastes {
		was = append(was, fmt.Sprintf("%.2f %s", t.Weight(old.Now), t.Name))
	}
	for _, t := range in.Tastes {
		now = append(now, fmt.Sprintf("%.2f %s", t.Weight(in.Now), t.Name))
	}
	p.columns(was, now)
	p.line("\n# The page, side by side\n\n| # | Old rules | New rules |\n| :-- | :-- | :-- |")
	p.columns(flat(before), flat(after))
	p.rows("The new rows, with the reasons", after)
	p.rows("Every group on its own, with titles that other rows may have taken", alone)
	p.genres(in, genres)
	p.hideOne(old, in)
	return p.err
}

type labRow struct {
	heading string
	picks   [][2]string // the title, and why it's there
}

// genres prints how many titles there are of each genre, and what the filter would show.
func (p *printer) genres(in feed.Input, filters []feed.Genre) {
	found, library := map[string]int{}, map[string]int{}
	for _, t := range in.Titles {
		for _, g := range t.Genres {
			found[g]++
		}
	}
	for _, t := range in.Library {
		for _, g := range t.Genres {
			found[g] += 0
			library[g]++
		}
	}
	names := slices.SortedFunc(maps.Keys(found), func(a, b string) int { return cmp.Or(cmp.Compare(found[b], found[a]), cmp.Compare(a, b)) })
	p.line("\n# Genres\n\n%d candidates and %d in the library to watch, of %d genres. %d of them are filters.\n", len(in.Titles), len(in.Library), len(names), len(filters))
	p.line("| Genre | Candidates | In the library | Shown by its filter |\n| :-- | --: | --: | --: |")
	for _, name := range names {
		shown := "not a filter"
		if i := slices.IndexFunc(filters, func(g feed.Genre) bool { return g.Name == name }); i >= 0 {
			n := 0
			for _, row := range filters[i].Rows {
				n += min(len(row.Picks), feedShown)
			}
			shown = fmt.Sprintf("%d in %d rows, filter %d", n, len(filters[i].Rows), i+1)
		}
		p.line("| %s | %d | %d | %s |", name, found[name], library[name], shown)
	}
	for _, g := range filters {
		p.line("\n## Only %s\n", g.Name)
		for _, row := range g.Rows {
			var titles []string
			for _, x := range row.Picks[:min(len(row.Picks), feedShown)] {
				titles = append(titles, x.Name)
			}
			p.line("- **%s:** %s", row.Heading, strings.Join(titles, ", "))
		}
	}
}

func labPick(kind, name string, year int, score float64, reason string) [2]string {
	what := "film"
	if kind == kindShow {
		what = "show"
	}
	return [2]string{fmt.Sprintf("%s (%d, %s, %.1f)", name, year, what, score), reason}
}

func flat(rows []labRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, "**"+r.heading+"**")
		for _, p := range r.picks {
			out = append(out, p[0])
		}
	}
	return out
}

type printer struct {
	w   io.Writer
	err error
}

func (p *printer) line(format string, args ...any) {
	_, err := fmt.Fprintf(p.w, format+"\n", args...)
	p.err = errors.Join(p.err, err)
}

func (p *printer) columns(a, b []string) {
	at := func(x []string, i int) string {
		if i < len(x) {
			return strings.ReplaceAll(x[i], "|", "/")
		}
		return ""
	}
	for i := range max(len(a), len(b)) {
		p.line("| %d | %s | %s |", i+1, at(a, i), at(b, i))
	}
}

func (p *printer) rows(heading string, rows []labRow) {
	p.line("\n# %s", heading)
	for _, r := range rows {
		p.line("\n## %s\n", r.heading)
		for _, x := range r.picks {
			p.line("- %s: %s", x[0], x[1])
		}
	}
}

// hideOne takes out each title that was played and liked, and finds where both rules would have
// put it among the same candidates.
func (p *printer) hideOne(old feedold.Input, in feed.Input) {
	p.line("\n# Hide one\n\nEach title that was played and liked is taken out in turn. The place is where it would come among the candidates of its kind, so lower is better.\n")
	p.line("| Title | Old rules | New rules | Of |\n| :-- | --: | --: | --: |")
	titles := map[feedold.Key]feedold.Title{}
	leads := map[feedold.Key][]feedold.Lead{}
	for k, t := range in.Titles {
		titles[feedold.Key(k)] = oldTitle(t)
	}
	for _, t := range in.Tastes {
		for _, x := range t.Leads {
			leads[feedold.Key(t.Key)] = append(leads[feedold.Key(t.Key)], feedold.Lead{Key: feedold.Key(x.Key), Strength: x.Strength})
		}
	}
	var was, now []int
	for _, hidden := range in.Tastes {
		if hidden.How != feed.Watched && hidden.How != feed.Rated || hidden.Like < 0.5 {
			continue
		}
		a, b := old, in
		key := feedold.Key(hidden.Key)
		a.Titles, b.Titles = maps.Clone(titles), maps.Clone(in.Titles)
		a.Titles[key], b.Titles[hidden.Key] = oldTitle(hidden.Title), hidden.Title
		a.Tastes = nil
		for _, t := range old.Tastes {
			if t.Key != key {
				// The page's leads leave out what was seen, which is what this looks for.
				if full, ok := leads[t.Key]; ok {
					t.Leads = full
				}
				a.Tastes = append(a.Tastes, t)
			}
		}
		b.Tastes = slices.DeleteFunc(slices.Clone(in.Tastes), func(t feed.Taste) bool { return t.Key == hidden.Key })
		x, of := feedold.Place(a, key)
		y, _ := feed.Place(b, hidden.Key)
		shown := fmt.Sprint(y)
		if y == 0 {
			shown, y = "left out", of
		}
		p.line("| %s | %d | %s | %d |", strings.ReplaceAll(hidden.Name, "|", "/"), x, shown, of)
		was, now = append(was, x), append(now, y)
	}
	if len(was) == 0 {
		p.line("\nNothing was played and liked.")
		return
	}
	p.line("\n%d titles. A title that the new rules leave out counts as last.\n\n| | Old rules | New rules |\n| :-- | --: | --: |", len(was))
	slices.Sort(was)
	slices.Sort(now)
	p.line("| Middle place | %d | %d |", was[len(was)/2], now[len(now)/2])
	for _, n := range []int{12, 30, 60} {
		p.line("| In the first %d | %d | %d |", n, within(was, n), within(now, n))
	}
}

func within(places []int, n int) int {
	out := 0
	for _, x := range places {
		if x <= n {
			out++
		}
	}
	return out
}

// What follows is how it was at 0.17.0.

func oldTitle(t feed.Title) feedold.Title {
	out := feedold.Title{Key: feedold.Key(t.Key), Name: t.Name, Released: t.Released, Year: t.Year, Poster: t.Poster, Genres: t.Genres, Franchise: t.Franchise, Score: t.Score, Votes: t.Votes}
	for _, p := range t.People {
		out.People = append(out.People, feedold.Person(p))
	}
	return out
}

func (v viewing) oldLike(kind string) float64 {
	switch {
	case v.rating >= 8:
		return 1.5
	case v.rating >= 6:
		return 1
	case v.rating >= 5:
		return 0.3
	case v.rating > 0:
		return -1
	case kind == kindFilm || v.all:
		return 1
	}
	return min(float64(max(len(v.episodes), v.viewed))/episodesLiked, 1)
}

func (l *learner) oldTastes() []feedold.Taste {
	now := l.now()
	var liked, disliked []feedold.Taste
	add := func(t feedold.Taste) {
		if t.Like > 0 {
			liked = append(liked, t)
		} else {
			disliked = append(disliked, t)
		}
	}
	for key, v := range l.seen {
		t := feedold.Taste{Title: feedold.Title{Key: feedold.Key(key), Name: v.name}, At: v.at}
		_, wanted := l.wanted[key]
		switch {
		case v.rating > 0:
			t.How, t.Like = feedold.Rated, v.oldLike(key.Kind)
		case v.watched:
			t.How, t.Like = feedold.Watched, v.oldLike(key.Kind)
		case wanted:
			t.How, t.Like, t.At = feedold.Listed, 0.4, now
		default:
			continue
		}
		add(t)
	}
	for _, m := range l.marks {
		if m.Mark == store.NotInterested {
			add(feedold.Taste{Title: feedold.Title{Key: feedold.Key{Kind: m.Kind, ID: m.ID}, Name: m.Title}, How: feedold.TurnedDown, Like: -1, At: m.At})
		}
	}
	strongest := func(tastes []feedold.Taste, most int) []feedold.Taste {
		slices.SortFunc(tastes, func(a, b feedold.Taste) int {
			return cmp.Or(cmp.Compare(math.Abs(b.Weight(now)), math.Abs(a.Weight(now))), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
		})
		return tastes[:min(len(tastes), most)]
	}
	return slices.Concat(strongest(liked, 40), strongest(disliked, 20))
}

func (l *learner) oldInput(ctx context.Context) (feedold.Input, error) {
	in := feedold.Input{Now: l.now(), Titles: map[feedold.Key]feedold.Title{}}
	hidden := l.hidden()
	led := map[feed.Key]float64{}
	for _, t := range l.oldTastes() {
		a, err := l.about(ctx, t.ID)
		if err != nil {
			return in, err
		}
		if a.Title == "" {
			continue
		}
		t.Title = oldTitle(newTitle(feed.Key(t.Key), a))
		for _, key := range similar(a) {
			if l.has(key.Kind) && !hidden[key] {
				t.Leads = append(t.Leads, feedold.Lead{Key: feedold.Key(key), Strength: 1})
				led[key] += t.Weight(in.Now)
			}
		}
		in.Tastes = append(in.Tastes, t)
	}
	maps.DeleteFunc(led, func(_ feed.Key, weight float64) bool { return weight <= 0 })
	likely := slices.SortedFunc(maps.Keys(led), func(a, b feed.Key) int {
		return cmp.Or(cmp.Compare(led[b], led[a]), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	popular := l.popular(ctx, hidden)
	for _, key := range popular {
		in.Popular = append(in.Popular, feedold.Key(key))
	}
	for _, key := range slices.Concat(likely[:min(len(likely), maxLikely)], popular) {
		if _, ok := in.Titles[feedold.Key(key)]; ok {
			continue
		}
		a, err := l.about(ctx, key.ID)
		if err != nil {
			return in, err
		}
		if a.Title != "" && l.suggestable(key, a) {
			in.Titles[feedold.Key(key)] = oldTitle(newTitle(key, a))
		}
	}
	return in, nil
}
