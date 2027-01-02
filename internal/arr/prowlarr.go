package arr

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
)

// Prowlarr keeps the indexers, and adds them to Radarr and Sonarr.
type Prowlarr struct {
	Client

	pause time.Duration // before looking again at what was just changed
}

// NewProwlarr returns a client for a Prowlarr server.
func NewProwlarr(base, key string) *Prowlarr {
	c := newClient(base, key)
	c.version = "v1"
	return &Prowlarr{c, 2 * time.Second}
}

// FromProwlarr is what the names of its indexers end in, in Radarr and Sonarr.
const FromProwlarr = " (Prowlarr)"

const (
	tryIndexer = "indexer/test"
	solverKind = "FlareSolverr"
	// mark is the tag of the indexers that supervisarr looks after.
	mark = "supervisarr"
	// usualPriority is what Prowlarr gives an indexer.
	usualPriority = 25
	// tryTimeout is long, as it can go through a solver.
	tryTimeout = 90 * time.Second
	// syncTimeout is long, as the apps try each indexer that changed.
	syncTimeout = 5 * time.Minute
)

// IndexerSetup is how Prowlarr has an indexer.
type IndexerSetup struct {
	Name string
	// Definition is which site it is, as Prowlarr calls it.
	Definition string
	Address    string // "" leaves it
	Solver     bool   // gets past the site's check for robots
	Packs      bool   // only searched by hand, and by supervisarr
	Priority   int    // 0 for the usual
	Off        bool
	Settings   map[string]any // others that the site has
}

// ProwlarrSetup is how Prowlarr is set up.
type ProwlarrSetup struct {
	// Address is where Radarr and Sonarr reach it.
	Address string
	Apps    []LinkedApp
	Solver  string
	// SolverTimeout is how long that may take, or nil to leave it.
	SolverTimeout *time.Duration
	Indexers      []IndexerSetup
	// Listed is that Indexers is all that supervisarr looks after, so that one that was taken out is turned off.
	Listed bool
}

// LinkedApp is Radarr or Sonarr, as Prowlarr reaches it.
type LinkedApp struct{ Kind, URL, Key string }

// SetupDifferences returns what isn't as the setup has it.
func (p *Prowlarr) SetupDifferences(ctx context.Context, want ProwlarrSetup) ([]Difference, error) {
	found, err := p.compare(ctx, want)
	return differences(found), err
}

// SetUp changes what isn't as the setup has it. An indexer that can't be added doesn't hold up the rest.
func (p *Prowlarr) SetUp(ctx context.Context, want ProwlarrSetup) error {
	found, err := p.compare(ctx, want)
	err = errors.Join(err, doAll(ctx, found))
	if len(found) > 0 {
		err = errors.Join(err, p.Sync(ctx))
	}
	return err
}

// Sync has Prowlarr give Radarr and Sonarr its indexers again, and waits for that. It mixes up their addresses when
// several change at about the same time, and only looks again by itself after hours.
func (p *Prowlarr) Sync(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	var started struct {
		ID int `json:"id"`
	}
	if err := p.do(ctx, callTimeout, http.MethodPost, "command", nil, map[string]any{"name": "ApplicationIndexerSync"}, &started); err != nil {
		return err
	}
	for {
		busy, err := p.Busy(ctx, started.ID)
		if err != nil || !busy {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// astray is an indexer in an app that searches another site than the one it's named after, and what it should be.
type astray struct {
	Difference
	right object
}

func (p *Prowlarr) astray(ctx context.Context, app *Client) (out []astray, err error) {
	var own, theirs []object
	if err := errors.Join(p.get(ctx, "indexer", nil, &own), app.get(ctx, "indexer", nil, &theirs)); err != nil {
		return nil, err
	}
	var link object
	names := map[string]string{}
	for _, o := range own {
		names[text(o["id"])] = text(o["name"])
	}
	for _, has := range theirs {
		name, ours := strings.CutSuffix(text(has["name"]), FromProwlarr)
		one := named(own, name)
		if !ours || one == nil {
			continue
		}
		at, _ := fieldOf(has, "baseUrl")
		// Its address ends in the number that the indexer has in Prowlarr.
		front, id := path.Split(strings.TrimRight(text(at), "/"))
		if id == text(one["id"]) {
			continue
		}
		values := object{"baseUrl": front + text(one["id"]) + "/"}
		if link == nil {
			if link, err = p.linkTo(ctx, app); err != nil {
				return nil, err
			}
		}
		// What it searches there came along from the other site.
		for theirs, ours := range map[string]string{"categories": "syncCategories", "animeCategories": "animeSyncCategories"} {
			if chosen, ok := fieldOf(link, ours); ok {
				values[theirs] = held(one, ids(chosen))
			}
		}
		out = append(out, astray{Difference{"Indexer " + name, "searches", cmp.Or(names[id], "another site"), name}, with(has, values)})
	}
	return out, nil
}

// linkTo returns what Prowlarr has for Radarr or Sonarr.
func (p *Prowlarr) linkTo(ctx context.Context, app *Client) (object, error) {
	films, err := (&ruler{Client: app}).isFilms(ctx)
	if err != nil {
		return nil, err
	}
	kind := "Sonarr"
	if films {
		kind = "Radarr"
	}
	var links []object
	if err := p.get(ctx, "applications", nil, &links); err != nil {
		return nil, err
	}
	for _, l := range links {
		if l["implementation"] == kind {
			return l, nil
		}
	}
	return object{}, nil
}

// held returns which of the categories an indexer has, in its own order.
func held(indexer object, chosen []int) []int {
	out := []int{}
	can, _ := indexer["capabilities"].(map[string]any)
	for _, c := range objects(can["categories"]) {
		for _, one := range append([]object{c}, objects(c["subCategories"])...) {
			if id := int(number(one["id"])); slices.Contains(chosen, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// Astray returns the indexers in Radarr or Sonarr that search another site than the one they are named after.
func (p *Prowlarr) Astray(ctx context.Context, app *Client) (out []Difference, err error) {
	all, err := p.astray(ctx, app)
	for _, one := range all {
		out = append(out, one.Difference)
	}
	return out, err
}

// Straighten has those search their own site again. It tells the app itself, as the app refuses it from Prowlarr while
// the site doesn't answer. Prowlarr can still be passing on the change that mixed them up, so it looks again.
func (p *Prowlarr) Straighten(ctx context.Context, app *Client) error {
	r := &ruler{Client: app}
	for range 3 {
		all, err := p.astray(ctx, app)
		if err != nil || len(all) == 0 {
			return err
		}
		for _, one := range all {
			if err := r.putAnyway("indexer", one.right)(ctx); err != nil {
				return &PartError{one.Part, err}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(p.pause):
		}
	}
	left, err := p.Astray(ctx, app)
	if err == nil && len(left) > 0 {
		err = &PartError{left[0].Part, errors.New("something keeps giving it the address of another site")}
	}
	return err
}

func (p *Prowlarr) compare(ctx context.Context, want ProwlarrSetup) (out []change, err error) {
	r := &ruler{Client: &p.Client}
	var errs []error
	for _, compare := range []func(context.Context, *ruler, ProwlarrSetup) ([]change, error){p.compareApps, p.compareSolver, p.compareIndexers} {
		found, err := compare(ctx, r, want)
		out, errs = append(out, found...), append(errs, err)
	}
	return out, errors.Join(errs...)
}

func sameAddress(a, b any) bool {
	return strings.EqualFold(strings.TrimRight(text(a), "/"), strings.TrimRight(text(b), "/"))
}

func (p *Prowlarr) compareApps(ctx context.Context, r *ruler, want ProwlarrSetup) (out []change, err error) {
	if len(want.Apps) == 0 {
		return nil, nil
	}
	var all []object
	if err := p.get(ctx, "applications", nil, &all); err != nil {
		return nil, err
	}
	var errs []error
	for _, app := range want.Apps {
		kin := slices.DeleteFunc(slices.Clone(all), func(o object) bool { return o["implementation"] != app.Kind })
		here := slices.IndexFunc(kin, func(o object) bool { at, _ := fieldOf(o, "baseUrl"); return sameAddress(at, app.URL) })
		moved := here < 0
		if moved {
			here = slices.IndexFunc(kin, func(o object) bool { return o["name"] == app.Kind })
		}
		values := object{"baseUrl": app.URL, "prowlarrUrl": want.Address}
		if here < 0 {
			if len(kin) > 0 {
				errs = append(errs, elsewhere(app.Kind, "Prowlarr", len(kin)))
				continue
			}
			blank, err := r.schema(ctx, "applications", app.Kind)
			if err != nil {
				return nil, err
			}
			values["apiKey"] = app.Key
			body := with(blank, values)
			body["name"], body["syncLevel"] = app.Kind, "fullSync"
			out = append(out, change{[]Difference{{Part: app.Kind, What: "gets the indexers", To: "yes"}}, r.post("applications", body)})
			continue
		}
		has := kin[here]
		var found []Difference
		for _, key := range []string{"baseUrl", "prowlarrUrl"} {
			if was, _ := fieldOf(has, key); !sameAddress(was, values[key]) {
				found = append(found, Difference{app.Kind, map[string]string{"baseUrl": "address", "prowlarrUrl": "Prowlarr's address"}[key], text(was), text(values[key])})
			}
		}
		if has["syncLevel"] != "fullSync" {
			found = append(found, Difference{app.Kind, "gets the indexers", text(has["syncLevel"]), "fullSync"})
		}
		key := object{"apiKey": app.Key}
		var renew bool
		if !moved {
			var err error
			if renew, err = r.turnedDown(ctx, "applications", with(has, values), key, nil); err != nil {
				errs = append(errs, err)
			}
		}
		if renew {
			found = append(found, Difference{app.Kind, plainly("apiKey"), "", "the new one"})
		}
		if len(found) > 0 {
			if moved || renew {
				maps.Copy(values, key) // the one that it has is for the app before, or no longer good
			}
			body := with(has, values)
			body["syncLevel"] = "fullSync"
			out = append(out, change{found, r.putAnyway("applications", body)})
		}
	}
	return out, errors.Join(errs...)
}

// solver returns what Prowlarr has at the address, or else the one that supervisarr added.
func (p *Prowlarr) solver(ctx context.Context, address string) (object, error) {
	var all []object
	if err := p.get(ctx, "indexerproxy", nil, &all); err != nil {
		return nil, err
	}
	// Prowlarr keeps the name of the kind as it was given, which may be in another case.
	all = slices.DeleteFunc(all, func(o object) bool { return !strings.EqualFold(text(o["implementation"]), solverKind) })
	here := slices.IndexFunc(all, func(o object) bool { at, _ := fieldOf(o, "host"); return sameAddress(at, address) })
	if here >= 0 {
		return all[here], nil
	}
	if ours := named(all, solverName); ours != nil || len(all) == 0 {
		return ours, nil
	}
	return nil, elsewhere("solver", "Prowlarr", len(all))
}

const solverName = "Solver"

const solverTag = "solver"

func (p *Prowlarr) compareSolver(ctx context.Context, r *ruler, want ProwlarrSetup) ([]change, error) {
	if want.Solver == "" {
		return nil, nil
	}
	has, err := p.solver(ctx, want.Solver)
	if err != nil {
		return nil, err
	}
	values := object{"host": want.Solver}
	var found []Difference
	if at, _ := fieldOf(has, "host"); !sameAddress(at, want.Solver) {
		found = append(found, Difference{"Solver", "address", text(at), want.Solver})
	} else if len(ids(has["tags"])) == 0 {
		found = append(found, Difference{"Solver", "has a tag for its indexers", "no", "yes"})
	}
	if want.SolverTimeout != nil {
		seconds := int(want.SolverTimeout.Seconds())
		values["requestTimeout"] = seconds
		if was, _ := fieldOf(has, "requestTimeout"); !same(was, seconds) {
			found = append(found, Difference{"Solver", "gives up after, in seconds", text(was), text(seconds)})
		}
	}
	if len(found) == 0 {
		return nil, nil
	}
	return []change{{found, func(ctx context.Context) error {
		if has != nil && len(ids(has["tags"])) > 0 {
			return r.putAnyway("indexerproxy", with(has, values))(ctx)
		}
		tag, err := p.label(ctx, solverTag)
		if err != nil {
			return err
		}
		if has != nil {
			body := with(has, values)
			body["tags"] = []int{tag}
			return r.putAnyway("indexerproxy", body)(ctx)
		}
		blank, err := r.schema(ctx, "indexerproxy", solverKind)
		if err != nil {
			return err
		}
		body := with(blank, values)
		body["name"], body["tags"] = solverName, []int{tag}
		return r.post("indexerproxy", body)(ctx)
	}}}, nil
}

// --- Indexers ---

// searchTimes is when the apps search an indexer.
type searchTimes struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	RSS         bool   `json:"enableRss"`
	Automatic   bool   `json:"enableAutomaticSearch"`
	Interactive bool   `json:"enableInteractiveSearch"`
}

// fits reports whether those are the searches of season packs, or else all of them.
func (p searchTimes) fits(packs bool) bool { return packs && p.packs() || !packs && p.always() }

func (p searchTimes) packs() bool  { return p.Interactive && !p.Automatic && !p.RSS }
func (p searchTimes) always() bool { return p.Interactive && p.Automatic && p.RSS }

func (p *Prowlarr) profiles(ctx context.Context) (out []searchTimes, err error) {
	return out, p.get(ctx, "appprofile", nil, &out)
}

// profileFor returns the ID of a profile: the one in use when it fits, and else another, which it makes when there is
// none.
func (p *Prowlarr) profileFor(ctx context.Context, used int, packs bool) (int, error) {
	all, err := p.profiles(ctx)
	if err != nil {
		return 0, err
	}
	first := 0
	for _, one := range all {
		switch {
		case !one.fits(packs):
		case one.ID == used:
			return used, nil
		case first == 0:
			first = one.ID
		}
	}
	if first != 0 {
		return first, nil
	}
	name := "All searches"
	if packs {
		name = "Season packs"
	}
	var made searchTimes
	err = p.do(ctx, callTimeout, http.MethodPost, "appprofile", nil, object{
		"name": name, "enableRss": !packs, "enableAutomaticSearch": !packs, "enableInteractiveSearch": true, "minimumSeeders": 1,
	}, &made)
	return made.ID, err
}

func (p *Prowlarr) compareIndexers(ctx context.Context, r *ruler, want ProwlarrSetup) (out []change, err error) {
	if !want.Listed {
		return nil, nil
	}
	var all []object
	if err := p.get(ctx, "indexer", nil, &all); err != nil {
		return nil, err
	}
	profiles, err := p.profiles(ctx)
	if err != nil {
		return nil, err
	}
	marked, err := p.Tag(ctx, mark)
	if err != nil {
		return nil, err
	}
	var solves []int
	if want.Solver != "" {
		solver, err := p.solver(ctx, want.Solver)
		if err != nil {
			return nil, err
		}
		solves = ids(solver["tags"])
	}
	var errs []error
	for _, one := range want.Indexers {
		has := named(all, one.Name)
		if has == nil {
			out = append(out, change{[]Difference{{Part: one.Name, What: "indexer", To: "added"}}, func(ctx context.Context) error { return p.add(ctx, want.Solver, one) }})
			continue
		}
		if of := text(has["definitionName"]); !strings.EqualFold(of, one.Definition) {
			errs = append(errs, &PartError{one.Name, fmt.Errorf("it is %s in Prowlarr, not %s: rename or remove it there", of, one.Definition)})
			continue
		}
		found, err := unlike(has, one, profiles, solves, marked)
		if err != nil {
			errs = append(errs, &PartError{one.Name, err})
			continue
		}
		if len(found) > 0 {
			out = append(out, change{found, func(ctx context.Context) error {
				body, err := p.dress(ctx, has, want.Solver, one)
				if err != nil {
					return err
				}
				return r.putAnyway("indexer", body)(ctx)
			}})
		}
	}
	for _, has := range all {
		name := text(has["name"])
		if marked == 0 || !slices.Contains(ids(has["tags"]), marked) || slices.ContainsFunc(want.Indexers, func(i IndexerSetup) bool { return strings.EqualFold(i.Name, name) }) {
			continue
		}
		body := maps.Clone(has)
		body["enable"] = false
		body["tags"] = slices.DeleteFunc(ids(has["tags"]), func(id int) bool { return id == marked })
		out = append(out, change{[]Difference{{name, "turned on", yes(has["enable"]), "no"}}, r.putAnyway("indexer", body)})
	}
	return out, errors.Join(errs...)
}

// values is the settings of an indexer that are to be set.
func (i IndexerSetup) values() object {
	out := object{}
	maps.Copy(out, i.Settings)
	if i.Address != "" {
		out["baseUrl"] = i.Address
	}
	return out
}

func (i IndexerSetup) priority() int {
	if i.Priority == 0 {
		return usualPriority
	}
	return i.Priority
}

// unlike compares an indexer.
func unlike(has object, want IndexerSetup, profiles []searchTimes, solves []int, marked int) (out []Difference, err error) {
	differ := func(what string, was, now any) { out = append(out, Difference{want.Name, what, text(was), text(now)}) }
	if has["enable"] == want.Off {
		differ("turned on", yes(has["enable"]), yes(!want.Off))
	}
	if int(number(has["priority"])) != want.priority() {
		differ("priority", has["priority"], want.priority())
	}
	i := slices.IndexFunc(profiles, func(p searchTimes) bool { return p.ID == int(number(has["appProfileId"])) })
	if i < 0 || !profiles[i].fits(want.Packs) {
		names := map[bool]string{true: "season packs", false: "all"}
		was := "other"
		if i >= 0 && (profiles[i].packs() || profiles[i].always()) {
			was = names[profiles[i].packs()]
		}
		differ("searches", was, names[want.Packs])
	}
	tags := ids(has["tags"])
	if solved := slices.ContainsFunc(tags, func(id int) bool { return slices.Contains(solves, id) }); solved != want.Solver {
		differ("uses the solver", yes(solved), yes(want.Solver))
	}
	if marked == 0 || !slices.Contains(tags, marked) {
		differ("looked after by supervisarr", "no", "yes")
	}
	values := want.values()
	for _, key := range slices.Sorted(maps.Keys(values)) {
		was, ok := fieldOf(has, key)
		if !ok {
			return nil, fmt.Errorf("%s: it has no setting called %q", want.Name, key)
		}
		switch {
		case key == "baseUrl" && sameAddress(was, values[key]), same(was, values[key]), was == masked: // one that is hidden can't be compared
		case key == "baseUrl":
			differ("address", was, values[key])
		default:
			differ(key, "another value", "the one you set") // it may be a password
		}
	}
	return out, nil
}

// masked is what Prowlarr gives in place of a password or a key that it has.
const masked = "********"

// dress returns an indexer as it's to be, and makes the tags and the profile that it needs.
func (p *Prowlarr) dress(ctx context.Context, has object, solver string, want IndexerSetup) (object, error) {
	values := want.values()
	for key := range values {
		if _, ok := fieldOf(has, key); !ok {
			return nil, fmt.Errorf("it has no setting called %q", key)
		}
	}
	body := with(has, values)
	profile, err := p.profileFor(ctx, int(number(has["appProfileId"])), want.Packs)
	if err != nil {
		return nil, err
	}
	marked, err := p.label(ctx, mark)
	if err != nil {
		return nil, err
	}
	var solves []int
	if solver != "" {
		at, err := p.solver(ctx, solver)
		if err != nil {
			return nil, err
		}
		solves = ids(at["tags"])
	}
	if want.Solver && len(solves) == 0 {
		return nil, errors.New("it needs a solver, and Prowlarr has none yet")
	}
	tags := slices.DeleteFunc(ids(has["tags"]), func(id int) bool { return slices.Contains(solves, id) || id == marked })
	tags = append(tags, marked)
	if want.Solver {
		tags = append(tags, solves[0])
	}
	body["name"], body["enable"], body["priority"], body["appProfileId"], body["tags"] = want.Name, !want.Off, want.priority(), profile, tags
	return body, nil
}

// add adds an indexer. Prowlarr tries it out first, unless it's turned off.
func (p *Prowlarr) add(ctx context.Context, solver string, want IndexerSetup) error {
	blank, err := p.definition(ctx, want.Definition)
	if err != nil {
		return err
	}
	body, err := p.dress(ctx, blank, solver, want)
	if err != nil {
		return err
	}
	return said(p.do(ctx, tryTimeout, http.MethodPost, "indexer", nil, body, nil))
}

func (p *Prowlarr) definition(ctx context.Context, name string) (object, error) {
	var all []object
	if err := p.do(ctx, tryTimeout, http.MethodGet, "indexer/schema", nil, nil, &all); err != nil {
		return nil, err
	}
	for _, o := range all {
		if strings.EqualFold(text(o["definitionName"]), name) {
			return o, nil
		}
	}
	return nil, fmt.Errorf("prowlarr knows no site called %q", name)
}

// said makes an error of what Prowlarr says is wrong, when it does.
func said(err error) error {
	status, ok := errors.AsType[*StatusError](err)
	if !ok || status.Code != http.StatusBadRequest {
		return err
	}
	var reasons []struct {
		Text string `json:"errorMessage"`
	}
	if json.Unmarshal([]byte(status.Body), &reasons) != nil || len(reasons) == 0 || reasons[0].Text == "" {
		return err
	}
	return Refusal(reasons[0].Text)
}

// Refusal is why Prowlarr doesn't take an indexer, in its own words.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// Site is one that Prowlarr can search.
type Site struct {
	Definition string   `json:"definitionName"`
	Name       string   `json:"name"`
	Privacy    string   `json:"privacy"` // public, semiPrivate or private
	Protocol   string   `json:"protocol"`
	Addresses  []string `json:"indexerUrls"`
	Can        struct {
		Categories []category `json:"categories"`
	} `json:"capabilities"`
}

// category is a kind of thing on a site, by the numbers that all indexers use.
type category struct {
	ID   int        `json:"id"`
	Subs []category `json:"subCategories"`
}

const (
	filmCategory  = 2 // of a thousand
	showCategory  = 5
	animeCategory = 5070
)

// Holds says what is on a site: "films", "shows", "films and shows" or "anime". It's "" for none of them.
func (s Site) Holds() string {
	var films, shows, anime bool
	for _, c := range s.Can.Categories {
		all := c.Subs
		if len(all) == 0 {
			all = []category{c}
		}
		for _, one := range all {
			films = films || one.ID/1000 == filmCategory
			anime = anime || one.ID == animeCategory
			shows = shows || one.ID/1000 == showCategory && one.ID != animeCategory
		}
	}
	switch {
	case films && shows:
		return "films and shows"
	case anime && !shows: // with films among it, or without
		return "anime"
	case films:
		return "films"
	case shows:
		return "shows"
	}
	return ""
}

// Sites returns every one that Prowlarr can search for torrents.
func (p *Prowlarr) Sites(ctx context.Context) ([]Site, error) {
	var all []Site
	if err := p.do(ctx, tryTimeout, http.MethodGet, "indexer/schema", nil, nil, &all); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(s Site) bool { return s.Protocol != "torrent" || s.Definition == "" }), nil
}

// SiteIndexer is an indexer as Prowlarr has it.
type SiteIndexer struct {
	ID int
	IndexerSetup
	// Until is when Prowlarr tries it again, after failures. It's zero for one that works.
	Until     time.Time
	Addresses []string
}

// Kept returns the indexers in Prowlarr. solver tells which of them use it.
func (p *Prowlarr) Kept(ctx context.Context, solver string) ([]SiteIndexer, error) {
	var all []object
	if err := p.get(ctx, "indexer", nil, &all); err != nil {
		return nil, err
	}
	profiles, err := p.profiles(ctx)
	if err != nil {
		return nil, err
	}
	var failing []struct {
		Indexer int        `json:"indexerId"`
		Until   *time.Time `json:"disabledTill"`
	}
	if err := p.get(ctx, "indexerstatus", nil, &failing); err != nil {
		return nil, err
	}
	var solves []int
	if solver != "" {
		if at, err := p.solver(ctx, solver); err == nil {
			solves = ids(at["tags"])
		}
	}
	out := make([]SiteIndexer, 0, len(all))
	for _, o := range all {
		if o["protocol"] != "torrent" {
			continue
		}
		address, _ := fieldOf(o, "baseUrl")
		one := SiteIndexer{ID: int(number(o["id"])), IndexerSetup: IndexerSetup{
			Name: text(o["name"]), Definition: text(o["definitionName"]), Address: text(address), Priority: int(number(o["priority"])), Off: o["enable"] != true,
			Packs:  slices.ContainsFunc(profiles, func(p searchTimes) bool { return p.ID == int(number(o["appProfileId"])) && p.packs() }),
			Solver: slices.ContainsFunc(ids(o["tags"]), func(id int) bool { return slices.Contains(solves, id) }),
		}}
		list, _ := o["indexerUrls"].([]any)
		for _, at := range list {
			one.Addresses = append(one.Addresses, text(at))
		}
		for _, f := range failing {
			if f.Indexer == one.ID && f.Until != nil {
				one.Until = *f.Until
			}
		}
		out = append(out, one)
	}
	return out, nil
}

// Paused returns when Prowlarr tries each indexer again that it has paused after failures, by name.
func (p *Prowlarr) Paused(ctx context.Context) (map[string]time.Time, error) {
	var failing []struct {
		Indexer int        `json:"indexerId"`
		Until   *time.Time `json:"disabledTill"`
	}
	if err := p.get(ctx, "indexerstatus", nil, &failing); err != nil || len(failing) == 0 {
		return nil, err
	}
	var all []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := p.get(ctx, "indexer", nil, &all); err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	for _, f := range failing {
		for _, i := range all {
			if i.ID == f.Indexer && f.Until != nil {
				out[i.Name] = *f.Until
			}
		}
	}
	return out, nil
}

// Try has Prowlarr search an indexer once, as it's to be. One that is there and works is no longer paused.
func (p *Prowlarr) Try(ctx context.Context, want IndexerSetup, solver string) error {
	var all []object
	if err := p.get(ctx, "indexer", nil, &all); err != nil {
		return err
	}
	body := named(all, want.Name)
	if body == nil {
		blank, err := p.definition(ctx, want.Definition)
		if err != nil {
			return err
		}
		profiles, err := p.profiles(ctx)
		if err != nil {
			return err
		}
		body = blank
		body["name"] = want.Name
		if len(profiles) > 0 {
			body["appProfileId"] = profiles[0].ID // any will do for a test, but it must be one that is there
		}
	}
	body = with(body, want.values())
	body["enable"] = true
	if want.Solver && solver != "" {
		if at, err := p.solver(ctx, solver); err == nil && at != nil {
			body["tags"] = at["tags"]
		}
	}
	return said(p.do(ctx, tryTimeout, http.MethodPost, tryIndexer, nil, body, nil))
}

// Remove takes an indexer out of Prowlarr, which takes it out of Radarr and Sonarr.
func (p *Prowlarr) Remove(ctx context.Context, name string) error {
	var all []object
	if err := p.get(ctx, "indexer", nil, &all); err != nil {
		return err
	}
	has := named(all, name)
	if has == nil {
		return nil // it's gone already
	}
	return p.do(ctx, callTimeout, http.MethodDelete, "indexer/"+url.PathEscape(text(has["id"])), nil, nil, nil)
}
