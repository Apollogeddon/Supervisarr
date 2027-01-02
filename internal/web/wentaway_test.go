package web

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"log/slog"
	"net/http/httptest"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestABrowserThatLeftIsNoFault(t *testing.T) {
	t.Parallel()
	for _, left := range []bool{true, false} {
		var out bytes.Buffer
		h := &handler{log: slog.New(slog.NewTextHandler(&out, nil))}
		f := &fakeSource{}
		h.pages = template.Must(pages.Clone()).Funcs(template.FuncMap{"forYou": f.ForYouOn, "betterCopies": f.BetterCopiesOn, "quality": f.QualityOn})
		ctx, cancel := context.WithCancel(t.Context())
		if left {
			cancel()
		}
		r := get("/titles").WithContext(ctx)
		h.unreadable(httptest.NewRecorder(), r, "Titles", context.Canceled)
		h.drawEpisode(httptest.NewRecorder(), r, "Plex", supervisor.EpisodeInfo{}, errors.New("no answer"))
		cancel()
		if got := bytes.Count(out.Bytes(), []byte("level=ERROR")); got != map[bool]int{true: 0, false: 2}[left] {
			t.Errorf("left %v: %s", left, &out)
		}
	}
}
