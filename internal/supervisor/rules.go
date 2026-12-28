package supervisor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
)

// rulesEvery is how often the quality rules are looked at, in case someone changed them in the app.
const rulesEvery = time.Hour

var errRulesDiffer = errors.New("the app took the rules but still has others")

// AppRules is how the rules of an app compare with the configuration.
type AppRules struct {
	Name        string
	Err         error
	Differences []arr.Difference
}

// QualityRules is the rules, and how the apps compare.
type QualityRules struct {
	config.Quality
	DryRun bool
	Apps   []AppRules
}

// QualityOn reports whether there are any rules.
func (s *Supervisor) QualityOn() bool {
	return s.cfg.Quality.Manage == config.ManagePreview || s.cfg.Quality.Manage == config.ManageOn
}

// QualityRules compares the apps with the rules now.
func (s *Supervisor) QualityRules(ctx context.Context) QualityRules {
	out := QualityRules{Quality: s.cfg.Quality, DryRun: s.cfg.DryRun}
	var wg sync.WaitGroup
	apps := s.ruled()
	out.Apps = make([]AppRules, len(apps))
	for i, a := range apps {
		wg.Go(func() {
			found, err := a.client.Differences(ctx, a.rules)
			out.Apps[i] = AppRules{a.name, err, found}
		})
	}
	wg.Wait()
	return out
}

type ruledApp struct {
	name   string
	client *arr.Client
	rules  arr.Rules
}

func (s *Supervisor) ruled() (out []ruledApp) {
	if s.radarr != nil {
		out = append(out, ruledApp{"Radarr", &s.radarr.Client, rulesFor(s.cfg, s.cfg.Quality.Radarr)})
	}
	if s.sonarr != nil {
		out = append(out, ruledApp{"Sonarr", &s.sonarr.Client, rulesFor(s.cfg, s.cfg.Quality.Sonarr)})
	}
	return out
}

// checkRules sets the quality rules in the apps, and says what changes. In a preview it only says so.
func (s *Supervisor) checkRules(ctx context.Context) {
	if !s.QualityOn() {
		return
	}
	for _, a := range s.ruled() {
		if s.now().Before(s.rulesNext[a.name]) {
			continue
		}
		s.rulesNext[a.name] = s.now().Add(rulesEvery)
		found, err := a.client.Differences(ctx, a.rules)
		if err != nil {
			s.log.Error("could not compare the quality rules", "app", a.name, "err", err)
			continue
		}
		if len(found) == 0 {
			continue
		}
		on := ctx
		if s.cfg.Quality.Manage == config.ManagePreview {
			on = context.WithValue(ctx, previewKey{}, true)
		}
		if err := s.act(on, "set the quality rules", "", a.name, sum(found), func() error {
			if err := a.client.SetRules(ctx, a.rules); err != nil {
				return err
			}
			left, err := a.client.Differences(ctx, a.rules)
			if err == nil && len(left) > 0 {
				err = fmt.Errorf("%w: %s", errRulesDiffer, sum(left))
			}
			return err
		}); err != nil {
			s.rulesNext[a.name] = s.now().Add(retryAfter)
		}
	}
}

// sum says what differs in a line of the log.
func sum(found []arr.Difference) string {
	const most = 5
	out := make([]string, 0, most)
	for _, d := range found[:min(most, len(found))] {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s: %s %s → %s", d.Part, d.What, d.From, d.To)))
	}
	if more := len(found) - most; more > 0 {
		out = append(out, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(out, "; ")
}

// rulesFor returns the rules as an app has them.
func rulesFor(cfg config.Config, app config.AppQuality) arr.Rules {
	q := cfg.Quality
	out := arr.Rules{
		Upgrades: q.Upgrades, StopAt: q.StopAt, Least: q.Least, ScoreRepacks: q.ScoreRepacks, StayDeleted: q.StayDeleted,
		Wait: inMinutes(q.Wait), StreamWait: inMinutes(q.StreamWait), StreamTag: cfg.Watchlist.Tag, Sizes: map[string]arr.Size{},
	}
	for name, size := range app.Sizes {
		out.Sizes[name] = arr.Size(size)
	}
	for _, p := range app.Profiles {
		out.Profiles = append(out.Profiles, arr.Profile{Name: p.Name, Equal: p.Equal, Better: p.Better, Leave: p.Leave})
	}
	for _, f := range q.Formats {
		format := arr.Format{Name: f.Name, Score: f.Score}
		add := func(kind string, not bool, values config.Values) {
			for _, v := range values {
				format.Tests = append(format.Tests, arr.Test{Kind: kind, Not: not, Required: not || len(values) == 1, Value: v})
			}
		}
		add(arr.TitleTest, false, f.Title)
		add(arr.TitleTest, true, f.NotTitle)
		add(arr.GroupTest, false, f.Group)
		add(arr.GroupTest, true, f.NotGroup)
		add(arr.LanguageTest, false, f.Languages)
		add(arr.LanguageTest, true, f.NotLanguages)
		out.Formats = append(out.Formats, format)
	}
	return out
}

func inMinutes(d *time.Duration) *int {
	if d == nil {
		return nil
	}
	n := int(d.Minutes())
	return &n
}
