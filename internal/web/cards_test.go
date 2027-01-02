package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// A title has the same icons on the overview as it has in Titles.
func TestCardsAreTheSame(t *testing.T) {
	film := supervisor.TitleStatus{Kind: "movie", ID: 2, Title: "Far Shore", State: supervisor.Ready, Listing: supervisor.OnList}
	film.About.TMDB = 77
	blank := supervisor.TitleStatus{Kind: "movie", ID: 3, Title: "Low Tide", State: supervisor.Ready, Listing: supervisor.OffList, Blank: supervisor.NoPicture}
	f := &fakeSource{
		status: supervisor.Status{Streams: true, Titles: []supervisor.TitleStatus{film, blank}},
		seen:   map[int]time.Time{77: time.Now().Add(-time.Hour)},
	}
	for path, from := range map[string]string{"/": "overview", "/titles?view=library": "titles"} {
		_, body, _ := send(t, f, get(path))
		wants(t, path, body,
			`<span class="corner home" title="Streamed"`, `<span class="corner stage ok on" title="Watched"`, `<span class="corner warn" title="Might not play"`,
			`name="from" value="`+from+`"`, `aria-pressed="true" aria-label="Watchlist: Far Shore"`, `aria-pressed="false" aria-label="Watchlist: Low Tide"`)
	}
	res, _, _ := send(t, f, form("/watchlist/on", url.Values{"kind": {"movie"}, "id": {"3"}, "from": {"overview"}}))
	if to := res.Header().Get("Location"); res.Code != http.StatusSeeOther || !strings.HasPrefix(to, "/?done=") {
		t.Errorf("a card on the overview leads to %d %q", res.Code, to)
	}
}
