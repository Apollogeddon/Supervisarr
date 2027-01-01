package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// setupPage is every setting, in pairs of cards.
type setupPage struct {
	Notice, Problem string
	SetUp           *setUpNote
	Cards           []setupCard
	Libraries       []fact
	// Locked is that nothing can be changed here, and Some that a part can't.
	Locked, Some bool
}

type setupCard struct {
	Name, Icon string
	Rows       []setting
}

// setting is one row: a value, and what it can be when the page can change it.
type setting struct {
	Name, Key string
	Value     string
	Typed     bool // rather than picked
	Hint      string
	Choices   []answer
}

type answer struct {
	Value, Name string
	On          bool
}

// betterKeys sets two settings with one answer: whether better copies are listed, and from how many points.
const betterKeys = "better_copies better_copies_gain"

// filmKeys sets two settings to the same: what a film's file is called, and its folder.
const filmKeys = "apps.names.film apps.names.film_folder"

func (h *handler) setup(w http.ResponseWriter, r *http.Request) {
	p := h.newSetup(r.Context())
	if r.URL.Query().Get("done") == "saved" {
		p.Notice = "Saved. supervisarr is starting again with the new settings."
	}
	if h.source.Settings().Unsaved != nil {
		p.Problem = "Some of what was saved here isn't used, as it doesn't go with the config file. The log says what."
	}
	h.render(w, http.StatusOK, "setup", p)
}

func (h *handler) saveSetup(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<14)
	if err := r.ParseForm(); err != nil {
		h.fail(w, http.StatusBadRequest, failure{"Setup", "supervisarr didn't understand that button", oldPage, "/setup", "See the settings"})
		return
	}
	c := h.source.Settings()
	p, changes := newSetup(c), map[string]string{}
	// The buttons that start setting an app up are on both pages, and change nothing else.
	for key, page := range map[string]string{"apps.manage": "/setup", "prowlarr.manage": "/setup/indexers"} {
		if !r.PostForm.Has(key) || c.Fixed(key) {
			continue
		}
		if err := h.source.ChangeSettings(map[string]string{key: r.PostFormValue(key)}); err != nil {
			h.log.Warn("could not save the settings", "err", err)
			h.fail(w, http.StatusUnprocessableEntity, failure{"Setup", "That couldn't be saved", oldPage, page, "See the settings"})
			return
		}
		http.Redirect(w, r, page, http.StatusSeeOther)
		return
	}
	for i := range p.Cards {
		for j := range p.Cards[i].Rows {
			row := &p.Cards[i].Rows[j]
			if row.Key == "" || !r.PostForm.Has(row.Key) {
				continue
			}
			given := strings.TrimSpace(r.PostFormValue(row.Key))
			if given == row.now() {
				continue
			}
			row.set(given)
			if row.Key != betterKeys {
				for _, key := range strings.Fields(row.Key) {
					changes[key] = given
				}
				continue
			}
			changes["better_copies"] = strconv.FormatBool(given != "off")
			if given != "off" {
				changes["better_copies_gain"] = given
			}
		}
	}
	if len(changes) == 0 {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if err := h.source.ChangeSettings(changes); err != nil {
		// What was filled in stays, to be put right.
		p.Problem = "Nothing was saved. " + sentence(strings.ReplaceAll(err.Error(), "\n", ". ")) + "."
		if errors.Is(err, config.ErrFixed) {
			p.Problem = "Nothing was saved. The config file sets one of these by now."
		}
		h.log.Warn("could not save the settings", "err", err)
		h.render(w, http.StatusUnprocessableEntity, "setup", p)
		return
	}
	h.log.Info("settings changed on the page", "settings", len(changes))
	http.Redirect(w, r, "/setup?done=saved", http.StatusSeeOther)
}

// now is the value that the form starts with.
func (s setting) now() string {
	if s.Typed {
		return s.Value
	}
	for _, c := range s.Choices {
		if c.On {
			return c.Value
		}
	}
	return ""
}

func (s *setting) set(value string) {
	if s.Typed {
		s.Value = value
		return
	}
	for i := range s.Choices {
		s.Choices[i].On = s.Choices[i].Value == value
	}
}

// picks builds the row of a setting that is one of some values. One that the config file has and isn't among them is added.
func picks(c config.Config, name, key, now string, called func(string) string, values ...string) setting {
	row := setting{Name: name, Value: called(now)}
	if slices.ContainsFunc(strings.Fields(key), c.Fixed) {
		return row
	}
	if !slices.Contains(values, now) {
		values = append([]string{now}, values...)
	}
	row.Key = key
	for _, v := range values {
		row.Choices = append(row.Choices, answer{v, called(v), v == now})
	}
	return row
}

func (h *handler) newSetup(ctx context.Context) setupPage {
	c := h.source.Settings()
	p := newSetup(c)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var used []string
	for _, a := range []struct {
		name string
		on   bool
	}{{"Radarr", c.Radarr.Enabled()}, {"Sonarr", c.Sonarr.Enabled()}} {
		if a.on {
			used = append(used, a.name)
		}
	}
	p.SetUp = h.setUpNote(c, strings.Join(used, " and "), "apps.manage", c.Apps.Manage, func() supervisor.SetUpState { return h.source.SetUpState(ctx) })
	return p
}

var regionNames = map[string]string{"": "Left alone", "AU": "Australian", "CA": "Canadian", "GB": "British", "IE": "Irish", "NZ": "New Zealand", "US": "American"}

func newSetup(c config.Config) setupPage {
	named := func(names map[string]string) func(string) string {
		return func(v string) string { return or(names[v], v) }
	}
	number := func(none string, one string, many string) func(string) string {
		return func(v string) string {
			switch v {
			case "0":
				if none != "" {
					return none
				}
			case "1":
				return "1" + one
			}
			return v + many
		}
	}
	lasts := func(none string) func(string) string {
		return func(v string) string {
			d, err := time.ParseDuration(v)
			switch {
			case err != nil:
				return v
			case d == 0:
				return none
			case d%time.Hour == 0:
				return plural(int(d.Hours()), "hour")
			case d%time.Minute == 0:
				return plural(int(d.Minutes()), "minute")
			case d%time.Second == 0:
				return plural(int(d.Seconds()), "second")
			}
			return d.String()
		}
	}
	// As the choices write it: 6h rather than 6h0m0s.
	short := func(d time.Duration) string {
		text := d.String()
		if strings.HasSuffix(text, "m0s") {
			text = strings.TrimSuffix(text, "0s")
		}
		if strings.HasSuffix(text, "h0m") {
			text = strings.TrimSuffix(text, "0m")
		}
		return text
	}
	onOff := named(map[string]string{"true": "On", "false": "Off"})
	typed := func(name, key, now, none, hint string) setting {
		if c.Fixed(key) {
			return setting{Name: name, Value: sentence(or(now, none))}
		}
		return setting{Name: name, Key: key, Value: now, Typed: true, Hint: hint}
	}

	every := "Every title"
	if n := len(c.Watchlist.Only); n > 0 {
		every = plural(n, "title")
	}
	ahead, ready := "download.ahead", strconv.Itoa(c.Download.Ahead)
	counts := []string{"1", "2", "3", "5", "10"}
	if c.Watchlist.Mode == config.Stream {
		ahead, ready, counts = "stream.ahead", strconv.Itoa(c.Stream.Ahead), append(counts, "0")
	}
	better := "off"
	if c.BetterCopies {
		better = strconv.Itoa(c.BetterCopiesGain)
	}
	places := func(of func(config.Arr) string, none string) string {
		var out []string
		for _, a := range []config.Arr{c.Radarr, c.Sonarr} {
			if name := or(of(a), none); a.Enabled() && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
		return strings.Join(out, ", ")
	}

	releases, programs := "", ""
	if c.Apps.NewReleases != nil {
		releases = short(*c.Apps.NewReleases)
	}
	if c.Apps.BlockPrograms != nil {
		programs = strconv.FormatBool(*c.Apps.BlockPrograms)
	}
	whole := func(n *int) string {
		if n == nil {
			return ""
		}
		return strconv.Itoa(*n)
	}
	burnedIn := ""
	if c.Apps.BurnedInSubtitles != nil {
		burnedIn = strconv.FormatBool(*c.Apps.BurnedInSubtitles)
	}
	allowed := named(map[string]string{"": "Left alone", "true": "Allowed", "false": "Blocked"})
	leftAlone := func(says func(string) string) func(string) string {
		return func(v string) string {
			if v == "" {
				return "Left alone"
			}
			return says(v)
		}
	}
	each := func(v string) string {
		said := lasts("Never")(v)
		switch {
		case v == "":
			return "Left alone"
		case said == "Never":
			return said
		}
		return "Every " + strings.TrimSuffix(strings.TrimPrefix(said, "1 "), ".")
	}

	p := setupPage{Cards: []setupCard{
		{"Watching", "tv", []setting{
			picks(c, "Acts on", "dry_run", strconv.FormatBool(c.DryRun), named(map[string]string{"true": "Dry run", "false": every}), "false", "true"),
			picks(c, "Watchlist titles", "watchlist.mode", string(c.Watchlist.Mode), named(map[string]string{"stream": "Streamed", "download": "Downloaded"}), "stream", "download"),
			picks(c, "Episodes ready", ahead, ready, number("All of them", " ahead", " ahead"), counts...),
			picks(c, "Listed downloads", "watchlist.follow", string(c.Watchlist.Follow), named(map[string]string{"on": "Followed", "preview": "Previewed", "off": "Left alone"}), "on", "preview", "off"),
		}},
		{"Choosing copies", "circle-check", []setting{
			typed("Listen in", "languages.audio", strings.Join(c.Languages.Audio, ", "), "Anything", "Original, English"),
			typed("Subtitles", "languages.subtitles", strings.Join(c.Languages.Subtitles, ", "), "Anything", "English"),
			picks(c, "Fewest people sharing", "releases.min_seeders", strconv.Itoa(c.Releases.MinSeeders), number("", "", ""), "1", "5", "10", "20", "50"),
			picks(c, "Swap when stuck for", "releases.stalled_after", short(c.Releases.StalledAfter), lasts("Never"), "1h", "3h", "6h", "12h", "24h", "0s"),
		}},
		{"Searching", "search", []setting{
			picks(c, "Checks every", "interval", short(c.Interval), lasts(""), "5m", "10m", "15m", "30m", "1h"),
			picks(c, "Between searches", "releases.search_gap", short(c.Releases.SearchGap), lasts("No wait"), "0s", "10s", "30s", "1m"),
			picks(c, "Search again after", "releases.retry_after", short(c.Releases.RetryAfter), lasts(""), "1h", "3h", "6h", "12h", "24h"),
			picks(c, "For a new episode", "releases.retry_new", short(c.Releases.RetryNew), lasts(""), "15m", "30m", "1h", "2h"),
			picks(c, "After a film is out", "apps.film_delay_days", whole(c.Apps.FilmDelayDays), leftAlone(number("No wait", " day", " days")), "", "0", "7", "14", "30"),
		}},
		{"Downloads", "download", []setting{
			picks(c, "Read new releases", "apps.new_releases", releases, each, "", "15m", "30m", "1h", "2h", "0s"),
			picks(c, "Programs inside", "apps.block_programs", programs, named(map[string]string{"": "Left alone", "true": "Blocked", "false": "Allowed"}), "", "true", "false"),
			picks(c, "Burned-in subtitles", "apps.burned_in_subtitles", burnedIn, allowed, "", "false", "true"),
			{Name: "Saved in", Value: or(c.Torrent.SaveFolder, "Not set")},
			{Name: "Streamed from", Value: or(c.Torrent.StreamFolder, "Not set")},
		}},
		{"Suggestions", "sparkles", []setting{
			picks(c, "For You", "for_you.enabled", strconv.FormatBool(c.ForYou.Enabled), onOff, "true", "false"),
			picks(c, "Liked after", "for_you.liked_after", strconv.Itoa(c.ForYou.LikedAfter), number("", " episode", " episodes"), "3", "6", "10", "20"),
			picks(c, "Dropped after", "for_you.dropped_after_days", strconv.Itoa(c.ForYou.DroppedAfterDays), number("Never", " day", " days"), "30", "60", "90", "180", "0"),
			picks(c, "Better copies", betterKeys, better, func(v string) string {
				if v == "off" {
					return "Off"
				}
				return "From " + v + " points"
			}, "off", "25", "50", "100", "200"),
		}},
		{"Plex", "play", []setting{
			picks(c, "Language", "plex.language", c.Plex.Language, named(plexLanguages), "", "en-AU", "en-GB", "en-US", "fr-FR", "de-DE", "it-IT", "es-ES", "es-MX", "pt-BR", "nl-NL", "ja-JP"),
			picks(c, "Sets Plex up", "plex.set_up", strconv.FormatBool(c.Plex.SetUp), onOff, "true", "false"),
			picks(c, "Plex's own channels", "plex.hide_channels", strconv.FormatBool(c.Plex.HideChannels), named(map[string]string{"true": "Hidden", "false": "Shown"}), "true", "false"),
			picks(c, "Ratings", "plex.ratings", string(c.Plex.Ratings), named(map[string]string{"": "Left alone", "tmdb": "TMDB", "imdb": "IMDb", "rotten_tomatoes": "Rotten Tomatoes"}), "", "tmdb", "imdb", "rotten_tomatoes"),
		}},
		{"Radarr and Sonarr", "sliders", []setting{
			{Name: "Usual profile", Value: places(func(a config.Arr) string { return a.QualityProfile }, "The first")},
			{Name: "Kept titles", Value: places(func(a config.Arr) string { return a.KeepProfile }, "The same")},
			{Name: "Tag for streams", Value: c.Watchlist.Tag},
			picks(c, "Dates and ratings", "apps.region", c.Apps.Region, named(regionNames), append([]string{""}, config.Regions...)...),
			picks(c, "Largest download", "apps.max_size_gb", whole(c.Apps.MaxSizeGB), leftAlone(number("No limit", " GB", " GB")), "", "20", "50", "100", "200", "0"),
		}},
		{"Names", "pencil", []setting{
			picks(c, "Films", filmKeys, or(c.Apps.Names.Film, c.Apps.Names.FilmFolder), exampleName, "", "{Movie Title} ({Release Year})", "{Movie Title} ({Release Year}) {Quality Full}"),
			picks(c, "Show folders", "apps.names.show_folder", c.Apps.Names.ShowFolder, exampleName, "", "{Series Title}", "{Series TitleYear}"),
			picks(c, "Season folders", "apps.names.season_folder", c.Apps.Names.SeasonFolder, exampleName, "", "Season {season:00}", "Season {season}"),
			picks(c, "Specials folder", "apps.names.specials_folder", c.Apps.Names.SpecialsFolder, exampleName, "", "Specials", "Season 00"),
			picks(c, "Episodes", "apps.names.episode", c.Apps.Names.Episode, exampleName, "", "S{season:00}E{episode:00}", "{Series Title} - S{season:00}E{episode:00} - {Episode Title}"),
		}},
	}}
	p.Locked = true
	for _, card := range p.Cards {
		for _, row := range card.Rows {
			if row.Key != "" {
				p.Locked = false
			} else {
				p.Some = true
			}
		}
	}
	for _, group := range []struct {
		list    []config.Library
		streams bool
	}{{c.Libraries.Temporary, c.Watchlist.Mode == config.Stream}, {c.Libraries.Permanent, false}} {
		// The one for everything comes before those for some, which are looked at first and so are first in the file.
		list := slices.Clone(group.list)
		slices.SortStableFunc(list, func(a, b config.Library) int {
			return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(len(a.Match.Genre), len(b.Match.Genre)))
		})
		for _, lib := range list {
			holds := "Films"
			if lib.Type == config.Shows {
				holds = "Shows"
			}
			if len(lib.Match.Genre) > 0 {
				holds = sentence(strings.Join(lib.Match.Genre, ", "))
			}
			if group.streams {
				holds = "Streamed " + strings.ToLower(holds)
			}
			p.Libraries = append(p.Libraries, fact{lib.Name, holds})
		}
	}
	return p
}

var plexLanguages = map[string]string{
	"": "Left alone", "en-AU": "English (Australia)", "en-GB": "English (UK)", "en-US": "English (US)", "fr-FR": "French", "de-DE": "German",
	"it-IT": "Italian", "es-ES": "Spanish (Spain)", "es-MX": "Spanish (Mexico)", "pt-BR": "Portuguese (Brazil)", "nl-NL": "Dutch", "ja-JP": "Japanese",
}
