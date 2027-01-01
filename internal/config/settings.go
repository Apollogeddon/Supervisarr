package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

// Setup is who may change settings on the web page.
type Setup string

const (
	// SetupChange lets the page change what the config file doesn't set.
	SetupChange Setup = "change"
	// SetupView has the page show every setting and change none, so that all of them come from the config file.
	SetupView Setup = "view"
)

// savedName is the file in the data folder with what was set on the page, in the form of the config file.
const savedName = "settings.yaml"

// The forms a setting that the page can change may have.
const (
	aText = iota
	aNumber
	aSwitch
	aList
	// The last three can be empty, which leaves the apps' own.
	aTime
	aChoice
	aCount
)

// changeable is what the page can change. Addresses, keys and folders aren't in it: a mistake there would lock the user
// out, or put files in the wrong place.
var changeable = map[string]int{
	"dry_run": aSwitch, "interval": aText,
	"watchlist.mode": aText, "watchlist.follow": aText, "stream.ahead": aNumber, "download.ahead": aNumber,
	"languages.audio": aList, "languages.subtitles": aList,
	"releases.min_seeders": aNumber, "releases.stalled_after": aText, "releases.search_gap": aText, "releases.retry_after": aText, "releases.retry_new": aText,
	"for_you.enabled": aSwitch, "for_you.liked_after": aNumber, "for_you.dropped_after_days": aNumber,
	"better_copies": aSwitch, "better_copies_gain": aNumber,
	"plex.language": aText, "plex.set_up": aSwitch, "plex.hide_channels": aSwitch, "plex.ratings": aText,
	"apps.manage": aText, "apps.new_releases": aTime, "apps.block_programs": aChoice, "apps.max_size_gb": aCount, "apps.film_delay_days": aCount, "apps.burned_in_subtitles": aChoice, "apps.region": aText,
	"apps.names.film": aText, "apps.names.film_folder": aText, "apps.names.episode": aText, "apps.names.show_folder": aText, "apps.names.season_folder": aText, "apps.names.specials_folder": aText,
	"prowlarr.manage": aText, "prowlarr.indexers": aList,
}

// ErrFixed is for a setting that only the config file can change.
var ErrFixed = errors.New("this is set in the config file")

// origin is what a configuration was read from.
type origin struct {
	file  []byte
	saved map[string]any
	fixed map[string]bool
}

// Fixed reports whether the page can't change a setting, such as "watchlist.mode".
func (c Config) Fixed(key string) bool {
	_, ok := changeable[key]
	return !ok || c.Web.Setup == SetupView || c.from.fixed[key]
}

// keysOf lists the settings in a file, such as "watchlist.mode".
func keysOf(prefix string, in map[string]any, into map[string]bool) {
	for key, value := range in {
		if inner, ok := value.(map[string]any); ok {
			keysOf(prefix+key+".", inner, into)
			continue
		}
		into[prefix+key] = true
	}
}

// Change returns the configuration with some settings changed, by key, and saves them in the data folder for the next
// start. Nothing is saved when one of them can't be.
func (c Config) Change(changes map[string]string) (Config, error) {
	saved := copyOf(c.from.saved)
	for key, value := range changes {
		if c.Fixed(key) {
			return c, fmt.Errorf("%s: %w", key, ErrFixed)
		}
		form, err := formed(key, value)
		if err != nil {
			return c, err
		}
		put(saved, key, form)
	}
	return c.adopt(saved)
}

// put sets a setting by its key, such as "apps.names.film".
func put(in map[string]any, key string, value any) {
	for {
		group, rest, nested := strings.Cut(key, ".")
		if !nested {
			in[key] = value
			return
		}
		inner, ok := in[group].(map[string]any)
		if !ok {
			inner = map[string]any{}
			in[group] = inner
		}
		in, key = inner, rest
	}
}

// adopt returns the configuration with what was saved on the page, and saves it.
func (c Config) adopt(saved map[string]any) (Config, error) {
	next, err := build(c.from.file, saved)
	if err == nil {
		err = next.validate()
	}
	if err != nil {
		return c, err
	}
	return next, save(next.DataDir, saved)
}

func formed(key, value string) (any, error) {
	value = strings.TrimSpace(value)
	form := changeable[key]
	if value == "" && (form == aTime || form == aChoice || form == aCount) {
		return nil, nil //nolint:nilnil // nothing is a setting too
	}
	switch form {
	case aNumber, aCount:
		n, err := strconv.Atoi(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a whole number", key, value)
		}
		return n, nil
	case aSwitch, aChoice:
		on, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not true or false", key, value)
		}
		return on, nil
	case aList:
		out := []string{}
		for one := range strings.SplitSeq(value, ",") {
			if one = strings.TrimSpace(one); one != "" {
				out = append(out, one)
			}
		}
		return out, nil
	}
	return value, nil
}

func copyOf(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		if inner, ok := value.(map[string]any); ok {
			value = copyOf(inner)
		}
		out[key] = value
	}
	return out
}

func save(dir string, saved map[string]any) error {
	text, err := yaml.Marshal(saved)
	if err != nil {
		return err
	}
	text = append([]byte("# What was set on the Setup page. The config file wins over it.\n"), text...)
	// Whole or not at all, as half a file would lose the rest.
	part := filepath.Join(dir, savedName+".part")
	if err := os.WriteFile(part, text, 0o600); err != nil {
		return fmt.Errorf("save the settings: %w", err)
	}
	if err := os.Rename(part, filepath.Join(dir, savedName)); err != nil {
		return fmt.Errorf("save the settings: %w", err)
	}
	return nil
}

// readSaved returns what was set on the page, which is nothing at first.
func readSaved(dir string) (map[string]any, error) {
	text, err := os.ReadFile(filepath.Join(dir, savedName)) //nolint:gosec // the user's own data folder
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out map[string]any
	return out, yaml.Unmarshal(text, &out)
}

// build reads the config file over what was set on the page, and both over the defaults.
func build(file []byte, saved map[string]any) (Config, error) {
	var page []byte
	if len(saved) > 0 {
		text, err := yaml.Marshal(saved)
		if err != nil {
			return Config{}, err
		}
		page = text
	}
	onto := func(c *Config) error {
		if len(page) > 0 {
			if err := yaml.UnmarshalWithOptions(page, c, yaml.Strict()); err != nil {
				return fmt.Errorf("%s: %w", savedName, err)
			}
		}
		return yaml.UnmarshalWithOptions(file, c, yaml.Strict())
	}
	c := Default()
	if err := onto(&c); err != nil {
		return c, err
	}
	if c.Plex.SetUp {
		// Read again over what that turns on, so that what the files say of each still wins.
		c = Default()
		c.Plex.TurnOffAnalysis, c.Plex.TurnOffAutoTrash, c.Plex.AllowDeleting, c.Plex.Discover = true, true, true, true
		if err := onto(&c); err != nil {
			return c, err
		}
	}
	c.from = origin{file: bytes.Clone(file), saved: saved, fixed: map[string]bool{}}
	var keys map[string]any
	if err := yaml.Unmarshal(file, &keys); err != nil {
		return c, err
	}
	// It can be just true or false.
	if on, ok := keys["for_you"].(bool); ok {
		keys["for_you"] = map[string]any{"enabled": on}
	}
	keysOf("", keys, c.from.fixed)
	return c, c.environment()
}
