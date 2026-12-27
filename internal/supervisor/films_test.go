package supervisor

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

func storePack(name, path string) store.Pack { return store.Pack{Hash: "abc", Name: name, Path: path} }

// films is a release of several films, which Radarr can't tell.
func films(name string, seeders, quality int) obj {
	return with(release(name, seeders), obj{
		"approved": false, "infoHash": "ABC", "quality": obj{"quality": obj{"id": quality}},
		"rejections": []string{"Unknown Movie. Unable to match to correct movie using release title."},
	})
}

func twoFilms() (*fakeTorrents, map[string]obj) {
	parsed := func(id int) obj {
		return obj{"movie": obj{"id": id}, "parsedMovieInfo": obj{"quality": obj{"quality": obj{"id": 7}}}}
	}
	return &fakeTorrents{files: []obj{file(0, "Films/One 2001.mkv", 1), file(1, "Films/Two 2002.mkv", 1), file(2, "Films/readme.txt", 1)}},
		map[string]obj{"One 2001": parsed(1), "Two 2002": parsed(2)}
}

func withTorrents(url string) func(*config.Config) {
	return func(c *config.Config) { c.TorrentClient = config.TorrentClient{URL: url} }
}

func TestTakesFilmsFromACollection(t *testing.T) {
	t.Parallel()
	torrents, names := twoFilms()
	one, two := movie(1, obj{"title": "One", "qualityProfileId": 2}), movie(2, obj{"title": "Two", "qualityProfileId": 2, "isAvailable": false, "collection": obj{"title": "One Collection"}})
	r := &fakeArr{titles: []obj{one, two}, names: names, single: map[string][]obj{"movie": {release("weak", 2), films("One.Trilogy.1080p", 50, 7)}}}
	h := newHarness(t, r, nil, []string{"m1", "m2"}, withTorrents(torrents.serve(t)))
	h.sleep = noSleep
	h.pass(t)
	equal(t, "grabs", r.grabs, []string{"One.Trilogy.1080p"})
	equal(t, "files", torrents.chosen(), []string{"0"})

	r.queue = []obj{{"id": 5, "downloadId": "ABC", "title": "One.Trilogy.1080p", "outputPath": "/downloads/Films", "trackedDownloadState": "importBlocked"}}
	h.pass(t)
	h.pass(t) // Radarr takes a moment, and isn't asked twice
	equal(t, "writes", r.writes, []string{"POST command", "DELETE queue/5?blocklist=false&removeFromClient=false&skipRedownload=true"})
	got, _ := json.Marshal(r.bodies[0]["files"])
	if want := `[{"downloadId":"abc","movieId":1,"path":"/downloads/Films/One 2001.mkv","quality":{"quality":{"id":7,"name":""}}}]`; string(got) != want {
		t.Errorf("imported %s\nwant     %s", got, want)
	}

	// The second is in there too, so it isn't searched for.
	one["hasFile"], two["isAvailable"], r.queue = true, true, nil
	searches := len(r.searches)
	h.pass(t)
	equal(t, "files", torrents.chosen(), []string{"0", "1"})
	if got, _ := json.Marshal(r.bodies[len(r.bodies)-1]["files"]); !strings.Contains(string(got), `"movieId":2,"path":"/downloads/Films/Two 2002.mkv"`) {
		t.Errorf("imported %s", got)
	}
	if len(r.searches) != searches || len(r.grabs) != 1 {
		t.Errorf("searched %d times, grabbed %v", len(r.searches)-searches, r.grabs)
	}

	// One that is deleted doesn't come back.
	two["hasFile"], one["hasFile"] = true, false
	r.history, r.writes = []obj{{"eventType": "movieFileDeleted", "date": h.clock}}, nil
	h.clock = h.clock.Add(time.Hour)
	h.pass(t)
	equal(t, "writes", r.writes, nil)
}

func TestLeavesOtherCollections(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		releases []obj
		want     []string
	}{
		"when a release of its own will do": {[]obj{release("own", 50), films("One Trilogy", 90, 7)}, []string{"own"}},
		"of another film":                   {[]obj{release("weak", 2), films("Onegin Collection", 90, 7)}, []string{"weak"}},
		"not a collection":                  {[]obj{films("One Something 2003", 90, 7)}, nil},
		"in a quality that isn't wanted":    {[]obj{films("One Trilogy", 90, 1)}, nil},
		"with too few seeders":              {[]obj{films("One Trilogy", 3, 7)}, nil},
		"in a quality of a group":           {[]obj{films("One 2001-2005", 90, 3)}, []string{"One 2001-2005"}},
	} {
		t.Run(name, func(t *testing.T) {
			torrents, names := twoFilms()
			r := &fakeArr{titles: []obj{movie(1, obj{"title": "One", "qualityProfileId": 2})}, names: names, single: map[string][]obj{"movie": tc.releases}}
			newHarness(t, r, nil, []string{"m1"}, withTorrents(torrents.serve(t))).pass(t)
			equal(t, "grabs", r.grabs, tc.want)
		})
	}
}

func TestGivesUpOnACollectionWithoutTheFilm(t *testing.T) {
	t.Parallel()
	torrents, names := twoFilms()
	r := &fakeArr{titles: []obj{movie(3, obj{"title": "One", "qualityProfileId": 2})}, names: names, single: map[string][]obj{"movie": {films("One Trilogy", 50, 7), release("weak", 1)}}}
	h := newHarness(t, r, nil, []string{"m3"}, withTorrents(torrents.serve(t)))
	h.pass(t)
	h.clock = h.clock.Add(7 * time.Hour)
	h.pass(t)
	equal(t, "grabs", r.grabs, []string{"One Trilogy", "weak"})
}
