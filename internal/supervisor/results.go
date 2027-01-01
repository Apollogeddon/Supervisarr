package supervisor

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// What the searches for better copies found is kept, so that a changed score only has it rated again, rather than every
// indexer asked for everything once more.

type keptResult struct {
	arr.Release
	OfSeason  int `json:"ofSeason,omitempty"`
	OfEpisode int `json:"ofEpisode,omitempty"`
}

// judges is what the app went by for its rejections, besides the scores.
func (b betterOf) judges(ctx context.Context, app *arr.Client, profiles arr.Profiles) (string, error) {
	formats, err := app.Formats(ctx)
	return formats + " " + profiles.Takes(b.profile), err
}

// keepResults saves what a search found, unless its scores don't add up, as they can't be worked out again then.
func (s *Supervisor) keepResults(ctx context.Context, b betterOf, look store.Better, got []found) error {
	app := s.apps()[b.kind]
	profiles, err := app.Profiles(ctx)
	if err != nil {
		return err
	}
	rules, err := b.judges(ctx, app, profiles)
	if err != nil {
		return err
	}
	kept, all := make([]keptResult, len(got)), make([]arr.Release, len(got))
	for i, f := range got {
		kept[i], all[i] = keptResult{f.Release, f.season, f.episode}, f.Release
	}
	if !profiles.Adds(b.profile, all) {
		rules = ""
	}
	var packed bytes.Buffer
	w := gzip.NewWriter(&packed)
	if err := json.NewEncoder(w).Encode(kept); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return s.store.SetResults(ctx, b.key(), store.Results{At: look.At, Size: b.size, Rules: rules, Without: look.Without, Releases: packed.Bytes()})
}

// results returns what an earlier search found, by the scores of now. It's nil when only a new search will do: the last
// look is out of date for another reason than what copies are compared by, or the app would judge a release otherwise.
func (s *Supervisor) results(ctx context.Context, b betterOf, last store.Better) ([]found, *store.Results, error) {
	if last.Failed || last.Size != b.size || last.Rules == b.rules {
		return nil, nil, nil
	}
	kept, err := s.store.Results(ctx, b.key())
	if err != nil || kept.Rules == "" || kept.Size != b.size || s.now().Sub(kept.At) >= betterAgain {
		return nil, nil, err
	}
	app := s.apps()[b.kind]
	profiles, err := app.Profiles(ctx)
	if err != nil {
		return nil, nil, err
	}
	if rules, err := b.judges(ctx, app, profiles); err != nil || rules != kept.Rules {
		return nil, nil, err
	}
	r, err := gzip.NewReader(bytes.NewReader(kept.Releases))
	if err != nil {
		return nil, nil, err
	}
	var all []keptResult
	if err := json.NewDecoder(r).Decode(&all); err != nil {
		return nil, nil, err
	}
	out := make([]found, len(all))
	for i, k := range all {
		out[i] = found{profiles.Rescore(b.profile, k.Release), k.OfSeason, k.OfEpisode}
	}
	return out, &kept, nil
}
