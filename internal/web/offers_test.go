package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

func TestOffers(t *testing.T) {
	free := int64(110e9)
	details := func(id int, title string) arr.Details {
		return arr.Details{TMDB: id, Title: title, Year: 2023, Runtime: 108}
	}
	f := &fakeSource{offers: supervisor.Offers{Streams: true, Titles: []supervisor.Offer{
		{Found: supervisor.Found{Kind: "movie", Details: details(1, "Safe <Harbour>")}, KeepsIn: "Films", Room: supervisor.Room{Needs: 70e9, Free: &free}},
		{Found: supervisor.Found{Kind: "movie", Details: details(2, "Kept")}, ID: 22, There: true},
		{Found: supervisor.Found{Kind: "movie", Details: details(4, "Just kept")}, ID: 24, There: true, Keeping: true},
		{Found: supervisor.Found{Kind: "series", Details: details(3, "Picked")}, Asked: true},
	}}}
	_, body, _ := send(t, f, get("/new?find=harbour"))
	for _, want := range []string{
		"Safe &lt;Harbour&gt;", "Film from 2023, 108 minutes", "<dd>70 GB<", "110 GB", "40 GB", `src="/new/poster/movie/1"`,
		"Keep in Films", `<a href="/title/movie/22">Kept</a>`, ">In your library</span>", ">Keeping</span>", ">Added</span>", "4 titles<", `value="find=harbour"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if n := strings.Count(body, `value="keep"`); n != 1 {
		t.Errorf("%d titles can be kept", n)
	}
	if _, body, _ := send(t, f, get("/new?find=harbour&kind=series")); strings.Contains(body, "Kept") || !strings.Contains(body, "Picked") {
		t.Error("films among the shows")
	}
	if res, _, _ := send(t, f, get("/new")); res.Header().Get("Location") != "/titles" {
		t.Error("a search for nothing")
	}
	f = &fakeSource{err: errors.New("down")}
	if res, body, _ := send(t, f, get("/new?find=x")); res.Code != http.StatusOK || !strings.Contains(body, "some titles may be missing") || strings.Contains(body, "0 titles") {
		t.Errorf("with the apps down: status %d", res.Code)
	}
}

func TestSearchLeadsToNewTitles(t *testing.T) {
	for query, want := range map[string]bool{"?find=x": true, "?find=x&kind=movie": true, "": false, "?find=x&show=ready": true, "?show=ready": false} {
		// There is nothing on the watchlist, which is when it's needed most.
		_, body, _ := send(t, &fakeSource{}, get("/titles"+query))
		if strings.Contains(body, `data-from="/new?find=x`) != want || !strings.Contains(body, `type="search"`) {
			t.Errorf("%q: a link to new titles is %v", query, !want)
		}
	}
}

func TestPickOffer(t *testing.T) {
	pick := func(f *fakeSource, do, id string) (int, string, int) {
		res, _, woken := send(t, f, form("/new", url.Values{"do": {do}, "kind": {"movie"}, "id": {id}, "filter": {"find=harbour"}}))
		return res.Code, res.Header().Get("Location"), woken
	}
	for do, want := range map[string]string{
		"stream": "/titles?find=harbour&new=stream&on=movie+7", "keep": "/titles?find=harbour&new=keep", "undo": "/titles?find=harbour&new=undo",
	} {
		f := &fakeSource{}
		if code, to, woken := pick(f, do, "7"); code != http.StatusSeeOther || to != want || woken != 1 {
			t.Errorf("%s: status %d, went to %q, woke %d passes", do, code, to, woken)
		}
		if call := map[string]string{"stream": "stream movie 7", "keep": "keep new movie 7", "undo": "undo movie 7"}[do]; !slices.Contains(f.calls, call) {
			t.Errorf("%s: called %v", do, f.calls)
		}
	}
	for _, c := range []struct {
		err  error
		code int
	}{
		{supervisor.ErrDryRun, http.StatusSeeOther},
		{supervisor.ErrHaveIt, http.StatusSeeOther},
		{supervisor.ErrUnknownTitle, http.StatusNotFound},
		{supervisor.ErrNotOnPlex, http.StatusConflict},
		{supervisor.ErrNowhereToKeep, http.StatusConflict},
		{errors.New("down"), http.StatusBadGateway},
	} {
		if code, _, woken := pick(&fakeSource{refuse: c.err}, "stream", "7"); code != c.code || woken != 0 {
			t.Errorf("%v: status %d, woke %d passes", c.err, code, woken)
		}
	}
	if code, _, _ := pick(&fakeSource{}, "delete", "7"); code != http.StatusBadRequest {
		t.Errorf("an unknown action: status %d", code)
	}
	if code, _, _ := pick(&fakeSource{}, "keep", "x"); code != http.StatusBadRequest {
		t.Errorf("a bad ID: status %d", code)
	}
	_, body, _ := send(t, &fakeSource{}, get("/titles?find=harbour&new=stream&on=movie+7"))
	if !strings.Contains(body, `value="undo"`) || !strings.Contains(body, `name="id" value="7"`) {
		t.Error("nothing to undo it with")
	}
	if _, body, _ := send(t, &fakeSource{}, get("/titles?new=stream&on=evil+7")); strings.Contains(body, `value="undo"`) {
		t.Error("an undo for no kind of title")
	}
}

func TestSpace(t *testing.T) {
	free, uneven := int64(50e9), int64(117.6e9)
	for _, c := range []struct {
		needs int64
		free  *int64
		want  space
	}{
		{4.24e9, &free, space{Needs: "4.2 GB", Free: "50 GB", Left: "45.8 GB", Percent: 8}},
		{1234e9, &free, space{Needs: "1.2 TB", Free: "50 GB", Left: "0 GB", Percent: 100, Short: true}},
		// 118 - 72 = 46, though 117.6 - 72.4 is nearer 45.
		{72.4e9, &uneven, space{Needs: "72 GB", Free: "118 GB", Left: "46 GB", Percent: 61}},
		{0, &free, space{Free: "50 GB"}},
		{126e9, nil, space{Needs: "126 GB"}},
	} {
		if got := newSpace(supervisor.Room{Needs: c.needs, Free: c.free}); got == nil || *got != c.want {
			t.Errorf("%d: %+v", c.needs, got)
		}
	}
	if newSpace(supervisor.Room{}) != nil {
		t.Error("something said about nothing known")
	}
}

func TestKeepingSaysWhatItTakes(t *testing.T) {
	free := int64(110e9)
	f := &fakeSource{details: supervisor.Details{
		TitleStatus: supervisor.TitleStatus{Kind: "movie", ID: 4, Title: "Film", State: supervisor.Ready, KeepsIn: "Films"},
		Room:        supervisor.Room{Needs: 120e9, Free: &free},
	}}
	_, body, _ := send(t, f, get("/title/movie/4"))
	for _, want := range []string{"<dd>120 GB<", "<dd>110 GB<", "There may not be enough room"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(body, "Left after") {
		t.Error("something left when it doesn't fit")
	}
}
