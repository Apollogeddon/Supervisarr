// Package config reads supervisarr's settings from a YAML file, and its secrets from the environment.
package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/goccy/go-yaml"
)

// Mode is how a download client makes a title watchable.
type Mode string

const (
	// Download is a client such as qBittorrent: a file takes its full size and plays once complete.
	Download Mode = "download"
	// Stream is a client such as distribyted: a file plays at once and takes only what is read.
	Stream Mode = "stream"
)

// Config is every setting.
type Config struct {
	Interval  time.Duration `yaml:"interval"`
	DryRun    bool          `yaml:"dry_run"`
	DataDir   string        `yaml:"data_dir"`
	Listen    string        `yaml:"listen"`
	Plex      Plex          `yaml:"plex"`
	Radarr    Arr           `yaml:"radarr"`
	Sonarr    Arr           `yaml:"sonarr"`
	Libraries Libraries     `yaml:"libraries"`
	Watchlist Watchlist     `yaml:"watchlist"`
	Releases  Releases      `yaml:"releases"`
	Download  DownloadRules `yaml:"download"`
}

// Plex is the account whose watchlist is followed, and its server.
type Plex struct {
	Token string `yaml:"token"`
	// URL is only needed to look up Libraries.
	URL string `yaml:"url"`
}

// Libraries names the Plex libraries that hold each kind of title. Each one's folder must be a
// root folder in Radarr or Sonarr.
type Libraries struct {
	// Temporary is where titles from the watchlist go.
	Temporary Library `yaml:"temporary"`
	// Permanent is where titles that are kept go.
	Permanent Library `yaml:"permanent"`
}

// Library is a set of Plex libraries by what they hold. Anime without its own goes with shows.
type Library struct {
	Movies string `yaml:"movies"`
	Shows  string `yaml:"shows"`
	Anime  string `yaml:"anime"`
}

// Names returns every library that is set.
func (l Libraries) Names() []string {
	all := []string{l.Temporary.Movies, l.Temporary.Shows, l.Permanent.Movies, l.Permanent.Shows, l.Permanent.Anime}
	return slices.DeleteFunc(all, func(name string) bool { return name == "" })
}

// Arr is a Radarr or Sonarr server. One without a URL is left out.
type Arr struct {
	URL    string `yaml:"url"`
	APIKey string `yaml:"api_key"`
	// QualityProfile and RootFolder default to the server's first.
	QualityProfile string `yaml:"quality_profile"`
	RootFolder     string `yaml:"root_folder"`
}

// Enabled reports whether the server is in use.
func (a Arr) Enabled() bool { return a.URL != "" }

// Watchlist is how titles from the watchlist are fetched.
type Watchlist struct {
	Mode Mode `yaml:"mode"`
	// Tag marks the titles supervisarr manages, and picks their download client in Radarr and Sonarr.
	Tag string `yaml:"tag"`
}

// Releases is how one release is chosen over another.
type Releases struct {
	MinSeeders int `yaml:"min_seeders"`
}

// DownloadRules apply in download mode only, where every episode costs disk space.
type DownloadRules struct {
	Ahead          int     `yaml:"ahead"`
	MinFreeSpaceGB float64 `yaml:"min_free_space_gb"`
}

// Default is the configuration before a file is read. It starts in dry-run mode, so a new install
// shows what it would do before it does anything.
func Default() Config {
	return Config{
		Interval:  5 * time.Minute,
		DryRun:    true,
		DataDir:   "/data",
		Listen:    ":8787",
		Watchlist: Watchlist{Mode: Download, Tag: "supervisarr"},
		Releases:  Releases{MinSeeders: 10},
		Download:  DownloadRules{Ahead: 3, MinFreeSpaceGB: 50},
	}
}

// Load reads the file at path, then the environment, which wins.
func Load(path string) (Config, error) {
	c := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return c, fmt.Errorf("read config: %w", err)
	}
	if err := yaml.UnmarshalWithOptions(b, &c, yaml.Strict()); err != nil {
		return c, fmt.Errorf("parse %s: %w", path, err)
	}
	for name, field := range map[string]*string{
		"SUPERVISARR_PLEX_TOKEN":     &c.Plex.Token,
		"SUPERVISARR_RADARR_API_KEY": &c.Radarr.APIKey,
		"SUPERVISARR_SONARR_API_KEY": &c.Sonarr.APIKey,
	} {
		if v := os.Getenv(name); v != "" {
			*field = v
		}
	}
	if v := os.Getenv("SUPERVISARR_DRY_RUN"); v != "" {
		if c.DryRun, err = strconv.ParseBool(v); err != nil {
			return c, fmt.Errorf("SUPERVISARR_DRY_RUN: %q is not true or false", v)
		}
	}
	return c, c.validate()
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
	names := c.Libraries.Names()
	check(len(names) == 0 || c.Plex.URL != "", "plex.url is required to look up libraries")
	check(c.Libraries.Temporary.Anime == "", "libraries.temporary.anime is not supported: anime goes with libraries.temporary.shows")
	check(c.Libraries.Temporary.Movies == "" || c.Radarr.RootFolder == "", "set libraries.temporary.movies or radarr.root_folder, not both")
	check(c.Libraries.Temporary.Shows == "" || c.Sonarr.RootFolder == "", "set libraries.temporary.shows or sonarr.root_folder, not both")
	slices.Sort(names)
	check(len(slices.Compact(slices.Clone(names))) == len(names), "libraries names the same library twice")
	check(c.Watchlist.Mode == Download || c.Watchlist.Mode == Stream,
		"watchlist.mode is %q, not download or stream", c.Watchlist.Mode)
	check(c.Watchlist.Tag != "", "watchlist.tag is required")
	check(c.Interval >= time.Minute, "interval is %s, under the minimum of 1m", c.Interval)
	check(c.Releases.MinSeeders >= 0, "releases.min_seeders is negative")
	check(c.Download.Ahead >= 1, "download.ahead is %d, under the minimum of 1", c.Download.Ahead)
	check(c.Download.MinFreeSpaceGB >= 0, "download.min_free_space_gb is negative")
	return errors.Join(errs...)
}
