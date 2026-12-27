package supervisor

import (
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/config"
)

func TestLab(t *testing.T) {
	f := &fakeCatalogue{
		held:      []obj{film("f1", obj{"viewCount": 1, "lastViewedAt": lastSeen(3)}), film("f2", nil), film("f3", nil), film("f4", nil), film("f15", obj{"Media": nil})},
		watchlist: []string{"f5"},
		history: []obj{
			{"accountID": 1, "type": "movie", "title": "Title f1", "ratingKey": "101", "originallyAvailableAt": "2020-01-01", "viewedAt": lastSeen(3)},
			{"accountID": 1, "type": "movie", "title": "Title f9", "originallyAvailableAt": "2020-01-01", "viewedAt": lastSeen(9)},
		},
		similar: map[string][]string{"f1": {"f6", "f7", "f8", "f9"}},
		credits: map[string][]string{"f1": {"f16", "f6"}},
		shelf:   []string{"f11", "f12", "f13", "f14"},
	}
	r := &fakeArr{}
	h := f.harness(t, r, nil, func(c *config.Config) { c.DryRun = true })
	var out strings.Builder
	if err := h.Lab(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	t.Log(out.String())
	for _, want := range []string{"**Top picks for you**", "**Films for you**", "## Ready to watch", "- Title f15 (2020)", "| Title f1 | Drama | 4 | 3 | 1 |", "1 of the 8 candidates came only from there", "- Films for you: Title f16", "| Drama | 8 | 3 |", "| Title f9 | 1 | 1 | 1 |", "| Middle place |"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q", want)
		}
	}
	equal(t, "added", f.added, nil)
	equal(t, "radarr", r.writes, nil)
	h.cfg.DryRun = false
	if err := h.Lab(t.Context(), &out); err == nil {
		t.Error("runs when it isn't dry")
	}
}
