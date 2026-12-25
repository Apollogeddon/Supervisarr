// Command plex-provider tests whether Plex's apps show a row from a self-hosted media provider. It
// isn't part of supervisarr, and can be deleted once that is known. See the README beside it.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const identifier = "com.github.apollogeddon.supervisarr.test"

type obj = map[string]any

type film struct {
	tmdb    int
	title   string
	year    int
	summary string
}

var films = []film{
	{278, "The Shawshank Redemption", 1994, "A banker is sent to prison for a murder he says he didn't commit."},
	{238, "The Godfather", 1972, "The youngest son of a crime family takes over from his father."},
	{603, "The Matrix", 1999, "A hacker learns that his world is a simulation."},
	{129, "Spirited Away", 2001, "A girl works in a bathhouse for spirits to free her parents."},
	{496243, "Parasite", 2019, "A poor family talks its way into the house of a rich one."},
}

func main() {
	listen := flag.String("listen", ":8099", "the address to listen on")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	log.Info("waiting for Plex", "listen", *listen)
	srv := &http.Server{Addr: *listen, Handler: logged(log, handler()), ReadHeaderTimeout: 10 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		// Plex documents the first shape for metadata providers, and answers with the second itself.
		send(w, obj{"MediaProvider": provider(), "MediaContainer": obj{"size": 1, "identifier": identifier, "MediaProvider": []obj{provider()}}})
	})
	row := func(w http.ResponseWriter, r *http.Request) {
		send(w, obj{"MediaContainer": obj{"size": 1, "identifier": identifier, "Hub": []obj{hub(r)}}})
	}
	mux.HandleFunc("GET /hubs", row)
	mux.HandleFunc("GET /hubs/promoted", row)
	mux.HandleFunc("GET /hubs/for-you", func(w http.ResponseWriter, r *http.Request) { sendFilms(w, r, films) })
	mux.HandleFunc("GET /library/metadata/{id}", func(w http.ResponseWriter, r *http.Request) {
		i := slices.IndexFunc(films, func(f film) bool { return strconv.Itoa(f.tmdb) == r.PathValue("id") })
		if i < 0 {
			http.NotFound(w, r)
			return
		}
		sendFilms(w, r, films[i:i+1])
	})
	mux.HandleFunc("GET /poster/{file}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(poster(r.PathValue("file")))
	})
	return mux
}

func provider() obj {
	return obj{
		"identifier": identifier, "title": "For You (test)", "version": "1.0.0",
		"types": "video", "protocols": "stream",
		"Types": []obj{{"type": 1, "Scheme": []obj{{"scheme": identifier}}}},
		"Feature": []obj{
			{"type": "promoted", "key": "/hubs/promoted"},
			{"type": "metadata", "key": "/library/metadata"},
			{"type": "content", "key": "/hubs", "Directory": []obj{{"hubKey": "/hubs", "title": "For You (test)"}}},
		},
	}
}

func hub(r *http.Request) obj {
	return obj{
		"hubKey": "/hubs/for-you", "key": "/hubs/for-you", "title": "For You (test)", "type": "movie", "hubIdentifier": "test.foryou",
		"context": "hub.test.foryou", "size": len(films), "more": false, "style": "shelf", "promoted": true, "Metadata": metadata(r, films),
	}
}

func sendFilms(w http.ResponseWriter, r *http.Request, which []film) {
	send(w, obj{"MediaContainer": obj{"size": len(which), "totalSize": len(which), "offset": 0, "identifier": identifier, "Metadata": metadata(r, which)}})
}

func metadata(r *http.Request, which []film) []obj {
	var out []obj
	for _, f := range which {
		id := strconv.Itoa(f.tmdb)
		thumb := "/poster/" + id + ".png"
		// Half have a full address, to see which kind of address Plex can load.
		if slices.Index(films, f)%2 == 1 {
			thumb = "http://" + r.Host + thumb
		}
		out = append(out, obj{
			"ratingKey": id, "key": "/library/metadata/" + id, "guid": identifier + "://movie/" + id, "type": "movie",
			"title": f.title, "year": f.year, "originallyAvailableAt": strconv.Itoa(f.year) + "-01-01", "summary": f.summary, "thumb": thumb,
			"Guid": []obj{{"id": "tmdb://" + id}}, "Image": []obj{{"type": "coverPoster", "url": thumb, "alt": f.title}},
		})
	}
	return out
}

func send(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// poster is a plain colour with a border. The test must not depend on another site's images.
func poster(name string) []byte {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	sum := h.Sum(nil)
	img := image.NewRGBA(image.Rect(0, 0, 400, 600))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, img.Bounds().Inset(20), image.NewUniform(color.RGBA{sum[1], sum[2], sum[3], 255}), image.Point{}, draw.Src)
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// shownHeaders say which app is asking, and nothing about who. Others may hold a token.
var shownHeaders = []string{"Accept", "User-Agent", "X-Plex-Product", "X-Plex-Platform", "X-Plex-Version", "X-Plex-Container-Start", "X-Plex-Container-Size"}

// shownQuery are the parameters whose values are logged. The rest are logged by name.
var shownQuery = []string{"count", "type", "guid", "includeGuids", "includeMeta", "limit", "excludeFields", "includeFields", "X-Plex-Container-Start", "X-Plex-Container-Size"}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func logged(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &recorder{w, http.StatusOK}
		next.ServeHTTP(rec, r)
		args := []any{"method", r.Method, "path", r.URL.Path, "status", rec.status, "query", safeQuery(r.URL.Query())}
		for _, h := range shownHeaders {
			if v := r.Header.Get(h); v != "" {
				args = append(args, h, v)
			}
		}
		log.Info("request", args...)
	})
}

func safeQuery(q url.Values) string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(q)) {
		value := "(hidden)"
		if slices.Contains(shownQuery, name) {
			value = strings.Join(q[name], ",")
		}
		out = append(out, name+"="+value)
	}
	return strings.Join(out, "&")
}
