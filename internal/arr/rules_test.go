package arr

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// ruled is an app that keeps what it's sent, with its sizes in the profiles as newer ones have them.
type ruled map[string]string

func (a ruled) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v3/")
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(a[path]))
		return
	}
	var body any
	_ = json.NewDecoder(r.Body).Decode(&body)
	b, _ := json.Marshal(body)
	kind, _, _ := strings.Cut(path, "/")
	if kind == "config" {
		a["config/mediamanagement"] = string(b)
	} else {
		a[kind] = "[" + string(b) + "]"
	}
	_, _ = w.Write(b)
}

func app() ruled {
	return ruled{
		"customformat": `[{"id":1,"name":"good","includeCustomFormatWhenRenaming":true,"specifications":[{"name":"any","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"fields":[{"name":"value","value":"x"}]}]}]`,
		"qualityprofile": `[{"id":1,"name":"HD","upgradeAllowed":true,"cutoff":3,"cutoffFormatScore":0,"minFormatScore":0,"formatItems":[{"format":1,"name":"good","score":5}],"items":[
			{"allowed":false,"items":[],"quality":{"id":1,"name":"SDTV"},"minSize":0,"maxSize":null,"preferredSize":null},
			{"id":1000,"name":"WEB","allowed":true,"items":[{"allowed":true,"items":[],"quality":{"id":2,"name":"Rip"},"minSize":0,"maxSize":null},{"allowed":true,"items":[],"quality":{"id":3,"name":"DL"},"minSize":0,"maxSize":null}]},
			{"allowed":true,"items":[],"quality":{"id":4,"name":"Disc"},"minSize":0,"maxSize":null},
			{"allowed":false,"items":[],"quality":{"id":5,"name":"Remux"},"minSize":0,"maxSize":null}]}]`,
		"language":               `[{"id":1,"name":"English"}]`,
		"config/mediamanagement": `{"id":1,"downloadPropersAndRepacks":"preferAndUpgrade","autoUnmonitorPreviouslyDownloadedMovies":false,"copyUsingHardlinks":true}`,
	}
}

func parts(found []Difference) (out []string) {
	for _, d := range found {
		out = append(out, d.Part+": "+d.What)
	}
	return out
}

func TestSetsRules(t *testing.T) {
	yes, no, stop := true, false, 100
	a := app()
	c := server(t, a.ServeHTTP)
	want := Rules{
		Formats:  []Format{{Name: "Good", Score: 50, Tests: []Test{{Kind: TitleTest, Value: "x", Required: true}}}},
		Profiles: []Profile{{Name: "hd", Equal: []string{"Rip", "DL", "Disc"}}},
		Sizes:    map[string]Size{"Disc": {1, 2, 3}}, Upgrades: &no, StopAt: &stop, ScoreRepacks: &yes, StayDeleted: &yes,
	}
	found, err := c.Differences(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	// The only test of a format has to fit whether it's required or not, so that one is the same.
	if got, want := parts(found), []string{"HD: qualities", "HD: content with", "HD: replaces files by itself", "HD: good enough", "HD: Disc size", "HD: good", "Repacks: judged by score", "What you delete: stays deleted"}; !slices.Equal(got, want) {
		t.Errorf("differs in %q, not %q", got, want)
	}
	if err := c.SetRules(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	if found, err := c.Differences(t.Context(), want); err != nil || len(found) > 0 {
		t.Errorf("still differs: %+v, %v", found, err)
	}
	var profiles []object
	if err := json.Unmarshal([]byte(a["qualityprofile"]), &profiles); err != nil {
		t.Fatal(err)
	}
	// Nothing was said about what is better than all of those, so a remux that is there still isn't replaced.
	if taken, above := tiers(profiles[0]); spell(taken) != "DL = Disc = Rip" || !slices.Equal(above, []string{"Remux"}) || profiles[0]["minFormatScore"] != 0.0 {
		t.Errorf("%v %v %v", taken, above, profiles[0]["minFormatScore"])
	}
	if !strings.Contains(a["config/mediamanagement"], `"copyUsingHardlinks":true`) {
		t.Error("lost a setting that isn't a rule")
	}
}

func TestRulesTheAppCantHave(t *testing.T) {
	c := server(t, app().ServeHTTP)
	for want, r := range map[string]Rules{
		`no quality called "Tape"`:     {Profiles: []Profile{{Name: "HD", Equal: []string{"Tape"}}}},
		`no language called "Klingon"`: {Formats: []Format{{Name: "K", Tests: []Test{{Kind: LanguageTest, Value: "Klingon"}}}}},
	} {
		if err := c.SetRules(t.Context(), r); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, not %s", err, want)
		}
	}
}

func TestSameFormats(t *testing.T) {
	spec := func(kind string, not, required bool, value any) object {
		return object{"implementation": kind, "negate": not, "required": required, "fields": []any{object{"name": "value", "value": value}, object{"name": "exceptLanguage", "value": false}}}
	}
	key := func(specs ...any) []string { return sameTests(testsOf(object{"specifications": specs})) }
	a, b := spec(TitleTest, false, false, "a"), spec(TitleTest, false, false, "b")
	if !slices.Equal(key(a, b), key(b, a)) {
		t.Error("the order matters")
	}
	if slices.Equal(key(a, b), key(a, spec(TitleTest, false, true, "b"))) {
		t.Error("either of two is the same as both")
	}
	if slices.Equal(key(a), key(spec(TitleTest, true, false, "a"))) {
		t.Error("not is the same")
	}
	except := object{"implementation": LanguageTest, "fields": []any{object{"name": "value", "value": 1.0}, object{"name": "exceptLanguage", "value": true}}}
	if slices.Equal(key(except), key(spec(LanguageTest, false, false, 1.0))) {
		t.Error("every other language is the same as that one")
	}
}
