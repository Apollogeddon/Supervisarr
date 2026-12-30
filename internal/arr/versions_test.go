package arr

import (
	"slices"
	"strings"
	"testing"
)

func TestKnowsVersions(t *testing.T) {
	t.Parallel()
	for version, want := range map[string]Known{
		"Radarr 5.28.0.1": TooOld, "Radarr 6.0.4.1": Tested, "Radarr v7.1.2": Tested, "Radarr 7": Tested, "Radarr 8.0.0.1": TooNew,
		"Sonarr 3.0.10.1": TooOld, "Sonarr 4.0.20.1": Limited, "Sonarr 5.0.0.1": Tested, "Sonarr 10.0.0.1": TooNew,
		"Sonarr ": Unread, "Sonarr nightly": Unread, "Prowlarr 1.2": Unread,
	} {
		app, v, _ := strings.Cut(version, " ")
		if got := Knows(app, v); got != want {
			t.Errorf("%s: %v, want %v", version, got, want)
		}
	}
	if First("Radarr") != 6 || First("Sonarr") != 4 {
		t.Error("the first versions moved: change what the docs say you need too")
	}
}

// What is looked for has to be in what the integration tests check.
func TestSentencesAreComplete(t *testing.T) {
	t.Parallel()
	radarr, _ := Sentences("Radarr")
	sonarr, since := Sentences("Sonarr")
	all := slices.Concat(radarr, sonarr)
	for _, one := range slices.Concat(besideThePoint, besideASwap, replaces) {
		if !slices.ContainsFunc(all, func(s string) bool { return strings.HasPrefix(s, one) }) && one != "Not a " {
			t.Errorf("nothing checks that the apps still say %q", one)
		}
	}
	for one := range since {
		if !slices.Contains(sonarr, one) {
			t.Errorf("%q isn't looked for", one)
		}
	}
}

// Sonarr 4 only takes the first season of a pack of several, so that has to count.
func TestAgainstSwapTellsSonarrsApart(t *testing.T) {
	t.Parallel()
	five := Release{Rejections: []string{"Multi-season release, not grabbed automatically. Grab it from interactive search to import all seasons"}}
	if got := five.AgainstSwap(); len(got) > 0 {
		t.Errorf("Sonarr 5: %q", got)
	}
	four := Release{Rejections: []string{"Multi-season releases are not supported"}}
	if got := four.AgainstSwap(); len(got) != 1 {
		t.Errorf("Sonarr 4: %q", got)
	}
}

// The same reason is worded differently from one build of Sonarr 5 to another.
func TestAgainstKnowsBothWordings(t *testing.T) {
	t.Parallel()
	got := against([]byte(`[{"reason":"Episode 1x02 was not found in the grabbed release: Signal.Hill.S01E01"},
		{"reason":"File parsed as episode 1x02, which was not part of the grabbed release: Signal.Hill.S01E01"},
		{"reason":"Not enough free space"}]`))
	if len(got) != 1 || got[0] != "Not enough free space" {
		t.Errorf("against it: %q", got)
	}
}
