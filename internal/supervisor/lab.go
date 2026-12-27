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
	"github.com/Apollogeddon/supervisarr/internal/plex"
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
	oldTitles := map[feedold.Key]feedold.Title{}
	for key := range in.Titles {
		if oldTitles[feedold.Key(key)], err = l.oldAbout(ctx, key); err != nil {
			return err
		}
	}
	for _, t := range in.Tastes {
		if oldTitles[feedold.Key(t.Key)], err = l.oldAbout(ctx, t.Key); err != nil {
			return err
		}
	}
	var before, after []labRow
	for i, r := range feedold.Build(old, feedold.Sizes{Top: 30, Row: 18}) {
		most := 12
		if i == 0 {
			most = 20
		}
		row := labRow{heading: r.Heading}
		for _, p := range r.Picks[:min(len(r.Picks), most)] {
			row.picks = append(row.picks, labPick(p.Kind, p.Name, p.Year, p.Score, p.Votes, p.Reason))
		}
		before = append(before, row)
	}
	convert := func(rows []feed.Row) []labRow {
		var out []labRow
		for _, r := range rows {
			row := labRow{heading: r.Heading}
			for _, p := range r.Picks[:min(len(r.Picks), feedShown)] {
				row.picks = append(row.picks, labPick(p.Kind, p.Name, p.Year, p.Score, p.Votes, p.Reason))
			}
			out = append(out, row)
		}
		return out
	}
	after = convert(rows)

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
	p.rows("What the page shows in each group", after)
	p.line("\n# How many titles each group has\n\nOn its own means without the titles that other groups take. A group with too few on the page is left out of it.\n\n| Group | On the page | On its own |\n| :-- | --: | --: |")
	onPage := map[string]int{}
	for _, row := range rows {
		onPage[row.Heading] = min(len(row.Picks), feedShown)
	}
	own := map[string]bool{}
	for _, row := range feed.Alone(in, 1000) {
		own[row.Heading] = true
		p.line("| %s | %d | %d |", row.Heading, onPage[row.Heading], len(row.Picks))
	}
	for _, row := range rows {
		if !own[row.Heading] {
			p.line("| %s | %d | more, after groups above it had too few |", row.Heading, onPage[row.Heading])
		}
	}
	p.sources(in)
	p.fromCredits(in, rows, genres)
	if err := l.withoutFile(ctx, p); err != nil {
		return err
	}
	p.genres(in, genres)
	p.hideOne(old, in, oldTitles)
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

func labPick(kind, name string, year int, score float64, votes int, reason string) [2]string {
	what := "film"
	if kind == kindShow {
		what = "show"
	}
	return [2]string{fmt.Sprintf("%s (%d, %s, %.1f, %d IMDb votes)", name, year, what, score, votes), reason}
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

// fromCredits prints the candidates that nothing but the people in them leads to, and where the page
// shows them.
func (p *printer) fromCredits(in feed.Input, rows []feed.Row, genres []feed.Genre) {
	only, asked := map[feed.Key]bool{}, 0
	for _, t := range in.Tastes {
		some := false
		for _, x := range t.Leads {
			if _, ok := in.Titles[x.Key]; ok && x.Credits {
				only[x.Key] = true
			}
			some = some || x.Credits
		}
		if some {
			asked++
		}
	}
	for _, t := range in.Tastes {
		for _, x := range t.Leads {
			if !x.Credits {
				delete(only, x.Key)
			}
		}
	}
	for _, key := range in.Popular {
		delete(only, key)
	}
	p.line("\n# By the same people\n\n%d titles led to others by the same people. %d of the %d candidates came only from there. On the page:\n", asked, len(only), len(in.Titles))
	shown := func(where string, rows []feed.Row) {
		for _, row := range rows {
			for _, x := range row.Picks[:min(len(row.Picks), feedShown)] {
				if only[x.Key] && !row.Ready {
					p.line("- %s%s: %s (%s)", where, row.Heading, x.Name, x.Reason)
				}
			}
		}
	}
	shown("", rows)
	for _, g := range genres {
		shown("Only "+g.Name+", ", g.Rows)
	}
}

// sources prints how many candidates come from each taste.
func (p *printer) sources(in feed.Input) {
	p.line("\n# Where the candidates come from\n\n| Title | Its first genres | Similar titles | Of those, candidates | By the same people |\n| :-- | :-- | --: | --: | --: |")
	for _, t := range in.Tastes {
		found, credits := 0, 0
		for _, x := range t.Leads {
			if x.Credits {
				credits++
			} else if _, ok := in.Titles[x.Key]; ok {
				found++
			}
		}
		p.line("| %s | %s | %d | %d | %d |", strings.ReplaceAll(t.Name, "|", "/"), strings.Join(t.Genres[:min(len(t.Genres), 3)], ", "), len(t.Leads)-credits, found, credits)
	}
}

// withoutFile prints what is in a library and can't be played.
func (l *learner) withoutFile(ctx context.Context, p *printer) error {
	if l.cfg.Plex.URL == "" {
		return nil
	}
	p.line("\n# In a library without a file\n\nThese aren't in Ready to watch.\n")
	server := plex.New(l.cfg.Plex.URL, l.cfg.Plex.Token)
	libraries, err := retried(ctx, l.Supervisor, func() ([]plex.Library, error) { return server.Libraries(ctx) })
	if err != nil {
		return err
	}
	found := 0
	for _, lib := range libraries {
		if kindOf(lib.Type) == "" {
			continue
		}
		held, err := retried(ctx, l.Supervisor, func() ([]plex.Held, error) { return server.Contents(ctx, lib) })
		if err != nil {
			return err
		}
		for _, h := range held {
			if !h.Playable() {
				p.line("- %s (%d)", h.Title, h.Year)
				found++
			}
		}
	}
	p.line("\n%d titles.", found)
	return nil
}

// hideOne takes out each title that was played and liked, and finds where both rules would have
// put it among the same candidates.
func (p *printer) hideOne(old feedold.Input, in feed.Input, titles map[feedold.Key]feedold.Title) {
	p.line("\n# Hide one\n\nEach title that was played and liked is taken out in turn. The place is where it would come among the candidates of its kind, so lower is better. The place without rarity is by the new rules if every genre said as much. Parts are what similar titles, genres, people and the rating add to a score, and by the new rules how widely it is known, less what it loses for its years.\n")
	p.line("| Title | Old rules | New rules | Without rarity | Of | Left out for | Old parts | New parts |\n| :-- | --: | --: | --: | --: | :-- | :-- | :-- |")
	leads := map[feedold.Key][]feedold.Lead{}
	for _, t := range in.Tastes {
		for _, x := range t.Leads {
			if x.Credits {
				continue // the old rules had none
			}
			leads[feedold.Key(t.Key)] = append(leads[feedold.Key(t.Key)], feedold.Lead{Key: feedold.Key(x.Key), Strength: x.Strength})
		}
	}
	candidates := map[feedold.Key]feedold.Title{}
	for key := range in.Titles {
		candidates[feedold.Key(key)] = titles[feedold.Key(key)]
	}
	// all has every title but those of a series, and allowed only those that no rule leaves out.
	var all, allowed [3][]int
	out := map[string]int{}
	for _, hidden := range in.Tastes {
		if hidden.How != feed.Watched && hidden.How != feed.Rated || hidden.Like < 0.5 {
			continue
		}
		a, b := old, in
		key := feedold.Key(hidden.Key)
		a.Titles, b.Titles = maps.Clone(candidates), maps.Clone(in.Titles)
		a.Titles[key], b.Titles[hidden.Key] = titles[key], hidden.Title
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
		was, of, parts := feedold.Place(a, key)
		now := feed.Place(b, hidden.Key)
		p.line("| %s | %d | %d | %d | %d | %s | %s | %s |", strings.ReplaceAll(hidden.Name, "|", "/"), was, now.Place, now.Plain, of, now.Out, parts, now.Parts)
		if now.Out != "" {
			out[now.Out]++
		}
		if now.Out == feed.InSeries {
			continue
		}
		last := now
		if now.Out != "" {
			last.Place, last.Plain = of, of
		}
		for i, place := range []int{was, last.Place, last.Plain} {
			all[i] = append(all[i], place)
			if now.Out == "" {
				allowed[i] = append(allowed[i], place)
			}
		}
	}
	for _, why := range slices.Sorted(maps.Keys(out)) {
		p.line("\n%d left out for: %s.", out[why], why)
	}
	p.summary("All but the films with an earlier one first, which are left out on purpose. Others that a rule leaves out count as last.", all)
	p.summary("Only those that no rule leaves out, so this is just how well they rank.", allowed)
}

func (p *printer) summary(what string, places [3][]int) {
	if len(places[0]) == 0 {
		p.line("\nNothing was played and liked.")
		return
	}
	p.line("\n%s %d titles.\n\n| | Old rules | New rules | Without rarity |\n| :-- | --: | --: | --: |", what, len(places[0]))
	for i := range places {
		slices.Sort(places[i])
	}
	half := len(places[0]) / 2
	p.line("| Middle place | %d | %d | %d |", places[0][half], places[1][half], places[2][half])
	for _, n := range []int{12, 30, 60} {
		p.line("| In the first %d | %d | %d | %d |", n, within(places[0], n), within(places[1], n), within(places[2], n))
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
		out.People = append(out.People, feedold.Person{Name: p.Name, Maker: p.Maker})
	}
	return out
}

// oldAbout reads about a title as the old rules did, with the directors of a show's episodes.
func (l *learner) oldAbout(ctx context.Context, key feed.Key) (feedold.Title, error) {
	a, err := l.about(ctx, key.ID)
	out := oldTitle(newTitle(key, a))
	out.People = nil
	for _, p := range a.Makers {
		out.People = append(out.People, feedold.Person{Name: p.Name, Maker: true})
	}
	for _, p := range a.Cast[:min(len(a.Cast), 5)] {
		if !slices.ContainsFunc(out.People, func(x feedold.Person) bool { return x.Name == p.Name }) {
			out.People = append(out.People, feedold.Person{Name: p.Name})
		}
	}
	return out, err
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
		if t.Title, err = l.oldAbout(ctx, feed.Key(t.Key)); err != nil {
			return in, err
		}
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
	for _, key := range slices.Concat(likely[:min(len(likely), 200)], popular) {
		if _, ok := in.Titles[feedold.Key(key)]; ok {
			continue
		}
		a, err := l.about(ctx, key.ID)
		if err != nil {
			return in, err
		}
		if a.Title != "" && l.suggestable(key, a) {
			if in.Titles[feedold.Key(key)], err = l.oldAbout(ctx, key); err != nil {
				return in, err
			}
		}
	}
	return in, nil
}
