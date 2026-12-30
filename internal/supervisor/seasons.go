package supervisor

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/arr"
)

// Which seasons Sonarr is to have of a show that it looks after. Sonarr notes that for every episode, so the
// ones that the user left as they were keep what each of their episodes says.

// ErrNoSeason means that a show doesn't have a season.
var ErrNoSeason = errors.New("the show has no such season")

// Wants is what Sonarr downloads of a show.
type Wants struct {
	Seasons []SeasonWanted // those that something is out of
	New     bool           // whether it's to have the episodes that aren't out yet, and seasons to come
}

// SeasonWanted is a season that is out, at least in part.
type SeasonWanted struct {
	Number, Out, Here int
	On                bool // whether Sonarr is to have any of it
}

func (w Wants) on(season int) (on, known bool) {
	i := slices.IndexFunc(w.Seasons, func(s SeasonWanted) bool { return s.Number == season })
	return i >= 0 && w.Seasons[i].On, i >= 0
}

func (s *Supervisor) isOut(e arr.Episode) bool { return e.Aired != nil && !e.Aired.After(s.now()) }

// wants says what Sonarr is set to download of a show. Its episodes only count while the show does.
func (s *Supervisor) wants(sh arr.Series, episodes []arr.Episode) Wants {
	var out Wants
	toCome, wanted := 0, 0
	for _, e := range slices.SortedFunc(slices.Values(episodes), inOrder) {
		if e.Season == 0 {
			continue
		}
		if !s.isOut(e) && !e.HasFile {
			if toCome++; e.Monitored {
				wanted++
			}
			continue
		}
		if n := len(out.Seasons); n == 0 || out.Seasons[n-1].Number != e.Season {
			out.Seasons = append(out.Seasons, SeasonWanted{Number: e.Season})
		}
		last := &out.Seasons[len(out.Seasons)-1]
		last.Out++
		if e.HasFile {
			last.Here++
		}
		last.On = last.On || e.Monitored && sh.Monitored
	}
	out.New = sh.Monitored && (wanted > 0 || toCome == 0 && sh.NewItems != "none")
	return out
}

// SetWants has Sonarr download those seasons of a show that it looks after, and with fresh what is still to
// come. It searches for the ones that weren't on before. What is there stays.
func (s *Supervisor) SetWants(ctx context.Context, id int, seasons []int, fresh bool) error {
	if s.sonarr == nil {
		return ErrUnknownTitle
	}
	of, err := s.subject(ctx, kindShow, id)
	if err != nil {
		return err
	}
	if of.managed {
		return ErrUnknownTitle
	}
	if ctx, err = s.picked(ctx, kindShow, of.Details); err != nil {
		return err
	}
	shows, err := s.sonarr.Series(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(shows, func(sh arr.Series) bool { return sh.ID == id })
	if i < 0 {
		return ErrUnknownTitle
	}
	episodes, err := s.sonarr.Episodes(ctx, id)
	if err != nil {
		return err
	}
	now := s.wants(shows[i], episodes)
	for _, n := range seasons {
		if _, known := now.on(n); !known {
			return ErrNoSeason
		}
	}
	m := arr.Monitoring{New: fresh, Seasons: map[int]bool{}}
	search := map[int]bool{}
	for _, e := range episodes {
		on := e.Monitored && shows[i].Monitored
		if was, known := now.on(e.Season); e.Season != 0 && known && (s.isOut(e) || e.HasFile) {
			if is := slices.Contains(seasons, e.Season); is != was {
				on = is
				search[e.Season] = search[e.Season] || is && !e.HasFile
			}
		} else if e.Season != 0 && fresh != now.New {
			on = fresh
		}
		if on {
			m.On = append(m.On, e.ID)
		} else {
			m.Off = append(m.Off, e.ID)
		}
		if e.Season != 0 {
			// Sonarr goes by this for an episode that it hears of later.
			m.Seasons[e.Season] = fresh && !now.ended(e.Season) || slices.Contains(seasons, e.Season) && now.ended(e.Season)
		}
	}
	var again []int
	for n, missing := range search {
		if missing {
			again = append(again, n)
		}
	}
	slices.Sort(again)
	if err := s.act(ctx, "choose seasons", kindShow, of.Title, saysWants(seasons, fresh), func() error {
		if err := s.sonarr.Monitor(ctx, id, m); err != nil {
			return err
		}
		for _, n := range again {
			if err := s.sonarr.StartSeasonSearch(ctx, id, n); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	// What Sonarr looks for from here on is the user's choice, which outlasts following.
	f, err := s.followRecord(ctx, kindShow, id, of.Details)
	if err != nil || f == nil || len(f.Asked) == 0 {
		return err
	}
	f.Asked = nil
	return s.store.SetFollow(ctx, s.key(s.following(ctx, kindShow, of.Details), kindShow, id), *f)
}

// ended reports whether a season has a later one after it, so that nothing more of it is likely to come.
func (w Wants) ended(season int) bool {
	return len(w.Seasons) > 0 && season < w.Seasons[len(w.Seasons)-1].Number
}

func saysWants(seasons []int, fresh bool) string {
	var parts []string
	for _, n := range slices.Sorted(slices.Values(seasons)) {
		parts = append(parts, "season "+strconv.Itoa(n))
	}
	if fresh {
		parts = append(parts, "new episodes")
	}
	if len(parts) == 0 {
		return "you want nothing more of it"
	}
	return "you want " + strings.Join(parts, ", ")
}
