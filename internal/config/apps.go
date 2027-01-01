package config

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Apps is how supervisarr sets Radarr and Sonarr up. What is nil or empty is left as it is in them.
type Apps struct {
	// Manage is whether it does. It also adds the folders of the libraries, the torrent client and Plex to them.
	Manage Manage `yaml:"manage"`
	// NewReleases is how often they read what is new on the indexers, or 0 for never.
	NewReleases *time.Duration `yaml:"new_releases"`
	// BlockPrograms has a download with a program in it fail.
	BlockPrograms *bool `yaml:"block_programs"`
	// MaxSizeGB is the largest release that they take, or 0 for any.
	MaxSizeGB *int `yaml:"max_size_gb"`
	// FilmDelayDays is how long after a film is out Radarr starts to look for it.
	FilmDelayDays *int `yaml:"film_delay_days"`
	// BurnedInSubtitles has Radarr take films with subtitles that are part of the picture.
	BurnedInSubtitles *bool `yaml:"burned_in_subtitles"`
	// Region is the country whose dates and age ratings they show.
	Region string `yaml:"region"`
	Names  Names  `yaml:"names"`
}

// Names is how Radarr and Sonarr call new files and folders. Those that are there keep theirs.
type Names struct {
	Film         string `yaml:"film"`
	FilmFolder   string `yaml:"film_folder"`
	Episode      string `yaml:"episode"`
	ShowFolder   string `yaml:"show_folder"`
	SeasonFolder string `yaml:"season_folder"`
	// SpecialsFolder is the folder of season 0.
	SpecialsFolder string `yaml:"specials_folder"`
}

// Regions are those that there are dates and age ratings for.
var Regions = []string{"AU", "CA", "GB", "IE", "NZ", "US"}

// Prowlarr keeps the indexers, and adds them to Radarr and Sonarr. It's optional.
type Prowlarr struct {
	URL    string `yaml:"url"`
	APIKey string `yaml:"api_key"`
	// Manage is whether supervisarr links it to Radarr and Sonarr, and looks after Indexers.
	Manage Manage `yaml:"manage"`
	// Solver is what gets it past a site's check for robots, at the address that Prowlarr sees.
	Solver string `yaml:"solver"`
	// SolverTimeout is how long that may take.
	SolverTimeout *time.Duration `yaml:"solver_timeout"`
	// Indexers is all that supervisarr looks after. One that is taken out is turned off.
	Indexers []Indexer `yaml:"indexers"`
}

// Enabled reports whether there is one.
func (p Prowlarr) Enabled() bool { return p.URL != "" }

// Indexer is a site that is searched.
type Indexer struct {
	Name string `yaml:"name"`
	// Definition is the site, as Prowlarr calls it in its list. It defaults to the name.
	Definition string `yaml:"definition,omitempty"`
	// Address is which of the site's addresses to use, or "" to leave it.
	Address  string         `yaml:"address,omitempty"`
	For      SearchFor      `yaml:"for,omitempty"`
	Searches Searches       `yaml:"searches,omitempty"`
	Solver   bool           `yaml:"solver,omitempty"`
	Priority int            `yaml:"priority,omitempty"`
	Off      bool           `yaml:"off,omitempty"`
	Settings map[string]any `yaml:"settings,omitempty"`
}

// Site is the definition.
func (i Indexer) Site() string {
	if i.Definition == "" {
		return i.Name
	}
	return i.Definition
}

// SearchFor is which titles an indexer is searched for.
type SearchFor string

// The titles that an indexer can be for. Everything is the same as "".
const (
	ForEverything SearchFor = "everything"
	ForAnime      SearchFor = "anime"
	ForNotAnime   SearchFor = "not_anime"
)

// Searches is when an indexer is searched.
type Searches string

// When an indexer can be searched. AllSearches is the same as "".
const (
	AllSearches Searches = "all"
	// SeasonPacks leaves it out of what Radarr and Sonarr look for by themselves.
	SeasonPacks Searches = "packs"
)

func isManaged(m Manage) bool {
	return slices.Contains([]Manage{"", ManageOff, ManagePreview, ManageOn}, m)
}

func (c Config) checkApps(check func(ok bool, format string, args ...any)) {
	a := c.Apps
	check(isManaged(a.Manage), "apps.manage is %q, not off, preview or on", a.Manage)
	check(a.NewReleases == nil || *a.NewReleases == 0 || *a.NewReleases >= 10*time.Minute && *a.NewReleases <= 2*time.Hour && *a.NewReleases%time.Minute == 0,
		"apps.new_releases is outside 10m to 2h; 0 turns it off")
	check(a.MaxSizeGB == nil || *a.MaxSizeGB >= 0 && *a.MaxSizeGB <= 1000, "apps.max_size_gb is outside 0 to 1000; 0 is no limit")
	check(a.FilmDelayDays == nil || *a.FilmDelayDays >= 0 && *a.FilmDelayDays <= 365, "apps.film_delay_days is outside 0 to 365")
	check(a.Region == "" || slices.Contains(Regions, a.Region), "apps.region is %q, not one of %s", a.Region, strings.Join(Regions, ", "))
	for _, n := range []struct {
		key, value string
		has        []string
	}{
		{"film", a.Names.Film, []string{"movie"}},
		{"film_folder", a.Names.FilmFolder, []string{"movie"}},
		{"episode", a.Names.Episode, []string{"season", "episode"}},
		{"show_folder", a.Names.ShowFolder, []string{"series"}},
		{"season_folder", a.Names.SeasonFolder, []string{"season"}},
	} {
		for _, part := range n.has {
			check(n.value == "" || strings.Contains(strings.ToLower(n.value), "{"+part), "apps.names.%s has no {%s in it, so files would share a name", n.key, part)
		}
	}

	p := c.Prowlarr
	check(isManaged(p.Manage), "prowlarr.manage is %q, not off, preview or on", p.Manage)
	check(p.URL != "" || p.Manage == "" || p.Manage == ManageOff, "prowlarr.url is required for prowlarr.manage")
	check(p.URL == "" || isServer(p.URL), "prowlarr.url is not an address such as http://prowlarr:9696")
	check(p.URL == "" || p.APIKey != "", "prowlarr.api_key is required")
	check(p.Solver == "" || isServer(p.Solver), "prowlarr.solver is not an address such as http://flaresolverr:8191")
	check(p.SolverTimeout == nil || p.Solver != "", "prowlarr.solver_timeout needs prowlarr.solver")
	check(p.SolverTimeout == nil || *p.SolverTimeout >= time.Second && *p.SolverTimeout <= 3*time.Minute && *p.SolverTimeout%time.Second == 0,
		"prowlarr.solver_timeout is outside 1s to 3m")
	names := map[string]bool{}
	for _, i := range p.Indexers {
		name := strings.ToLower(strings.TrimSpace(i.Name))
		check(name != "", "prowlarr.indexers has one without a name")
		check(!names[name], "prowlarr.indexers has %q twice", i.Name)
		names[name] = true
		check(slices.Contains([]SearchFor{"", ForEverything, ForAnime, ForNotAnime}, i.For), "prowlarr.indexers: %s is for %q, not everything, anime or not_anime", i.Name, i.For)
		check(slices.Contains([]Searches{"", AllSearches, SeasonPacks}, i.Searches), "prowlarr.indexers: %s has searches %q, not all or packs", i.Name, i.Searches)
		check(i.Priority == 0 || i.Priority >= 1 && i.Priority <= 50, "prowlarr.indexers: the priority of %s is %d, outside 1 to 50", i.Name, i.Priority)
		check(i.Address == "" || isServer(i.Address), "prowlarr.indexers: the address of %s is not one such as https://example.com", i.Name)
		check(!i.Solver || p.Solver != "", "prowlarr.indexers: %s needs prowlarr.solver", i.Name)
	}
}

// ChangeIndexers returns the configuration with other indexers, and saves them in the data folder. change gets those that
// there are. What they change in Prowlarr is shown first, unless supervisarr sets that up already.
func (c Config) ChangeIndexers(change func([]Indexer) []Indexer) (Config, error) {
	if c.Fixed("prowlarr.indexers") {
		return c, fmt.Errorf("prowlarr.indexers: %w", ErrFixed)
	}
	saved := copyOf(c.from.saved)
	put(saved, "prowlarr.indexers", change(slices.Clone(c.Prowlarr.Indexers)))
	if !c.Fixed("prowlarr.manage") && c.Prowlarr.Manage != ManageOn {
		put(saved, "prowlarr.manage", string(ManagePreview))
	}
	return c.adopt(saved)
}
