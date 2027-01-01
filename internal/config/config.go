// Package config reads supervisarr's settings from a YAML file, and its secrets from the environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Mode is how a download client makes a title watchable.
type Mode string

const (
	// Download is a client such as qBittorrent: a file takes its full size and plays once complete.
	Download Mode = "download"
	// Stream is a client that streams torrents: a file plays at once and takes only what is read.
	Stream Mode = "stream"
)

// Config is every setting.
type Config struct {
	Interval  time.Duration `yaml:"interval"`
	DryRun    bool          `yaml:"dry_run"`
	DataDir   string        `yaml:"data_dir"`
	Listen    string        `yaml:"listen"`
	Web       Web           `yaml:"web"`
	Plex      Plex          `yaml:"plex"`
	Radarr    Arr           `yaml:"radarr"`
	Sonarr    Arr           `yaml:"sonarr"`
	Libraries Libraries     `yaml:"libraries"`
	// Torrent is the one that Radarr and Sonarr send managed titles to. It's optional.
	Torrent Torrent `yaml:"torrent"`
	// ForYou turns on the page of suggestions.
	ForYou ForYou `yaml:"for_you"`
	// BetterCopies turns on the page of kept titles that there is a better copy of. It only searches.
	BetterCopies bool `yaml:"better_copies"`
	// BetterCopiesGain is the fewest points that a copy has to add to be on it, and twice that when a download takes
	// twice the space.
	BetterCopiesGain int       `yaml:"better_copies_gain"`
	Languages        Languages `yaml:"languages"`
	Watchlist        Watchlist `yaml:"watchlist"`
	// HomeAssistant does nothing any more. It's still read so that a config file from before doesn't stop the app.
	HomeAssistant any           `yaml:"home_assistant"`
	Releases      Releases      `yaml:"releases"`
	Download      DownloadRules `yaml:"download"`
	Stream        StreamRules   `yaml:"stream"`
	Quality       Quality       `yaml:"quality"`
	Apps          Apps          `yaml:"apps"`
	Prowlarr      Prowlarr      `yaml:"prowlarr"`

	// Unsaved is why some of what was set on the page isn't used, if it isn't.
	Unsaved error `yaml:"-"`
	from    origin
}

// Web is the web page, which is only served when it has a password.
type Web struct {
	Password string `yaml:"password"`
	// APIKey is for the API, which is only served when it's set.
	APIKey string `yaml:"api_key"`
	// Setup is whether the page can change settings. The config file wins either way.
	Setup Setup `yaml:"setup"`
}

// These are long enough that guessing over the network is hopeless. Guesses at a password are also
// limited, but not those at a key.
const (
	minPassword = 12
	minAPIKey   = 24
)

// Plex is the account whose watchlist is followed, and its server.
type Plex struct {
	Token string `yaml:"token"`
	// URL is only needed to look up Libraries.
	URL string `yaml:"url"`
	// Language is that of the details in the libraries that are named here, or "" to leave those that are there.
	Language string `yaml:"language"`
	// TurnOffAnalysis is for the scans that read whole files and that Plex only has one setting for,
	// so it changes the libraries that are kept too.
	TurnOffAnalysis bool `yaml:"turn_off_analysis"`
	// TurnOffAutoTrash keeps titles in every library while their files can't be seen.
	TurnOffAutoTrash bool `yaml:"turn_off_auto_trash"`
	// Ratings is where the server's film libraries take their ratings from, or "" to leave it.
	Ratings Ratings `yaml:"ratings"`
	// SetUp turns on TurnOffAnalysis, TurnOffAutoTrash, AllowDeleting and Discover, each unless the file says no.
	SetUp bool `yaml:"set_up"`
	// AllowDeleting lets the user delete titles in Plex, and supervisarr the streams of those that are kept.
	AllowDeleting bool `yaml:"allow_deleting"`
	// Discover has Plex suggest and find titles that aren't in a library, to put on the watchlist from there.
	Discover bool `yaml:"discover"`
	// HideChannels hides what Plex streams itself: its free films and shows, and its live channels.
	HideChannels bool `yaml:"hide_channels"`
}

// Ratings is whose ratings Plex shows and sorts by.
type Ratings string

// The ratings that Plex can use.
const (
	RottenTomatoes Ratings = "rotten_tomatoes"
	IMDB           Ratings = "imdb"
	TMDB           Ratings = "tmdb"
)

// Arr is a Radarr or Sonarr server. One without a URL is left out.
type Arr struct {
	URL    string `yaml:"url"`
	APIKey string `yaml:"api_key"`
	// QualityProfile and RootFolder default to the server's first.
	QualityProfile string `yaml:"quality_profile"`
	RootFolder     string `yaml:"root_folder"`
	// KeepProfile is the quality profile that titles you keep change to, or "" to leave it.
	KeepProfile string `yaml:"keep_profile"`
}

// Torrent is qBittorrent, or another with its API, where the files of a torrent are chosen.
type Torrent struct {
	URL      string `yaml:"url"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	// SaveFolder is where the client saves the copy of a stream that is kept, or "" to download another.
	SaveFolder string `yaml:"save_folder"`
	// StreamFolder is where a torrent goes for the client to stream it, or "" for one that needs no telling.
	StreamFolder string `yaml:"stream_folder"`
	// RadarrCategory and SonarrCategory are what each of them files its downloads under, or "" to leave them.
	RadarrCategory string `yaml:"radarr_category"`
	SonarrCategory string `yaml:"sonarr_category"`
}

// Enabled reports whether the server is in use.
func (a Arr) Enabled() bool { return a.URL != "" }

// Watchlist is how titles from the watchlist are fetched.
type Watchlist struct {
	Mode Mode `yaml:"mode"`
	// Tag marks the titles supervisarr manages, and picks their download client in Radarr and Sonarr.
	Tag string `yaml:"tag"`
	// Only is the titles to act on, by name, tmdb:ID for a movie or tvdb:ID for a show. The rest are as in
	// a dry run. Without any it's every title.
	Only Values `yaml:"only"`
	// Follow is whether Radarr and Sonarr go on with a download for as long as it's on the watchlist.
	Follow Follow `yaml:"follow"`
}

// Follow is whether downloads are followed.
type Follow string

// The ways to follow downloads. A preview only says what it would do.
const (
	FollowOff     Follow = "off"
	FollowPreview Follow = "preview"
	FollowOn      Follow = "on"
)

// ForYou is the page of suggestions, and when a show counts as liked or not. It can be just true or false.
type ForYou struct {
	Enabled bool `yaml:"enabled"`
	// LikedAfter is how many episodes someone watches of a show once they like it.
	LikedAfter int `yaml:"liked_after"`
	// DroppedAfterDays is how long a show may be left after its first few episodes before it counts as dropped, or 0 for ever.
	DroppedAfterDays int `yaml:"dropped_after_days"`
}

// UnmarshalYAML reads either form.
func (f *ForYou) UnmarshalYAML(unmarshal func(any) error) error {
	if unmarshal(&f.Enabled) == nil {
		return nil
	}
	type plain ForYou
	return unmarshal((*plain)(f))
}

// Releases is how one release is chosen over another.
type Releases struct {
	MinSeeders int `yaml:"min_seeders"`
	// StalledAfter is how long a download may go without progress before it's swapped, or 0 for ever.
	StalledAfter time.Duration `yaml:"stalled_after"`
	// SearchGap is the least time between two searches, as some indexers block an address that asks too often.
	SearchGap time.Duration `yaml:"search_gap"`
	// RetryAfter is when a title that nothing was found for is searched for again, and RetryNew the same for an
	// episode that has just aired, while releases are still appearing.
	RetryAfter time.Duration `yaml:"retry_after"`
	RetryNew   time.Duration `yaml:"retry_new"`
}

// DownloadRules apply in download mode only, where every episode costs disk space.
type DownloadRules struct {
	Ahead          int     `yaml:"ahead"`
	MinFreeSpaceGB float64 `yaml:"min_free_space_gb"`
}

// StreamRules apply in stream mode only.
type StreamRules struct {
	// Ahead is how many episodes of a show to have ready, or 0 for all of them.
	Ahead int `yaml:"ahead"`
}

// Default is the configuration before a file is read. It starts in dry-run mode, so a new install
// shows what it would do before it does anything.
func Default() Config {
	return Config{
		Interval:         5 * time.Minute,
		DryRun:           true,
		DataDir:          "/data",
		Web:              Web{Setup: SetupChange},
		Listen:           ":8787",
		Watchlist:        Watchlist{Mode: Download, Tag: "supervisarr", Follow: FollowOff},
		BetterCopiesGain: 50,
		Releases:         Releases{MinSeeders: 10, StalledAfter: 6 * time.Hour, SearchGap: 30 * time.Second, RetryAfter: 6 * time.Hour, RetryNew: time.Hour},
		ForYou:           ForYou{LikedAfter: 6, DroppedAfterDays: 60},
		Download:         DownloadRules{Ahead: 3, MinFreeSpaceGB: 50},
		Stream:           StreamRules{Ahead: 3},
	}
}

// Load reads what was set on the page, then the file at path, then the environment. Each wins over those before it.
func Load(path string) (Config, error) {
	c, err := read(path, true)
	if err != nil {
		return c, err
	}
	return c, c.validate()
}

// Check reports what is wrong with the file at path. Secrets that aren't set are left out of it, as
// where files are checked is rarely where the secrets are.
func Check(path string) error {
	c, err := read(path, false)
	if err != nil {
		return err
	}
	for _, secret := range []*string{&c.Plex.Token, &c.Radarr.APIKey, &c.Sonarr.APIKey, &c.Prowlarr.APIKey, &c.Web.APIKey, &c.Web.Password} {
		if *secret == "" {
			*secret = strings.Repeat("x", minAPIKey)
		}
	}
	return c.validate()
}

func read(path string, page bool) (Config, error) {
	file, err := os.ReadFile(path)
	if err != nil {
		return Default(), fmt.Errorf("read config: %w", err)
	}
	c, err := build(file, nil)
	if err != nil || !page || c.Web.Setup == SetupView {
		return c, in(path, err)
	}
	saved, err := readSaved(c.DataDir)
	if err == nil && len(saved) > 0 {
		var both Config
		if both, err = build(file, saved); err == nil {
			err = both.validate()
		}
		if err == nil {
			return both, nil
		}
	}
	// The page can set the rest again, which it couldn't if supervisarr didn't start.
	if err != nil {
		c = salvage(file, c, saved)
	}
	c.Unsaved = err
	return c, nil
}

func in(path string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("parse %s: %w", path, err)
}

// environment reads what is set in the environment over the rest.
func (c *Config) environment() error {
	for name, field := range map[string]*string{
		"SUPERVISARR_API_KEY":          &c.Web.APIKey,
		"SUPERVISARR_PASSWORD":         &c.Web.Password,
		"SUPERVISARR_PLEX_TOKEN":       &c.Plex.Token,
		"SUPERVISARR_RADARR_API_KEY":   &c.Radarr.APIKey,
		"SUPERVISARR_SONARR_API_KEY":   &c.Sonarr.APIKey,
		"SUPERVISARR_PROWLARR_API_KEY": &c.Prowlarr.APIKey,
		"SUPERVISARR_TORRENT_USERNAME": &c.Torrent.Username,
		"SUPERVISARR_TORRENT_PASSWORD": &c.Torrent.Password,
	} {
		if v := os.Getenv(name); v != "" {
			*field = v
		}
	}
	if v := os.Getenv("SUPERVISARR_DRY_RUN"); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("SUPERVISARR_DRY_RUN: %q is not true or false", v)
		}
		c.DryRun, c.from.fixed["dry_run"] = on, true
	}
	return nil
}

func isServer(address string) bool {
	u, err := url.Parse(address)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.RawQuery == "" && u.Fragment == ""
}

func (c Config) validate() error {
	var errs []error
	check := func(ok bool, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}
	check(c.Plex.Token != "", "plex.token is required")
	check(c.Radarr.Enabled() || c.Sonarr.Enabled(), "radarr.url or sonarr.url is required")
	check(!c.Radarr.Enabled() || c.Radarr.APIKey != "", "radarr.api_key is required")
	check(!c.Sonarr.Enabled() || c.Sonarr.APIKey != "", "sonarr.api_key is required")
	errs = append(errs, c.Libraries.validate()...)
	check(c.Libraries.Empty() || c.Plex.URL != "", "plex.url is required to look up libraries")
	check(!hasType(c.Libraries.Temporary, Movies) || c.Radarr.RootFolder == "", "set a temporary movies library or radarr.root_folder, not both")
	check(!hasType(c.Libraries.Temporary, Shows) || c.Sonarr.RootFolder == "", "set a temporary shows library or sonarr.root_folder, not both")
	check(c.Watchlist.Mode == Download || c.Watchlist.Mode == Stream,
		"watchlist.mode is %q, not download or stream", c.Watchlist.Mode)
	check(c.Web.Password == "" || len(c.Web.Password) >= minPassword,
		"web.password is under the minimum of %d characters", minPassword)
	check(c.Web.APIKey == "" || len(c.Web.APIKey) >= minAPIKey,
		"web.api_key is under the minimum of %d characters", minAPIKey)
	check(c.Web.Setup == SetupChange || c.Web.Setup == SetupView, "web.setup is %q, not change or view", c.Web.Setup)
	check(c.Torrent.URL == "" || isServer(c.Torrent.URL), "torrent.url is not an address such as http://qbittorrent:8080")
	check(c.Torrent.URL != "" || c.Torrent == Torrent{}, "torrent needs a url")
	check(c.Torrent.SaveFolder == "" || path.IsAbs(c.Torrent.SaveFolder), "torrent.save_folder is not a full path such as /media/saved")
	check(c.Torrent.StreamFolder == "" || path.IsAbs(c.Torrent.StreamFolder), "torrent.stream_folder is not a full path such as /media/streams")
	check(c.Torrent.StreamFolder == "" || c.Torrent.SaveFolder == "" || !within(c.Torrent.StreamFolder, c.Torrent.SaveFolder) && !within(c.Torrent.SaveFolder, c.Torrent.StreamFolder),
		"torrent.stream_folder and torrent.save_folder can't be the same, or one in the other")
	check(!c.ForYou.Enabled || c.Web.Password != "", "for_you needs a password for the web page, which shows it: set SUPERVISARR_PASSWORD")
	check(!c.BetterCopies || c.Web.Password != "", "better_copies needs a password for the web page, which shows it: set SUPERVISARR_PASSWORD")
	c.Languages.check(check)
	c.checkApps(check)
	check(slices.Contains([]Ratings{"", RottenTomatoes, IMDB, TMDB}, c.Plex.Ratings), "plex.ratings must be tmdb, imdb or rotten_tomatoes")
	check(c.Plex.Ratings == "" || c.Plex.URL != "", "plex.ratings needs plex.url")
	check(!c.Plex.SetUp || c.Plex.URL != "", "plex.set_up needs plex.url")
	check(c.Plex.SetUp || !c.Plex.AllowDeleting || c.Plex.URL != "", "plex.allow_deleting needs plex.url")
	check(slices.Contains([]Follow{FollowOff, FollowPreview, FollowOn}, c.Watchlist.Follow), "watchlist.follow is %q, not off, preview or on", c.Watchlist.Follow)
	check(c.Watchlist.Tag != "", "watchlist.tag is required")
	for _, entry := range c.Watchlist.Only {
		check(strings.TrimSpace(entry) != "", "watchlist.only has an empty title")
		if prefix, id, ok := strings.Cut(strings.ToLower(strings.TrimSpace(entry)), ":"); ok && (prefix == "tmdb" || prefix == "tvdb") {
			n, err := strconv.Atoi(strings.TrimSpace(id))
			check(err == nil && n > 0, "watchlist.only: %q has no number after the colon", entry)
		}
	}
	check(c.Interval >= time.Minute, "interval is %s, under the minimum of 1m", c.Interval)
	check(c.BetterCopiesGain >= 0, "better_copies_gain is negative")
	check(c.Releases.MinSeeders >= 0, "releases.min_seeders is negative")
	check(c.Releases.StalledAfter == 0 || c.Releases.StalledAfter >= time.Hour,
		"releases.stalled_after is %s, under the minimum of 1h; 0 turns it off", c.Releases.StalledAfter)
	check(c.Releases.SearchGap >= 0 && c.Releases.SearchGap <= time.Minute, "releases.search_gap is %s, outside 0 to 1m", c.Releases.SearchGap)
	check(c.Releases.RetryAfter >= time.Hour, "releases.retry_after is %s, under the minimum of 1h", c.Releases.RetryAfter)
	check(c.Releases.RetryNew >= 15*time.Minute && c.Releases.RetryNew <= c.Releases.RetryAfter,
		"releases.retry_new is %s, outside 15m to releases.retry_after", c.Releases.RetryNew)
	check(c.ForYou.LikedAfter >= 1, "for_you.liked_after is %d, under the minimum of 1", c.ForYou.LikedAfter)
	check(c.ForYou.DroppedAfterDays >= 0, "for_you.dropped_after_days is negative; 0 never counts a show as dropped")
	check(c.Download.Ahead >= 1, "download.ahead is %d, under the minimum of 1", c.Download.Ahead)
	check(c.Stream.Ahead >= 0, "stream.ahead is negative; 0 gets the whole show")
	check(c.Download.MinFreeSpaceGB >= 0, "download.min_free_space_gb is negative")
	return errors.Join(append(errs, c.Quality.validate(c.Radarr.Enabled(), c.Sonarr.Enabled()))...)
}

// within reports whether a folder is another, or in it.
func within(folder, other string) bool {
	return strings.HasPrefix(path.Clean(folder)+"/", strings.TrimSuffix(path.Clean(other), "/")+"/")
}
