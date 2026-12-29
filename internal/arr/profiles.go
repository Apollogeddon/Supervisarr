package arr

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
)

// Profiles are the quality profiles of an app. It only lists all of them at once, so whoever wants to know several
// things reads them once.
type Profiles []profile

type profile struct {
	ID      int             `json:"id"`
	Name    string          `json:"name"`
	Cutoff  int             `json:"cutoff"` // the ID of a quality or a group
	Score   int             `json:"cutoffFormatScore"`
	Least   int             `json:"minFormatScore"`
	Formats []profileFormat `json:"formatItems"`
	Items   []struct {
		ID int `json:"id"` // of a group
		profileItem
		Items []profileItem `json:"items"` // of a group, which is allowed as one
	} `json:"items"`
}

type profileFormat struct {
	ID    int `json:"format"`
	Score int `json:"score"`
}

type profileItem struct {
	Allowed bool `json:"allowed"`
	Quality *struct {
		ID int `json:"id"`
	} `json:"quality"`
}

// Profiles returns every quality profile.
func (c *Client) Profiles(ctx context.Context) (Profiles, error) {
	var out Profiles
	err := c.get(ctx, "qualityprofile", nil, &out)
	return out, err
}

func (p Profiles) of(id int) profile {
	if i := slices.IndexFunc(p, func(one profile) bool { return one.ID == id }); i >= 0 {
		return p[i]
	}
	return profile{}
}

// Named returns the ID of the profile called name, or of the first when name is empty.
func (p Profiles) Named(name string) (int, error) {
	for _, one := range p {
		if name == "" || one.Name == name {
			return one.ID, nil
		}
	}
	return 0, fmt.Errorf("no quality profile called %q", name)
}

// Allowed returns the IDs of the qualities that a profile takes.
func (p Profiles) Allowed(id int) map[int]bool {
	out := map[int]bool{}
	for _, i := range p.of(id).Items {
		for _, q := range append(slices.Clone(i.Items), i.profileItem) {
			if i.Allowed && q.Quality != nil {
				out[q.Quality.ID] = true
			}
		}
	}
	return out
}

// Weights is the place of each quality in a profile, by its ID.
type Weights map[int]int

// Of returns what a release of that quality has as its Weight.
func (w Weights) Of(q Quality) int {
	var revision struct{ Version, Real int }
	_ = json.Unmarshal(q.Revision, &revision) // one that is missing is no revision
	return w[q.Quality.ID]*100 + revision.Real*10 + revision.Version
}

// Weigh rates the quality of releases by a profile. The apps go by one of their own that nobody can change, which has
// other places for the qualities, so theirs can't be compared with a file or be told apart as the user wants.
func (p Profiles) Weigh(releases []Release, profile int) {
	weights := p.Weights(profile)
	for i, r := range releases {
		if _, ok := weights[r.Quality.Quality.ID]; ok {
			releases[i].Weight = weights.Of(r.Quality)
		}
	}
}

// Weights returns the place of each quality in a profile, which those of a group share.
func (p Profiles) Weights(id int) Weights {
	out := Weights{}
	for n, i := range p.of(id).Items {
		for _, q := range append(slices.Clone(i.Items), i.profileItem) {
			if q.Quality != nil {
				out[q.Quality.ID] = n
			}
		}
	}
	return out
}

// Goal is what is good enough for a profile.
type Goal struct{ Weight, Score int }

// Met reports whether a copy needs no better one.
func (g Goal) Met(weight, score int) bool { return weight/100 >= g.Weight && score >= g.Score }

// Goals returns what each profile is after, by its ID.
func (p Profiles) Goals() map[int]Goal {
	out := map[int]Goal{}
	for _, one := range p {
		g := Goal{Score: one.Score}
		for n, i := range one.Items {
			if one.Cutoff != 0 && (i.ID == one.Cutoff || i.ID == 0 && i.Quality != nil && i.Quality.ID == one.Cutoff) {
				g.Weight = n
			}
		}
		out[one.ID] = g
	}
	return out
}

// Rules tells whether what a profile makes of a release has changed: it's the same text for as long as it hasn't.
func (p Profiles) Rules(id int) string {
	one := p.of(id)
	one.Name = ""
	// The apps list every format there is, and one without a score changes nothing.
	one.Formats = slices.DeleteFunc(slices.Clone(one.Formats), func(f profileFormat) bool { return f.Score == 0 })
	slices.SortFunc(one.Formats, func(a, b profileFormat) int { return cmp.Compare(a.ID, b.ID) })
	text, _ := json.Marshal(one)
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:8])
}

// Scores returns what a profile gives each custom format, by its ID, and the least that it takes in all.
func (p Profiles) Scores(id int) (by map[int]int, least int) {
	by = map[int]int{}
	one := p.of(id)
	for _, f := range one.Formats {
		by[f.ID] = f.Score
	}
	return by, one.Least
}

// QualityProfile returns the ID of the profile called name, or of the first when name is empty.
func (c *Client) QualityProfile(ctx context.Context, name string) (int, error) {
	profiles, err := c.Profiles(ctx)
	if err != nil {
		return 0, err
	}
	return profiles.Named(name)
}
