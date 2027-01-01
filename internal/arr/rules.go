package arr

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// Rules is how an app is to choose one release over another. What is nil is left as it is.
type Rules struct {
	Formats      []Format
	Profiles     []Profile
	Sizes        map[string]Size // by quality, in megabytes a minute
	Upgrades     *bool
	StopAt       *int
	Least        *int
	ScoreRepacks *bool
	StayDeleted  *bool
	Wait         *int // in minutes
	StreamWait   *int // likewise, for titles with StreamTag
	StreamTag    string
}

// Format is a custom format, and what it scores in every one of the profiles.
type Format struct {
	Name  string
	Score int
	Tests []Test
}

// Test is one rule of a format. The apps want all of those that are required, and one of any others of its kind.
type Test struct {
	Kind     string // TitleTest, GroupTest or LanguageTest
	Not      bool
	Required bool
	Value    string // a pattern, or the name of a language
}

// The kinds of tests, by their name in the apps.
const (
	TitleTest    = "ReleaseTitleSpecification"
	GroupTest    = "ReleaseGroupSpecification"
	LanguageTest = "LanguageSpecification"
)

// Profile is the qualities that are taken, by name.
type Profile struct {
	Name   string
	Equal  []string
	Better []string
	Leave  []string // nil for whichever are above the others already
}

// Size is how big a file may be. A Max of 0 is no limit.
type Size struct{ Min, Preferred, Max float64 }

// Difference is something that isn't as the rules have it.
type Difference struct {
	Part     string // a format, a profile, or what the setting is about
	What     string
	From, To string // From is "" for what isn't there
}

// object is anything of an app's, whole, as it takes what is missing as turned off.
type object = map[string]any

// change is a difference, or more in the same object, and what sets that right.
type change struct {
	found []Difference
	do    func(context.Context) error
}

// ruler compares an app with the rules.
type ruler struct {
	naming object
	*Client
	want      Rules
	formats   []object
	languages map[string]int
}

// Differences returns what isn't as the rules have it.
func (c *Client) Differences(ctx context.Context, want Rules) ([]Difference, error) {
	formats, rest, err := c.compare(ctx, want)
	var out []Difference
	for _, one := range slices.Concat(formats, rest) {
		out = append(out, one.found...)
	}
	return out, err
}

// SetRules changes what isn't as the rules have it.
func (c *Client) SetRules(ctx context.Context, want Rules) error {
	formats, _, err := c.compare(ctx, want)
	if err != nil {
		return err
	}
	for _, one := range formats {
		if err := one.do(ctx); err != nil {
			return fmt.Errorf("%s: %w", one.found[0].Part, err)
		}
	}
	// The profiles score formats by the IDs that they have now.
	_, rest, err := c.compare(ctx, want)
	if err != nil {
		return err
	}
	for _, one := range rest {
		if err := one.do(ctx); err != nil {
			return fmt.Errorf("%s: %w", one.found[0].Part, err)
		}
	}
	return nil
}

func (c *Client) compare(ctx context.Context, want Rules) (formats, rest []change, err error) {
	r := &ruler{Client: c, want: want}
	if err := r.get(ctx, "customformat", nil, &r.formats); err != nil {
		return nil, nil, err
	}
	if formats, err = r.compareFormats(ctx); err != nil {
		return nil, nil, err
	}
	for _, part := range []func(context.Context) ([]change, error){r.compareSizes, r.compareProfiles, r.compareWaits, r.compareManagement} {
		found, err := part(ctx)
		if err != nil {
			return nil, nil, err
		}
		rest = append(rest, found...)
	}
	return formats, rest, nil
}

func named(all []object, name string) object {
	i := slices.IndexFunc(all, func(o object) bool { return strings.EqualFold(text(o["name"]), name) })
	if i < 0 {
		return nil
	}
	return all[i]
}

func text(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func number(v any) float64 {
	n, _ := numeric(v)
	return n
}

// numeric reads a number from the app, or from the configuration.
func numeric(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	}
	return 0, false
}

func objects(v any) []object {
	list, _ := v.([]any)
	out := make([]object, 0, len(list))
	for _, one := range list {
		if o, ok := one.(object); ok {
			out = append(out, o)
		}
	}
	return out
}

// put sends an object back.
func (r *ruler) put(path string, o object) func(context.Context) error {
	return func(ctx context.Context) error {
		return r.do(ctx, callTimeout, http.MethodPut, path+"/"+text(o["id"]), nil, o, nil)
	}
}

func (r *ruler) post(path string, o object) func(context.Context) error {
	return func(ctx context.Context) error { return r.do(ctx, callTimeout, http.MethodPost, path, nil, o, nil) }
}

// --- Formats ---

func (r *ruler) compareFormats(ctx context.Context) (out []change, err error) {
	for _, f := range r.want.Formats {
		var tests []any
		var want []string
		for i, t := range f.Tests {
			var value any = t.Value
			if t.Kind == LanguageTest {
				if value, err = r.language(ctx, t.Value); err != nil {
					return nil, fmt.Errorf("%s: %w", f.Name, err)
				}
			}
			tests = append(tests, object{
				"name": fmt.Sprintf("%s %d", strings.TrimSuffix(t.Kind, "Specification"), i+1), "implementation": t.Kind, "negate": t.Not, "required": t.Required,
				"fields": []any{object{"name": "value", "value": value}},
			})
			want = append(want, testKey(t.Kind, t.Not, t.Required, text(value)))
		}
		has := named(r.formats, f.Name)
		if has == nil {
			out = append(out, change{
				[]Difference{{Part: f.Name, What: "format", To: "added"}},
				r.post("customformat", object{"name": f.Name, "includeCustomFormatWhenRenaming": false, "specifications": tests}),
			})
			continue
		}
		if !slices.Equal(sameTests(want), sameTests(testsOf(has))) {
			body := maps.Clone(has)
			body["specifications"] = tests
			out = append(out, change{[]Difference{{Part: f.Name, What: "format", From: "other rules", To: "yours"}}, r.put("customformat", body)})
		}
	}
	return out, nil
}

// language returns the ID of a language.
func (r *ruler) language(ctx context.Context, name string) (int, error) {
	if r.languages == nil {
		var all []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		}
		if err := r.get(ctx, "language", nil, &all); err != nil {
			return 0, err
		}
		r.languages = map[string]int{"original": -2}
		for _, l := range all {
			r.languages[strings.ToLower(l.Name)] = l.ID
		}
	}
	id, ok := r.languages[strings.ToLower(name)]
	if !ok {
		return 0, fmt.Errorf("the app has no language called %q", name)
	}
	return id, nil
}

func testKey(kind string, not, required bool, value string) string {
	return fmt.Sprintf("%s\x00%t\x00%t\x00%s", kind, not, required, value)
}

func testsOf(format object) (out []string) {
	for _, s := range objects(format["specifications"]) {
		not, _ := s["negate"].(bool)
		required, _ := s["required"].(bool)
		value := ""
		for _, f := range objects(s["fields"]) {
			switch v := f["value"]; {
			case f["name"] == "value":
				value = text(v)
			case v != nil && v != false:
				value += "\x00" + text(f["name"]) // it does more than a rule here can
			}
		}
		out = append(out, testKey(text(s["implementation"]), not, required, value))
	}
	return out
}

// sameTests puts tests in one order. The only one of its kind has to fit, whether it's required or not.
func sameTests(tests []string) []string {
	kinds := map[string]int{}
	for _, t := range tests {
		kind, _, _ := strings.Cut(t, "\x00")
		kinds[kind]++
	}
	out := make([]string, 0, len(tests))
	for _, t := range tests {
		parts := strings.SplitN(t, "\x00", 4)
		if kinds[parts[0]] == 1 {
			parts[2] = "true"
		}
		out = append(out, strings.Join(parts, "\x00"))
	}
	slices.Sort(out)
	return out
}

// --- Sizes ---

func (s Size) String() string {
	if s.Max == 0 {
		return fmt.Sprintf("%g to any, about %g", s.Min, s.Preferred)
	}
	return fmt.Sprintf("%g to %g, about %g", s.Min, s.Max, s.Preferred)
}

func sizeOf(o object) Size {
	return Size{number(o["minSize"]), number(o["preferredSize"]), number(o["maxSize"])}
}

func (s Size) setIn(o object) {
	o["minSize"], o["preferredSize"], o["maxSize"] = s.Min, nil, nil
	if s.Preferred != 0 {
		o["preferredSize"] = s.Preferred
	}
	if s.Max != 0 {
		o["maxSize"] = s.Max
	}
}

func nameOf(o object) string {
	q, _ := o["quality"].(object)
	return text(q["name"])
}

// compareSizes is for the apps that have one size for every profile. Newer ones have them in each.
func (r *ruler) compareSizes(ctx context.Context) ([]change, error) {
	if len(r.want.Sizes) == 0 {
		return nil, nil
	}
	if in, err := r.sizesInProfiles(ctx); err != nil || in {
		return nil, err
	}
	var all []object
	if err := r.get(ctx, "qualitydefinition", nil, &all); err != nil {
		return nil, err
	}
	var out []change
	for _, name := range slices.Sorted(maps.Keys(r.want.Sizes)) {
		i := slices.IndexFunc(all, func(o object) bool { return strings.EqualFold(nameOf(o), name) })
		if i < 0 {
			return nil, noQuality(name)
		}
		if want, has := r.want.Sizes[name], sizeOf(all[i]); want != has {
			body := maps.Clone(all[i])
			want.setIn(body)
			out = append(out, change{[]Difference{{name, "size", has.String(), want.String()}}, r.put("qualitydefinition", body)})
		}
	}
	return out, nil
}

func noQuality(name string) error { return fmt.Errorf("the app has no quality called %q", name) }

func (r *ruler) sizesInProfiles(ctx context.Context) (bool, error) {
	profiles, err := r.profiles(ctx)
	if err != nil || len(profiles) == 0 {
		return false, err
	}
	return slices.ContainsFunc(single(profiles[0]), func(q object) bool { _, ok := q["maxSize"]; return ok }), nil
}

// --- Profiles ---

func (r *ruler) profiles(ctx context.Context) (out []object, err error) {
	err = r.get(ctx, "qualityprofile", nil, &out)
	return out, err
}

// single returns every quality of a profile on its own, out of its groups.
func single(profile object) (out []object) {
	for _, item := range objects(profile["items"]) {
		if inside := objects(item["items"]); len(inside) > 0 {
			out = append(out, inside...)
		} else if nameOf(item) != "" {
			out = append(out, item)
		}
	}
	return out
}

// tiers returns the names of the qualities that a profile takes, worst first, where those of one tier are equal. Above
// are the ones it doesn't take that are ranked over all of those.
func tiers(profile object) (taken [][]string, above []string) {
	for _, item := range objects(profile["items"]) {
		var names []string
		for _, q := range objects(item["items"]) {
			names = append(names, nameOf(q))
		}
		if len(names) == 0 {
			names = []string{nameOf(item)}
		}
		slices.Sort(names)
		if on, _ := item["allowed"].(bool); on {
			taken, above = append(taken, names), nil
		} else {
			above = append(above, names...)
		}
	}
	slices.Sort(above)
	return taken, above
}

func spell(tiers [][]string) string {
	out := make([]string, 0, len(tiers))
	for _, t := range slices.Backward(tiers) {
		out = append(out, strings.Join(t, " = "))
	}
	return strings.Join(out, ", then ")
}

// topOf returns the qualities of the tier that a profile is content with.
func topOf(profile object) string {
	cutoff := number(profile["cutoff"])
	for _, item := range objects(profile["items"]) {
		if inside := objects(item["items"]); len(inside) > 0 {
			if number(item["id"]) == cutoff {
				names := make([]string, 0, len(inside))
				for _, q := range inside {
					names = append(names, nameOf(q))
				}
				slices.Sort(names)
				return strings.Join(names, " = ")
			}
		} else if q, _ := item["quality"].(object); number(q["id"]) == cutoff {
			return nameOf(item)
		}
	}
	return ""
}

func (r *ruler) compareProfiles(ctx context.Context) ([]change, error) {
	if len(r.want.Profiles) == 0 {
		return nil, nil
	}
	all, err := r.profiles(ctx)
	if err != nil {
		return nil, err
	}
	var out []change
	for _, p := range r.want.Profiles {
		has := named(all, p.Name)
		isNew := has == nil
		if isNew {
			if err := r.get(ctx, "qualityprofile/schema", nil, &has); err != nil {
				return nil, err
			}
			has["name"] = p.Name
			if _, ok := has["language"]; ok {
				has["language"] = object{"id": -1, "name": "Any"} // the formats judge those
			}
			if r.want.Upgrades == nil {
				has["upgradeAllowed"] = false
			}
		}
		body, err := r.profile(has, p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Name, err)
		}
		if isNew {
			out = append(out, change{[]Difference{{Part: p.Name, What: "profile", To: "added"}}, r.post("qualityprofile", body)})
		} else if found := r.unlike(has, body); len(found) > 0 {
			out = append(out, change{found, r.put("qualityprofile", body)})
		}
	}
	return out, nil
}

// groupID is what the apps number groups from, to tell them from qualities.
const groupID = 1001

// profile returns one as the rules have it, made from what is there.
func (r *ruler) profile(has object, p Profile) (object, error) {
	body := maps.Clone(has)
	left := single(has)
	// It keeps what is over the ones that are wanted there, or a much better file would be replaced by one of those.
	last := -1
	for i, q := range left {
		if slices.ContainsFunc(slices.Concat(p.Equal, p.Better), func(n string) bool { return strings.EqualFold(n, nameOf(q)) }) {
			last = i
		}
	}
	leave := p.Leave
	if leave == nil && last >= 0 {
		for _, q := range left[last+1:] {
			leave = append(leave, nameOf(q))
		}
	}
	take := func(name string, on bool) (object, error) {
		i := slices.IndexFunc(left, func(q object) bool { return strings.EqualFold(nameOf(q), name) })
		if i < 0 {
			return nil, noQuality(name)
		}
		q := maps.Clone(left[i])
		q["allowed"] = on
		left = slices.Delete(left, i, i+1)
		return r.sized(q), nil
	}
	var wanted, above, inside []any
	for _, name := range p.Equal {
		q, err := take(name, true)
		if err != nil {
			return nil, err
		}
		inside = append(inside, q)
	}
	var cutoff any
	switch len(inside) {
	case 0:
	case 1:
		wanted, cutoff = inside, idOf(inside[0])
	default:
		wanted, cutoff = []any{object{"id": groupID, "name": "Equal", "allowed": true, "items": inside}}, groupID
	}
	for _, name := range p.Better {
		q, err := take(name, true)
		if err != nil {
			return nil, err
		}
		wanted, cutoff = append(wanted, q), idOf(q)
	}
	for _, name := range leave {
		q, err := take(name, false)
		if err != nil {
			return nil, err
		}
		above = append(above, q)
	}
	var below []any
	for _, q := range left {
		q = maps.Clone(q)
		q["allowed"] = false
		below = append(below, r.sized(q))
	}
	body["items"], body["cutoff"] = slices.Concat(below, wanted, above), cutoff
	if r.want.Upgrades != nil {
		body["upgradeAllowed"] = *r.want.Upgrades
	}
	if r.want.StopAt != nil {
		body["cutoffFormatScore"] = *r.want.StopAt
	}
	if r.want.Least != nil {
		body["minFormatScore"] = *r.want.Least
	}
	body["formatItems"] = r.scores(has)
	return asRead(body), nil
}

func idOf(item any) any {
	o, _ := item.(object)
	q, _ := o["quality"].(object)
	return q["id"]
}

// sized gives a quality its size, in the apps that have it in the profile.
func (r *ruler) sized(q object) object {
	if _, here := q["maxSize"]; !here {
		return q
	}
	for name, size := range r.want.Sizes {
		if strings.EqualFold(name, nameOf(q)) {
			size.setIn(q)
		}
	}
	return q
}

// scores returns what each format scores: what the rules say, or what it did for one that they don't have.
func (r *ruler) scores(profile object) []any {
	was := map[string]any{}
	for _, f := range objects(profile["formatItems"]) {
		was[text(f["format"])] = f["score"]
	}
	out := make([]any, 0, len(r.formats))
	for _, f := range r.formats {
		score, ok := was[text(f["id"])]
		if !ok {
			score = 0
		}
		for _, w := range r.want.Formats {
			if strings.EqualFold(w.Name, text(f["name"])) {
				score = w.Score
			}
		}
		out = append(out, object{"format": f["id"], "name": f["name"], "score": score})
	}
	return out
}

// asRead returns an object as it would be read from the app, so that the two compare.
func asRead(o object) (out object) {
	b, err := json.Marshal(o)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		panic(err) // it came from JSON
	}
	return out
}

func yes(v any) string {
	if v == true {
		return "yes"
	}
	return "no"
}

// unlike returns how a profile differs from what the rules make of it.
func (r *ruler) unlike(has, want object) (out []Difference) {
	name := text(has["name"])
	add := func(what, from, to string) {
		if from != to {
			out = append(out, Difference{name, what, from, to})
		}
	}
	hasTiers, hasAbove := tiers(has)
	wantTiers, wantAbove := tiers(want)
	add("qualities", spell(hasTiers), spell(wantTiers))
	add("never replaced", strings.Join(hasAbove, ", "), strings.Join(wantAbove, ", "))
	add("content with", topOf(has), topOf(want))
	add("replaces files by itself", yes(has["upgradeAllowed"]), yes(want["upgradeAllowed"]))
	add("good enough", text(has["cutoffFormatScore"]), text(want["cutoffFormatScore"]))
	add("lowest score", text(has["minFormatScore"]), text(want["minFormatScore"]))
	sizes := map[string]Size{}
	for _, q := range single(has) {
		sizes[nameOf(q)] = sizeOf(q)
	}
	for _, q := range single(want) {
		add(nameOf(q)+" size", sizes[nameOf(q)].String(), sizeOf(q).String())
	}
	scores := map[string]string{}
	for _, f := range objects(has["formatItems"]) {
		scores[text(f["format"])] = text(f["score"])
	}
	for _, f := range objects(want["formatItems"]) {
		from, ok := scores[text(f["format"])]
		if !ok {
			from = "0"
		}
		add(text(f["name"]), from, text(f["score"]))
	}
	return out
}

// --- Waits ---

func (r *ruler) compareWaits(ctx context.Context) ([]change, error) {
	if r.want.Wait == nil && r.want.StreamWait == nil {
		return nil, nil
	}
	var all []object
	if err := r.get(ctx, "delayprofile", nil, &all); err != nil {
		return nil, err
	}
	find := func(is func(tags []any) bool) object {
		i := slices.IndexFunc(all, func(o object) bool { tags, _ := o["tags"].([]any); return is(tags) })
		if i < 0 {
			return nil
		}
		return all[i]
	}
	general := find(func(tags []any) bool { return len(tags) == 0 })
	if general == nil {
		return nil, fmt.Errorf("the app has no delay profile without a tag")
	}
	var out []change
	if r.want.Wait != nil {
		if one, ok := r.wait(general, *r.want.Wait, "Wait"); ok {
			out = append(out, one)
		}
	}
	if r.want.StreamWait == nil {
		return out, nil
	}
	const part = "Wait for streams"
	tag, err := r.Tag(ctx, r.want.StreamTag)
	if err != nil {
		return nil, err
	}
	if has := find(func(tags []any) bool { return tag != 0 && len(tags) == 1 && number(tags[0]) == float64(tag) }); has != nil {
		if one, ok := r.wait(has, *r.want.StreamWait, part); ok {
			out = append(out, one)
		}
		return out, nil
	}
	return append(out, change{[]Difference{{Part: part, What: "wait", To: minutes(float64(*r.want.StreamWait))}}, func(ctx context.Context) error {
		id := tag
		if id == 0 {
			var err error
			if id, err = r.CreateTag(ctx, r.want.StreamTag); err != nil {
				return err
			}
		}
		body := maps.Clone(general)
		delete(body, "id")
		delete(body, "order")
		body["tags"] = []int{id}
		r.setWait(body, *r.want.StreamWait)
		return r.post("delayprofile", body)(ctx)
	}}), nil
}

func (r *ruler) setWait(o object, wait int) {
	o["torrentDelay"], o["bypassIfHighestQuality"] = wait, false
	if r.want.StopAt != nil {
		o["bypassIfAboveCustomFormatScore"], o["minimumCustomFormatScore"] = true, *r.want.StopAt
	}
}

func (r *ruler) wait(has object, wait int, part string) (change, bool) {
	body := maps.Clone(has)
	r.setWait(body, wait)
	body = asRead(body)
	var found []Difference
	add := func(what, from, to string) {
		if from != to {
			found = append(found, Difference{part, what, from, to})
		}
	}
	add("wait", minutes(number(has["torrentDelay"])), minutes(number(body["torrentDelay"])))
	add("skipped by the best quality", yes(has["bypassIfHighestQuality"]), yes(body["bypassIfHighestQuality"]))
	add("skipped by a score of", skips(has), skips(body))
	return change{found, r.put("delayprofile", body)}, len(found) > 0
}

func skips(o object) string {
	if o["bypassIfAboveCustomFormatScore"] != true {
		return "none"
	}
	return text(o["minimumCustomFormatScore"])
}

func minutes(n float64) string {
	if n >= 60 && int(n)%60 == 0 {
		return strconv.Itoa(int(n)/60) + " h"
	}
	return strconv.Itoa(int(n)) + " min"
}

// --- Repacks and what was deleted ---

const (
	repacks       = "downloadPropersAndRepacks"
	scoredRepacks = "doNotPrefer"
	takenRepacks  = "preferAndUpgrade"
)

func (r *ruler) compareManagement(ctx context.Context) ([]change, error) {
	if r.want.ScoreRepacks == nil && r.want.StayDeleted == nil {
		return nil, nil
	}
	var has object
	if err := r.get(ctx, mediaManagement, nil, &has); err != nil {
		return nil, err
	}
	body := maps.Clone(has)
	var found []Difference
	if r.want.ScoreRepacks != nil {
		scored := *r.want.ScoreRepacks
		if was := has[repacks] == scoredRepacks; was != scored {
			body[repacks] = map[bool]string{true: scoredRepacks, false: takenRepacks}[scored]
			found = append(found, Difference{"Repacks", "judged by score", yes(was), yes(scored)})
		}
	}
	if r.want.StayDeleted != nil {
		key := "autoUnmonitorPreviouslyDownloadedEpisodes"
		if _, ok := has[key]; !ok {
			key = "autoUnmonitorPreviouslyDownloadedMovies"
		}
		if stay := *r.want.StayDeleted; has[key] != stay {
			body[key] = stay
			found = append(found, Difference{"What you delete", "stays deleted", yes(has[key]), yes(stay)})
		}
	}
	if len(found) == 0 {
		return nil, nil
	}
	return []change{{found, r.put(mediaManagement, body)}}, nil
}
