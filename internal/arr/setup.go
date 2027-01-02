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
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Setup is how an app is set up around supervisarr. What is nil or empty is left as it is, and nothing is taken away.
type Setup struct {
	Folders []string
	Client  *TorrentClient
	Plex    *PlexLink
	// NewReleases is how often the app reads what is new on the indexers, or 0 for never.
	NewReleases *time.Duration
	// BlockPrograms has a download with a program in it fail.
	BlockPrograms *bool
	// MaxSizeGB is the largest release it takes, or 0 for any.
	MaxSizeGB *int
	// FilmDelayDays and BurnedInSubtitles are Radarr's only.
	FilmDelayDays     *int
	BurnedInSubtitles *bool
	// Region is the country whose dates and age ratings are shown, such as AU.
	Region string
	Names  Names
	// SearchedFor is what each indexer is searched for, by its name in the app.
	SearchedFor map[string]SearchedFor
}

// TorrentClient is the client that downloads are sent to.
type TorrentClient struct {
	URL, Username, Password string
	Category                string // "" leaves the one that is there
	// Works reports whether supervisarr gets in with these itself, for when an app gets in with nothing. A client
	// keeps out whoever tried an old password too often, with the new one as well. It may be nil.
	Works func(context.Context) bool
}

// PlexLink is the server that is told of new files.
type PlexLink struct{ URL, Token string }

// Names is how new files and folders are called, in the app's own form.
type Names struct{ File, Folder, Season, Specials string }

// SearchedFor is the titles that an indexer is searched for.
type SearchedFor string

// What an indexer can be searched for.
const (
	Anime    SearchedFor = "anime"
	NotAnime SearchedFor = "general"
	AllKinds SearchedFor = ""
)

const torrentClientName = "Torrent client"

var (
	errNoMatch = errors.New("none of them is at the address in the configuration, so it's not known which one to use")
	errTheirs  = errors.New("the app has that tag already, for something else: rename it there")
)

// elsewhere is why one that the user added isn't used: its address isn't the one in the configuration.
func elsewhere(what, app string, count int) error {
	return fmt.Errorf("%s: %s has %d: %w", what, app, count, errNoMatch)
}

// SetupDifferences returns what isn't as the setup has it.
func (c *Client) SetupDifferences(ctx context.Context, want Setup) ([]Difference, error) {
	found, err := c.compareSetup(ctx, want)
	return differences(found), err
}

// SetUp changes what isn't as the setup has it. One part that can't be changed doesn't hold up the rest.
func (c *Client) SetUp(ctx context.Context, want Setup) error {
	found, err := c.compareSetup(ctx, want)
	return errors.Join(err, doAll(ctx, found))
}

func differences(found []change) (out []Difference) {
	for _, one := range found {
		out = append(out, one.found...)
	}
	return out
}

// PartError is why a part of an app couldn't be set up.
type PartError struct {
	Part string
	Err  error
}

func (e *PartError) Error() string { return e.Part + ": " + e.Err.Error() }

func (e *PartError) Unwrap() error { return e.Err }

// Parts returns the parts that an error is about.
func Parts(err error) (out []*PartError) {
	if many, ok := err.(interface{ Unwrap() []error }); ok { //nolint:errorlint // it's taken apart here
		for _, one := range many.Unwrap() {
			out = append(out, Parts(one)...)
		}
		return out
	}
	if one, ok := errors.AsType[*PartError](err); ok {
		out = append(out, one)
	}
	return out
}

func doAll(ctx context.Context, found []change) error {
	var errs []error
	for _, one := range found {
		if err := one.do(ctx); err != nil {
			errs = append(errs, &PartError{one.found[0].Part, said(err)})
		}
	}
	return errors.Join(errs...)
}

func (c *Client) compareSetup(ctx context.Context, want Setup) (out []change, err error) {
	r := &ruler{Client: c}
	var errs []error
	for _, compare := range []func(context.Context, Setup) ([]change, error){
		r.compareFolders, r.compareClient, r.comparePlex, r.compareReleases, r.compareRegion, r.compareNames, r.compareTagging, r.compareIndexers,
	} {
		found, err := compare(ctx, want)
		out, errs = append(out, found...), append(errs, err)
	}
	return out, errors.Join(errs...)
}

// --- Fields ---

// fieldOf returns a setting of a provider, such as an indexer or a client.
func fieldOf(o object, name string) (any, bool) {
	for _, f := range objects(o["fields"]) {
		if f["name"] == name {
			return f["value"], true
		}
	}
	return nil, false
}

// with returns a provider with some settings changed. The rest stay, as does any it doesn't have.
func with(o object, values object) object {
	out := maps.Clone(o)
	var fields []any
	for _, f := range objects(o["fields"]) {
		if value, ok := values[text(f["name"])]; ok {
			f = maps.Clone(f)
			f["value"] = value
		}
		fields = append(fields, f)
	}
	out["fields"] = fields
	return out
}

// same compares a value from the app with one that is wanted, whatever kind of number either is.
func same(has, want any) bool {
	if list, ok := want.([]any); ok {
		other, _ := has.([]any)
		if len(list) != len(other) {
			return false
		}
		for _, one := range list {
			if !slices.ContainsFunc(other, func(o any) bool { return same(o, one) }) {
				return false
			}
		}
		return true
	}
	if want == "" && has == nil || want == false && has == nil {
		return true
	}
	if a, ok := numeric(has); ok {
		if b, ok := numeric(want); ok {
			return a == b // as text, a million is 1e+06
		}
	}
	return text(has) == text(want) || reflect.DeepEqual(has, want)
}

// serverParts is an address in the parts that the apps keep it in.
func serverParts(address string) (object, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if u.Port() != "" {
		if port, err = strconv.Atoi(u.Port()); err != nil {
			return nil, err
		}
	}
	return object{"host": u.Hostname(), "port": port, "useSsl": u.Scheme == "https", "urlBase": strings.TrimRight(u.Path, "/")}, nil
}

func (r *ruler) schema(ctx context.Context, path, implementation string) (object, error) {
	var all []object
	if err := r.get(ctx, path+"/schema", nil, &all); err != nil {
		return nil, err
	}
	for _, o := range all {
		if o["implementation"] == implementation {
			return o, nil
		}
	}
	return nil, fmt.Errorf("the app has no %s", implementation)
}

// putAnyway sends a provider back without having the app try it out.
func (r *ruler) putAnyway(path string, o object) func(context.Context) error {
	return func(ctx context.Context) error {
		return r.do(ctx, callTimeout, http.MethodPut, path+"/"+text(o["id"]), url.Values{"forceSave": {"true"}}, o, nil)
	}
}

// hidden is what the apps give in place of a password.
const hidden = "********"

// turnedDown reports whether the password that an app has for another is no longer good, and the one in secret is.
// The apps don't say what they have, so they try both. One that can't be reached turns down neither, and is an error.
// When both are turned down, works has the last word.
func (r *ruler) turnedDown(ctx context.Context, path string, has, secret object, works func(context.Context) bool) (bool, error) {
	for key, value := range secret {
		was, ok := fieldOf(has, key)
		if !ok || text(value) == "" {
			return false, nil
		}
		if text(was) != hidden {
			return text(was) != text(value), nil
		}
	}
	if old, err := r.try(ctx, path, has); old != refused {
		return false, err
	}
	now, err := r.try(ctx, path, with(has, secret))
	return now == worked || now == refused && works != nil && works(ctx), err
}

type tried int

const (
	unknown tried = iota // it couldn't be reached
	worked
	refused
)

// try has the app try another out. Only what is unknown comes with an error.
func (r *ruler) try(ctx context.Context, path string, o object) (tried, error) {
	// Without a category, as an app adds one that the client lacks.
	o = with(o, object{"tvCategory": "", "tvImportedCategory": "", "movieCategory": "", "movieImportedCategory": ""})
	err := r.do(ctx, 15*time.Second, http.MethodPost, path+"/test", nil, o, nil)
	if err == nil {
		return worked, nil
	}
	reply, ok := errors.AsType[*StatusError](err)
	if !ok || reply.Code != http.StatusBadRequest {
		return unknown, err
	}
	var faults []struct {
		IsWarning bool `json:"isWarning"`
	}
	if json.Unmarshal([]byte(reply.Body), &faults) != nil {
		return unknown, err
	}
	for _, f := range faults {
		if !f.IsWarning {
			return refused, nil
		}
	}
	return worked, nil // such as that a category is recommended
}

// isFilms reports whether the app is Radarr, by its settings of names.
func (r *ruler) isFilms(ctx context.Context) (bool, error) {
	if r.naming == nil {
		if err := r.get(ctx, "config/naming", nil, &r.naming); err != nil {
			return false, err
		}
	}
	_, films := r.naming["renameMovies"]
	return films, nil
}

// --- Folders ---

func (r *ruler) compareFolders(ctx context.Context, want Setup) (out []change, err error) {
	if len(want.Folders) == 0 {
		return nil, nil
	}
	has, err := r.RootFolders(ctx)
	if err != nil {
		return nil, err
	}
	for _, path := range want.Folders {
		if !slices.ContainsFunc(has, func(f RootFolder) bool { return f.At(path) }) {
			out = append(out, change{[]Difference{{Part: "Folder", What: path, To: "added"}}, r.post("rootfolder", object{"path": path})})
		}
	}
	return out, nil
}

// --- The client and Plex ---

// linked compares a server that the app has the details of: the one at the address, or else the one that supervisarr
// added. set is what it must have besides the address, and made what a new one starts with. works is for turnedDown.
func (r *ruler) linked(ctx context.Context, path, implementation, name, address string, set, secret, top, made object, works func(context.Context) bool) ([]change, error) {
	at, err := serverParts(address)
	if err != nil {
		return nil, err
	}
	var all []object
	if err := r.get(ctx, path, nil, &all); err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(o object) bool { return o["implementation"] != implementation })
	here := slices.IndexFunc(all, func(o object) bool {
		host, _ := fieldOf(o, "host")
		port, _ := fieldOf(o, "port")
		base, _ := fieldOf(o, "urlBase")
		return strings.EqualFold(text(host), text(at["host"])) && same(port, at["port"]) && strings.Trim(text(base), "/") == strings.Trim(text(at["urlBase"]), "/")
	})
	moved := here < 0
	if moved {
		here = slices.IndexFunc(all, func(o object) bool { return o["name"] == name })
	}
	switch {
	case here < 0 && len(all) > 0:
		return nil, elsewhere(name, "the app", len(all))
	case here < 0:
		blank, err := r.schema(ctx, path, implementation)
		if err != nil {
			return nil, err
		}
		values := maps.Clone(at)
		maps.Copy(values, set)
		maps.Copy(values, secret)
		maps.Copy(values, made)
		body := with(blank, values)
		maps.Copy(body, top)
		body["name"] = name
		return []change{{[]Difference{{Part: name, What: address, To: "added"}}, r.post(path, body)}}, nil
	}
	has := all[here]
	values := maps.Clone(at)
	maps.Copy(values, set)
	var found []Difference
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if was, ok := fieldOf(has, key); ok && !same(was, values[key]) {
			found = append(found, Difference{name, plainly(key), text(was), text(values[key])})
		}
	}
	for _, key := range slices.Sorted(maps.Keys(top)) {
		if was, ok := has[key]; ok && was != top[key] {
			found = append(found, Difference{name, plainly(key), yes(was), yes(top[key])})
		}
	}
	var renew bool
	if !moved {
		renew, err = r.turnedDown(ctx, path, with(has, values), secret, works)
	}
	if renew {
		for key := range secret {
			found = append(found, Difference{name, plainly(key), "", "the new one"})
		}
	}
	if len(found) == 0 {
		return nil, err
	}
	if moved || renew {
		maps.Copy(values, secret) // the one that it has is for the server before, or no longer good
	}
	body := with(has, values)
	for key, value := range top {
		if _, ok := has[key]; ok {
			body[key] = value
		}
	}
	return []change{{found, r.putAnyway(path, body)}}, err
}

var plainNames = map[string]string{
	"useSsl": "https", "urlBase": "path", "tvCategory": "category", "movieCategory": "category", "enable": "turned on",
	"removeCompletedDownloads": "cleared once imported", "onDownload": "told of new files", "onUpgrade": "told of better files", "onRename": "told of new names",
	"updateLibrary": "looks for new files", "authToken": "token", "apiKey": "key",
}

func plainly(key string) string {
	if name, ok := plainNames[key]; ok {
		return name
	}
	return key
}

func (r *ruler) compareClient(ctx context.Context, want Setup) ([]change, error) {
	c := want.Client
	if c == nil {
		return nil, nil
	}
	films, err := r.isFilms(ctx)
	if err != nil {
		return nil, err
	}
	key, usual := "tvCategory", "sonarr"
	if films {
		key, usual = "movieCategory", "radarr"
	}
	set, made := object{}, object{key: usual}
	if c.Category != "" {
		set[key], made = c.Category, nil
	}
	if c.Username != "" {
		set["username"] = c.Username
	}
	return r.linked(ctx, "downloadclient", "QBittorrent", torrentClientName, c.URL, set, object{"password": c.Password}, object{"enable": true, "removeCompletedDownloads": true}, made, c.Works)
}

func (r *ruler) comparePlex(ctx context.Context, want Setup) ([]change, error) {
	if want.Plex == nil {
		return nil, nil
	}
	return r.linked(ctx, "notification", "PlexServer", "Plex", want.Plex.URL, object{"updateLibrary": true}, object{"authToken": want.Plex.Token},
		object{"onDownload": true, "onUpgrade": true, "onRename": true}, nil, nil)
}

// --- Settings that there is one of ---

// settle compares a page of the app's settings.
func (r *ruler) settle(part, path string, has, want object, called func(key string) (name, was, now string)) []change {
	var found []Difference
	body := maps.Clone(has)
	for _, key := range slices.Sorted(maps.Keys(want)) {
		if was, ok := has[key]; ok && !same(was, want[key]) {
			name, from, to := called(key)
			found, body[key] = append(found, Difference{part, name, from, to}), want[key]
		}
	}
	if len(found) == 0 {
		return nil
	}
	return []change{{found, r.put(path, body)}}
}

func (r *ruler) compareReleases(ctx context.Context, want Setup) ([]change, error) {
	set := object{}
	if want.NewReleases != nil {
		set["rssSyncInterval"] = int(want.NewReleases.Minutes())
	}
	if want.MaxSizeGB != nil {
		set["maximumSize"] = *want.MaxSizeGB * 1024
	}
	if want.FilmDelayDays != nil {
		set["availabilityDelay"] = *want.FilmDelayDays
	}
	if want.BurnedInSubtitles != nil {
		set["allowHardcodedSubs"] = *want.BurnedInSubtitles
	}
	if len(set) == 0 {
		return nil, nil
	}
	var has object
	if err := r.get(ctx, "config/indexer", nil, &has); err != nil {
		return nil, err
	}
	// Sonarr doesn't have the last two, which settle then leaves out.
	return r.settle("New releases", "config/indexer", has, set, func(key string) (string, string, string) {
		say := releaseParts[key]
		return say.name, say.as(has[key]), say.as(set[key])
	}), nil
}

var releaseParts = map[string]struct {
	name string
	as   func(any) string
}{
	"rssSyncInterval":    {"read every", func(v any) string { return minutes(number(v)) }},
	"maximumSize":        {"largest", megabytes},
	"availabilityDelay":  {"films are looked for after", func(v any) string { return text(v) + " days" }},
	"allowHardcodedSubs": {"burned-in subtitles", yes},
}

func megabytes(v any) string {
	switch n := int(number(v)); {
	case n == 0:
		return "no limit"
	case n%1024 == 0:
		return strconv.Itoa(n/1024) + " GB"
	default:
		return strconv.Itoa(n) + " MB"
	}
}

type region struct {
	monday            bool
	week, short, long string
}

var (
	dayFirst   = region{true, "ddd D/M", "D MMM YYYY", "dddd, D MMMM YYYY"}
	monthFirst = region{false, "ddd M/D", "MMM D YYYY", "dddd, MMMM D YYYY"}
	regions    = map[string]region{"AU": dayFirst, "GB": dayFirst, "IE": dayFirst, "NZ": dayFirst, "CA": monthFirst, "US": monthFirst}
)

func (r *ruler) compareRegion(ctx context.Context, want Setup) ([]change, error) {
	if want.Region == "" {
		return nil, nil
	}
	in, ok := regions[want.Region]
	if !ok {
		return nil, fmt.Errorf("there are no dates for %q", want.Region)
	}
	var ui object
	if err := r.get(ctx, "config/ui", nil, &ui); err != nil {
		return nil, err
	}
	first := 0
	if in.monday {
		first = 1
	}
	dates := object{"firstDayOfWeek": first, "calendarWeekColumnHeader": in.week, "shortDateFormat": in.short, "longDateFormat": in.long}
	names := map[string]string{"firstDayOfWeek": "first day of the week", "calendarWeekColumnHeader": "week", "shortDateFormat": "short", "longDateFormat": "long"}
	out := r.settle("Dates", "config/ui", ui, dates, func(key string) (string, string, string) {
		if key == "firstDayOfWeek" {
			return names[key], dayName(ui[key]), dayName(float64(first))
		}
		return names[key], text(ui[key]), text(dates[key])
	})
	films, err := r.isFilms(ctx)
	if err != nil || !films {
		return out, err // Sonarr's age ratings come with the show
	}
	var metadata object
	if err := r.get(ctx, "config/metadata", nil, &metadata); err != nil {
		return out, err
	}
	country := strings.ToLower(want.Region)
	return append(out, r.settle("Age ratings", "config/metadata", metadata, object{"certificationCountry": country}, func(key string) (string, string, string) {
		return "from", strings.ToUpper(text(metadata[key])), want.Region
	})...), nil
}

func dayName(n any) string { return time.Weekday(int(number(n)) % 7).String() }

func (r *ruler) compareNames(ctx context.Context, want Setup) ([]change, error) {
	if want.Names == (Names{}) {
		return nil, nil
	}
	films, err := r.isFilms(ctx)
	if err != nil {
		return nil, err
	}
	set := object{}
	use := func(value string, keys ...string) {
		for _, key := range keys {
			if value != "" {
				set[key] = value
			}
		}
	}
	if films {
		use(want.Names.Folder, "movieFolderFormat")
		use(want.Names.File, "standardMovieFormat")
	} else {
		use(want.Names.Folder, "seriesFolderFormat")
		use(want.Names.Season, "seasonFolderFormat")
		use(want.Names.Specials, "specialsFolderFormat")
		use(want.Names.File, "standardEpisodeFormat", "dailyEpisodeFormat", "animeEpisodeFormat")
	}
	if want.Names.File != "" {
		// The names are only used with the first, and the rest keep them in order.
		if films {
			set["renameMovies"], set["colonReplacementFormat"] = true, "smart"
		} else {
			set["renameEpisodes"], set["colonReplacementFormat"], set["multiEpisodeStyle"] = true, smartColons, prefixedRange
		}
		set["replaceIllegalCharacters"] = true
	}
	return r.settle("Names", "config/naming", r.naming, set, func(key string) (string, string, string) {
		if on, ok := set[key].(bool); ok {
			return namingParts[key], yes(r.naming[key]), yes(on)
		}
		if key == "multiEpisodeStyle" || key == "colonReplacementFormat" {
			return namingParts[key], "another way", "supervisarr's"
		}
		return namingParts[key], text(r.naming[key]), text(set[key])
	}), nil
}

const (
	smartColons   = 4 // " -" or "-", by what is around it
	prefixedRange = 5 // S01E01-E03
)

var namingParts = map[string]string{
	"movieFolderFormat": "folders", "standardMovieFormat": "films", "seriesFolderFormat": "show folders", "seasonFolderFormat": "season folders", "specialsFolderFormat": "specials folder",
	"standardEpisodeFormat": "episodes", "dailyEpisodeFormat": "daily episodes", "animeEpisodeFormat": "anime episodes", "renameMovies": "new files are renamed",
	"renameEpisodes": "new files are renamed", "replaceIllegalCharacters": "what a name can't have is replaced", "colonReplacementFormat": "colons", "multiEpisodeStyle": "several episodes in a file",
}

// --- What an indexer is searched for ---

// An app searches an indexer that has a tag only for the titles with it, and its own rules put those on titles.

// ourRules is what the names of supervisarr's own start with.
const ourRules = "Search: "

const genreTest, originalTest = "GenreSpecification", "OriginalLanguageSpecification"

type autoTag struct {
	name    string
	tag     SearchedFor
	removes bool // takes the tag off a title that the rules no longer fit
	tests   []any
}

// tagged reports whether any indexer is for some titles only.
func (s Setup) tagged() bool {
	for _, of := range s.SearchedFor {
		if of != AllKinds {
			return true
		}
	}
	return false
}

func (r *ruler) autoTags(ctx context.Context) ([]autoTag, error) {
	test := func(name, kind string, not bool, value any) any {
		return object{"name": name, "implementation": kind, "negate": not, "required": true, "fields": []any{object{"name": "value", "value": value}}}
	}
	genre := func(name string, not bool) any { return test(name, genreTest, not, []any{name}) }
	films, err := r.isFilms(ctx)
	if err != nil {
		return nil, err
	}
	if !films {
		return []autoTag{{ourRules + "anime", Anime, true, []any{genre("Anime", false)}}, {ourRules + "general", NotAnime, true, []any{genre("Anime", true)}}}, nil
	}
	// Films have no anime genre, so it's animation that was made in Japanese.
	japanese, err := r.language(ctx, "Japanese")
	if err != nil {
		return nil, err
	}
	return []autoTag{
		{ourRules + "anime", Anime, true, []any{genre("Animation", false), test("Japanese", originalTest, false, japanese)}},
		// Two, as all the tests of one must hold. Neither takes the tag off, or it would take away the other's.
		{ourRules + "general, not animation", NotAnime, false, []any{genre("Animation", true)}},
		{ourRules + "general, not Japanese", NotAnime, false, []any{test("Japanese", originalTest, true, japanese)}},
	}, nil
}

// label returns the ID of a tag, which it makes when there is none.
func (c *Client) label(ctx context.Context, name string) (int, error) {
	id, err := c.Tag(ctx, name)
	if err != nil || id != 0 {
		return id, err
	}
	return c.CreateTag(ctx, name)
}

// isOurs reports whether supervisarr's rules put the tags on titles, or could. A tag of the same name that the user has
// for something else is left alone.
func (r *ruler) isOurs(ctx context.Context, rules []object) (bool, error) {
	for _, one := range rules {
		if strings.HasPrefix(text(one["name"]), ourRules) {
			return true, nil
		}
	}
	for _, of := range []SearchedFor{Anime, NotAnime} {
		id, err := r.Tag(ctx, string(of))
		if err != nil {
			return false, err
		}
		if id == 0 {
			continue
		}
		var used object
		if err := r.get(ctx, "tag/detail/"+strconv.Itoa(id), nil, &used); err != nil {
			return false, err
		}
		for _, by := range used {
			if list, ok := by.([]any); ok && len(list) > 0 {
				return false, nil
			}
		}
	}
	return true, nil
}

func (r *ruler) compareTagging(ctx context.Context, want Setup) (out []change, err error) {
	if !want.tagged() {
		return nil, nil
	}
	tags, err := r.autoTags(ctx)
	if err != nil {
		return nil, err
	}
	var all []object
	if err := r.get(ctx, "autotagging", nil, &all); err != nil {
		return nil, err
	}
	if ours, err := r.isOurs(ctx, all); err != nil || !ours {
		return nil, cmp.Or(err, error(&PartError{"Search tags", errTheirs}))
	}
	for _, t := range tags {
		has := named(all, t.name)
		id, err := r.Tag(ctx, string(t.tag))
		if err != nil {
			return nil, err
		}
		if has != nil && id != 0 && slices.Equal(ids(has["tags"]), []int{id}) && has["removeTagsAutomatically"] == t.removes && slices.Equal(testValues(has["specifications"]), testValues(t.tests)) {
			continue
		}
		change := change{found: []Difference{{Part: t.name, What: "tags titles", To: "added"}}}
		if has != nil {
			change.found[0].From, change.found[0].To = "other rules", "supervisarr's"
		}
		change.do = func(ctx context.Context) error {
			id, err := r.label(ctx, string(t.tag))
			if err != nil {
				return err
			}
			body := object{"name": t.name, "removeTagsAutomatically": t.removes, "tags": []int{id}, "specifications": t.tests}
			if has == nil {
				return r.post("autotagging", body)(ctx)
			}
			body["id"] = has["id"]
			return r.put("autotagging", body)(ctx)
		}
		out = append(out, change)
	}
	if len(out) > 0 {
		// The titles that are there only get their tags when the app next reads about them.
		last, refresh := &out[len(out)-1], "RefreshSeries"
		if films, _ := r.isFilms(ctx); films {
			refresh = "RefreshMovie"
		}
		do := last.do
		last.do = func(ctx context.Context) error {
			if err := do(ctx); err != nil {
				return err
			}
			return r.do(ctx, callTimeout, http.MethodPost, "command", nil, map[string]any{"name": refresh}, nil)
		}
	}
	return out, nil
}

func ids(v any) []int {
	out := []int{}
	if list, ok := v.([]any); ok {
		for _, one := range list {
			out = append(out, int(number(one)))
		}
	}
	slices.Sort(out)
	return out
}

func testValues(v any) (out []string) {
	for _, t := range objects(v) {
		value, _ := fieldOf(t, "value")
		out = append(out, fmt.Sprint(t["implementation"], t["negate"], t["required"], value))
	}
	slices.Sort(out)
	return out
}

// mostTagged is how many titles in ten must have a tag before an indexer is kept for some of them, as one without any
// finds nothing there. A few never get one, such as those that the app can no longer read about.
const mostTagged = 9

// ready reports whether the titles have their tags.
func (r *ruler) ready(ctx context.Context, tags []int) (bool, error) {
	films, err := r.isFilms(ctx)
	if err != nil {
		return false, err
	}
	path := "series"
	if films {
		path = "movie"
	}
	var all []struct {
		Tags []int `json:"tags"`
	}
	if err := r.get(ctx, path, nil, &all); err != nil {
		return false, err
	}
	with := 0
	for _, t := range all {
		if slices.ContainsFunc(t.Tags, func(id int) bool { return slices.Contains(tags, id) }) {
			with++
		}
	}
	return with*10 >= len(all)*mostTagged, nil
}

// --- Indexers ---

// What an app can turn away in a torrent: programs, and other files that run something, such as shortcuts.
var programs = []any{0, 1}

func (r *ruler) compareIndexers(ctx context.Context, want Setup) (out []change, err error) {
	if want.BlockPrograms == nil && len(want.SearchedFor) == 0 {
		return nil, nil
	}
	var all []object
	if err := r.get(ctx, "indexer", nil, &all); err != nil {
		return nil, err
	}
	tags := map[SearchedFor]int{}
	for _, of := range []SearchedFor{Anime, NotAnime} {
		if tags[of], err = r.Tag(ctx, string(of)); err != nil {
			return nil, err
		}
	}
	searched := want.SearchedFor
	if len(searched) > 0 {
		var rules []object
		if err := r.get(ctx, "autotagging", nil, &rules); err != nil {
			return nil, err
		}
		if ours, err := r.isOurs(ctx, rules); err != nil {
			return nil, err
		} else if !ours {
			searched = nil
		}
	}
	made := slices.DeleteFunc([]int{tags[Anime], tags[NotAnime]}, func(id int) bool { return id == 0 })
	var isReady *bool
	for _, has := range all {
		if has["protocol"] != "torrent" {
			continue
		}
		name := text(has["name"])
		part := "Indexer " + strings.TrimSuffix(name, FromProwlarr)
		body, found := has, []Difference(nil)
		if want.BlockPrograms != nil {
			blocks := object{"failDownloads": []any{}, "rejectTorrentFilesWithBlockedExtensionsWhileGrabbing": *want.BlockPrograms}
			if *want.BlockPrograms {
				blocks["failDownloads"] = programs
			}
			for key, value := range blocks {
				if was, ok := fieldOf(has, key); ok && !same(was, value) {
					found = []Difference{{part, "blocks programs", yes(!*want.BlockPrograms), yes(*want.BlockPrograms)}}
				}
			}
			body = with(has, blocks)
		}
		// Without the tag there are no titles with it either.
		if of, ok := searchedBy(searched, name); ok && (of == AllKinds || tags[of] != 0) {
			others := slices.DeleteFunc(ids(has["tags"]), func(id int) bool { return slices.Contains(made, id) })
			now := others
			if of != AllKinds {
				now = append(slices.Clone(others), tags[of])
			}
			slices.Sort(now)
			if !slices.Equal(now, ids(has["tags"])) {
				if of != AllKinds && isReady == nil {
					yes, err := r.ready(ctx, made)
					if err != nil {
						return nil, err
					}
					isReady = &yes
				}
				if of == AllKinds || *isReady {
					found = append(found, Difference{part, "searched for", kinds(ids(has["tags"]), tags), kindName(of)})
					body = maps.Clone(body)
					body["tags"] = now
				}
			}
		}
		if len(found) > 0 {
			out = append(out, change{found, r.putAnyway("indexer", body)})
		}
	}
	return out, nil
}

func searchedBy(all map[string]SearchedFor, name string) (SearchedFor, bool) {
	for one, of := range all {
		if strings.EqualFold(one, name) {
			return of, true
		}
	}
	return AllKinds, false
}

func kinds(has []int, tags map[SearchedFor]int) string {
	for of, id := range tags {
		if id != 0 && slices.Contains(has, id) {
			return kindName(of)
		}
	}
	return kindName(AllKinds)
}

func kindName(of SearchedFor) string {
	return map[SearchedFor]string{Anime: "anime", NotAnime: "all but anime", AllKinds: "everything"}[of]
}
