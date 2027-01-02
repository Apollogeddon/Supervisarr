// Package web serves the page that shows where each title is up to.
package web

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/logs"
	"github.com/Apollogeddon/supervisarr/internal/store"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

const (
	loadTimeout = 45 * time.Second
	// linkTimeout is how long Activity waits to know which titles have a page. It does without.
	linkTimeout = 3 * time.Second
)

//go:embed pages.html
var pagesHTML string

//go:embed assets
var assets embed.FS

var pages = template.Must(template.New("pages").Funcs(template.FuncMap{"asset": asset, "icon": icon, "words": words, "offered": offered, "asks": newAsk, "removal": newRemoval, "field": newOptions, "forYou": func() bool { return false }, "betterCopies": func() bool { return false }, "quality": func() bool { return false }}).Parse(pagesHTML))

// assetsVersion changes with any of the assets.
var assetsVersion = func() string {
	sum := sha256.New()
	err := fs.WalkDir(assets, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := assets.ReadFile(name)
		_, _ = fmt.Fprintf(sum, "%s %d ", name, len(b))
		_, _ = sum.Write(b)
		return err
	})
	if err != nil {
		panic(err) // they are built in
	}
	return fmt.Sprintf("%x", sum.Sum(nil)[:6])
}()

// asset is the address of an asset. A browser that kept the last release's would show this one's pages with it.
func asset(name string) string { return "/assets/" + name + "?v=" + assetsVersion }

func icon(name string) template.HTML {
	return template.HTML(`<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" ` + //nolint:gosec // only fixed names from the pages
		`stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">` + iconPaths[name] + `</svg>`)
}

// word is a part of a text. Code is what someone types in the configuration file.
type word struct {
	Text string
	Code bool
}

// words splits a text around what is between backticks, which is code.
func words(text string) []word {
	var out []word
	for i, part := range strings.Split(text, "`") {
		out = append(out, word{part, i%2 == 1})
	}
	return out
}

// Source is what the page shows and acts on.
type Source interface {
	Status(ctx context.Context) (supervisor.Status, error)
	Decisions(ctx context.Context, limit int) ([]store.Decision, error)
	Lines() []logs.Line
	Redact(text string) string
	SearchNow(ctx context.Context, kind string, id int) error
	EpisodeInfo(ctx context.Context, series, episode int) (supervisor.EpisodeInfo, error)
	PlexEpisodeInfo(ctx context.Context, id string, season, number int) (supervisor.EpisodeInfo, error)
	OfferSwap(ctx context.Context, kind string, id int, scope supervisor.Scope, episode int) (supervisor.Offered, error)
	PausedStill(ctx context.Context, kind string, without []string) supervisor.Paused
	Swap(ctx context.Context, kind string, id int, pick supervisor.Picked) error
	OfferPick(ctx context.Context, kind string, id int, scope supervisor.Scope, episode int) (supervisor.Offered, error)
	Pick(ctx context.Context, kind string, id int, pick supervisor.Picked) error
	KeepLooking(ctx context.Context, kind string, id int, pick supervisor.Picked) error
	StopSwap(ctx context.Context, kind string, id int) error
	Keep(ctx context.Context, kind string, id int) error
	KeepOff(ctx context.Context, kind string, id int) error
	StartFrom(ctx context.Context, kind string, id, episode int) error
	GetAll(ctx context.Context, kind string, id, season int) error
	GetAgain(ctx context.Context, kind string, id int) error
	MarkWatched(ctx context.Context, kind string, id int, part supervisor.Stretch, watched bool) error
	Poster(ctx context.Context, kind string, id int) ([]byte, error)
	Details(ctx context.Context, kind string, id int) (supervisor.Details, error)
	Kept(ctx context.Context, kind string, id int) (supervisor.Details, error)
	Fix(ctx context.Context, kind, hash string, title int) (supervisor.Fix, error)
	MatchFiles(ctx context.Context, kind, hash string, title int, picks map[string][]int) error
	OfferFix(ctx context.Context, kind, hash string) (supervisor.Offered, error)
	FixWith(ctx context.Context, kind, hash string, pick supervisor.Picked) error
	KeepFixing(ctx context.Context, kind, hash string, pick supervisor.Picked) error
	RemoveDownload(ctx context.Context, kind, hash string, never bool) error
	SetWants(ctx context.Context, id int, seasons []int, fresh bool) error
	StopFollowing(ctx context.Context, kind string, id int) error
	Remove(ctx context.Context, kind string, id int) error
	RemoveFiles(ctx context.Context, kind string, id int, which supervisor.Which) (gone bool, err error)
	List(ctx context.Context, kind string, id int) error
	Unlist(ctx context.Context, kind string, id int) (gone bool, err error)
	KeptTitles(ctx context.Context) ([]supervisor.KeptTitle, error)
	Pages(ctx context.Context) []supervisor.Page
	Offer(ctx context.Context, term string) (supervisor.Offers, error)
	Stream(ctx context.Context, kind string, tmdb int) error
	Undo(ctx context.Context, kind string, tmdb int) error
	KeepNew(ctx context.Context, kind string, tmdb int) error
	FoundPoster(ctx context.Context, kind string, tmdb int) ([]byte, error)
	SeenFilms(ctx context.Context) map[int]time.Time
	PlexPoster(ctx context.Context, key string) ([]byte, error)
	BetterCopiesOn() bool
	BetterCopies(ctx context.Context) (supervisor.BetterCopies, error)
	QualityOn() bool
	QualityRules(ctx context.Context) supervisor.QualityRules
	ForYouOn() bool
	ForYou(ctx context.Context, genre string) (supervisor.ForYou, error)
	History(ctx context.Context) ([]supervisor.Viewed, error)
	HistoryPoster(ctx context.Context, kind, id string) ([]byte, error)
	HistoryEpisodes(ctx context.Context, id string) (supervisor.Viewed, []supervisor.Part, error)
	Unwatch(ctx context.Context, kind, id string, part supervisor.Part) error
	AddSuggested(ctx context.Context, kind, id string) error
	Dismiss(ctx context.Context, kind, id string, why store.Mark) error
	SeeTitle(ctx context.Context, kind, id string, part supervisor.Part) error
	UnseeTitle(ctx context.Context, kind, id string) error
	SuggestedPoster(ctx context.Context, kind, id string) ([]byte, error)
	Suggestion(ctx context.Context, kind, id string) (supervisor.Suggestion, error)
	Result(ctx context.Context, kind string, tmdb int) (supervisor.Result, error)
	Settings() config.Config
	ChangeSettings(changes map[string]string) error
	SetUpState(ctx context.Context) supervisor.SetUpState
	ProwlarrState(ctx context.Context) supervisor.SetUpState
	SetIndexers(ctx context.Context) ([]supervisor.SetIndexer, error)
	ChangeIndexers(change func([]config.Indexer) []config.Indexer) error
	Sites(ctx context.Context) ([]arr.Site, error)
	TryIndexer(ctx context.Context, i config.Indexer) error
	RemoveIndexer(ctx context.Context, name string) error
}

type handler struct {
	source Source
	log    *slog.Logger
	wake   func()
	now    func() time.Time
	guard  *Guard
	pages  *template.Template
	// posters has a place for each that is held now.
	posters chan struct{}
	paths   paths
}

// New returns the pages' handler, which guard keeps behind its password. wake is called when a pass should run at
// once.
func New(source Source, guard *Guard, log *slog.Logger, wake func()) http.Handler {
	h := &handler{source: source, log: log, wake: wake, now: time.Now, guard: guard, posters: make(chan struct{}, postersAtOnce)}
	h.pages = template.Must(pages.Clone()).Funcs(template.FuncMap{"forYou": source.ForYouOn, "betterCopies": source.BetterCopiesOn, "quality": source.QualityOn})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.guard.protect(h.overview))
	mux.HandleFunc("GET /titles", h.guard.protect(h.titles))
	mux.HandleFunc("GET /new", h.guard.protect(h.offers))
	mux.HandleFunc("GET /new/{kind}/{id}", h.guard.protect(h.result))
	mux.HandleFunc("GET /new/poster/{kind}/{id}", h.guard.protect(h.foundPoster))
	mux.HandleFunc("POST /new", h.guard.protect(h.pickOffer))
	mux.HandleFunc("POST /seen", h.guard.protect(h.see))
	mux.HandleFunc("GET /title/{kind}/{id}", h.guard.protect(h.title))
	mux.HandleFunc("GET /poster/{kind}/{id}", h.guard.protect(h.poster))
	mux.HandleFunc("GET /plex/poster/{key}", h.guard.protect(func(w http.ResponseWriter, r *http.Request) {
		h.sendPoster(w, r, func() ([]byte, error) { return h.source.PlexPoster(r.Context(), r.PathValue("key")) })
	}))
	mux.HandleFunc("GET /logs", h.guard.protect(h.logs))
	mux.HandleFunc("GET /activity", h.guard.protect(movedActivity))
	mux.HandleFunc("POST /search", h.guard.protect(h.act(whole(source.SearchNow), "search")))
	mux.HandleFunc("POST /again", h.guard.protect(h.act(whole(source.GetAgain), "again")))
	mux.HandleFunc("POST /swap", h.guard.protect(h.act(picked(source.Swap), "swap")))
	mux.HandleFunc("POST /pick", h.guard.protect(h.act(picked(source.Pick), "pick")))
	mux.HandleFunc("GET /pick/{kind}/{id}", h.guard.protect(h.offerPick))
	mux.HandleFunc("POST /swap/look", h.guard.protect(h.act(picked(source.KeepLooking), "look")))
	mux.HandleFunc("POST /swap/stop", h.guard.protect(h.act(whole(source.StopSwap), "stop")))
	mux.HandleFunc("GET /episode/plex/{id}/{season}/{episode}", h.guard.protect(h.plexEpisode))
	mux.HandleFunc("GET /episode/{id}/{episode}", h.guard.protect(h.episode))
	mux.HandleFunc("GET /paused/{kind}", h.guard.protect(h.paused))
	mux.HandleFunc("GET /swap/{kind}/{id}", h.guard.protect(h.offerSwap))
	mux.HandleFunc("GET /fix/{kind}/{hash}", h.guard.protect(h.fix))
	mux.HandleFunc("GET /fix/{kind}/{hash}/copies", h.guard.protect(h.offerFix))
	mux.HandleFunc("POST /fix/{do}", h.guard.protect(h.doFix))
	mux.HandleFunc("POST /keep", h.guard.protect(h.act(whole(source.Keep), "keep")))
	mux.HandleFunc("POST /keep/on", h.guard.protect(h.act(whole(source.Keep), "kept")))
	mux.HandleFunc("POST /keep/off", h.guard.protect(h.act(whole(source.KeepOff), "stream")))
	mux.HandleFunc("POST /start", h.guard.protect(h.act(oneOf(source.StartFrom), "start")))
	mux.HandleFunc("POST /watched", h.guard.protect(h.act(marks(source.MarkWatched, true), "watched")))
	mux.HandleFunc("POST /unwatched", h.guard.protect(h.act(marks(source.MarkWatched, false), "unwatched")))
	mux.HandleFunc("POST /seasons", h.guard.protect(h.act(chosenSeasons(source.SetWants), "seasons")))
	mux.HandleFunc("POST /unfollow", h.guard.protect(h.act(whole(source.StopFollowing), "unfollow")))
	mux.HandleFunc("POST /remove", h.guard.protect(h.act(whole(source.Remove), "erase")))
	mux.HandleFunc("POST /files", h.guard.protect(h.act(unfiles(source.RemoveFiles), "files")))
	mux.HandleFunc("POST /watchlist/on", h.guard.protect(h.act(whole(source.List), "listed")))
	mux.HandleFunc("POST /watchlist/off", h.guard.protect(h.act(unlists(source.Unlist), "unlisted")))
	mux.HandleFunc("POST /all", h.guard.protect(h.act(oneOf(source.GetAll), "all")))
	if source.ForYouOn() {
		mux.HandleFunc("GET /for-you", h.guard.protect(h.forYou))
		mux.HandleFunc("GET /for-you/history", h.guard.protect(h.history))
		mux.HandleFunc("POST /for-you/history", h.guard.protect(h.unwatch))
		mux.HandleFunc("GET /for-you/history/parts/{id}", h.guard.protect(h.historyPart))
		mux.HandleFunc("GET /for-you/history/poster/{kind}/{id}", h.guard.protect(h.historyPoster))
		mux.HandleFunc("GET /for-you/{kind}/{id}", h.guard.protect(h.suggestion))
		mux.HandleFunc("GET /for-you/watched/{kind}/{id}", h.guard.protect(h.seePart))
		mux.HandleFunc("GET /for-you/poster/{kind}/{id}", h.guard.protect(h.suggestedPoster))
		mux.HandleFunc("POST /for-you", h.guard.protect(h.answer))
	}
	if source.BetterCopiesOn() {
		mux.HandleFunc("GET /better", h.guard.protect(h.better))
	}
	if source.QualityOn() {
		mux.HandleFunc("GET /quality", h.guard.protect(h.quality))
	}
	mux.HandleFunc("GET /setup", h.guard.protect(h.setup))
	mux.HandleFunc("POST /setup", h.guard.protect(h.saveSetup))
	mux.HandleFunc("GET /setup/indexers", h.guard.protect(h.indexers))
	mux.HandleFunc("POST /setup/indexers", h.guard.protect(h.changeIndexer))
	mux.HandleFunc("GET /setup/indexers/sites", h.guard.protect(h.sites))
	mux.HandleFunc("GET /setup/indexers/site", h.guard.protect(h.pickSite))
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, _ *http.Request) { h.render(w, http.StatusOK, "login", "") })
	mux.HandleFunc("POST /login", h.login)
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		h.guard.logout(r)
		setCookie(w, r, "")
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /assets/", serveAsset)
	// Browsers send the cookie along with some requests that other sites make.
	return secure(http.NewCrossOriginProtection().Handler(mux))
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; font-src 'self'; img-src 'self'; manifest-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			h.Set("Cache-Control", "max-age=3600")
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	session, problem, status := h.guard.login(r.PostFormValue("password"))
	if problem != "" {
		h.render(w, status, "login", problem)
		return
	}
	setCookie(w, r, session)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *handler) render(w http.ResponseWriter, status int, name string, data any) {
	var b bytes.Buffer
	if err := h.pages.ExecuteTemplate(&b, name, data); err != nil {
		h.log.Error("could not draw a page", "page", name, "err", err)
		// Plainly, as another page may not work either.
		http.Error(w, "supervisarr couldn't draw this page. The log has the details.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = b.WriteTo(w)
}

// action does something to a title, or to one part of it when that isn't 0: the season for "all", and
// an episode for the rest.
type action func(r *http.Request, kind string, id, part int) error

func oneOf(do func(context.Context, string, int, int) error) action {
	return func(r *http.Request, kind string, id, part int) error { return do(r.Context(), kind, id, part) }
}

// whole is an action that is only for a whole title.
func whole(do func(context.Context, string, int) error) action {
	return func(r *http.Request, kind string, id, _ int) error { return do(r.Context(), kind, id) }
}

// chosenSeasons is an action with the seasons that were ticked.
func chosenSeasons(do func(ctx context.Context, id int, seasons []int, fresh bool) error) action {
	return func(r *http.Request, kind string, id, _ int) error {
		if kind != "series" {
			return supervisor.ErrUnknownTitle
		}
		var seasons []int
		for _, s := range r.PostForm["wanted"] {
			n, err := strconv.Atoi(s)
			if err != nil {
				return supervisor.ErrNoSeason
			}
			seasons = append(seasons, n)
		}
		return do(r.Context(), id, seasons, r.PostFormValue("new") != "")
	}
}

// marks is an action for the part of a title that was picked, or one episode.
func marks(do func(context.Context, string, int, supervisor.Stretch, bool) error, watched bool) action {
	return func(r *http.Request, kind string, id, episode int) error {
		var part supervisor.Stretch
		switch r.PostFormValue("part") {
		case "all":
		case "season":
			n, err := strconv.Atoi(r.PostFormValue("season"))
			if err != nil || n <= 0 {
				return supervisor.ErrNoSeason
			}
			part.Season = n
		case "some":
			ids, err := numbersIn(strings.Split(r.PostFormValue("episodes"), ","))
			if err != nil || len(ids) == 0 {
				return supervisor.ErrNoSeason
			}
			part.Some = ids
		case "along":
			part.Along = true
			fallthrough
		default:
			if part.Episode = episode; episode <= 0 {
				return supervisor.ErrUnknownTitle
			}
		}
		return do(r.Context(), kind, id, part, watched)
	}
}

func (h *handler) act(do action, name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<15) // the IDs of a thousand episodes fit
		id, err := strconv.Atoi(r.PostFormValue("id"))
		tab, path, from := cameFrom(r, id)
		refuse := func(status int, why failure) { h.fail(w, status, why.at(tab, path, from)) }
		if err != nil {
			h.fail(w, http.StatusBadRequest, failure{tab, "supervisarr didn't understand that button", oldPage, "/titles", "See all titles"})
			return
		}
		of := "episode"
		if name == "all" {
			of = "season"
		}
		part, err := strconv.Atoi(cmp.Or(r.PostFormValue(of), "0"))
		if err != nil {
			refuse(http.StatusBadRequest, failure{What: "supervisarr didn't understand that button", Instead: oldPage})
			return
		}
		name, err := name, do(r, r.PostFormValue("kind"), id, part)
		if errors.Is(err, errLeft) {
			name, err = "erase", nil
		}
		switch {
		case errors.Is(err, supervisor.ErrUnknownTitle):
			h.fail(w, http.StatusNotFound, gone(tab))
			return
		case errors.Is(err, supervisor.ErrNotLive):
			refuse(http.StatusConflict, notLive)
			return
		case name == "pick" && errors.Is(err, supervisor.ErrNothingToSwap):
			refuse(http.StatusConflict, failure{What: "It isn't waiting for anything any more", Instead: "Nothing was changed. Open its page again to see how it is now."})
			return
		case errors.Is(err, supervisor.ErrNothingToSwap):
			refuse(http.StatusConflict, failure{What: "There is nothing to swap any more", Instead: "Its file or download has gone since you opened the page."})
			return
		case errors.Is(err, supervisor.ErrOldChoice), errors.Is(err, supervisor.ErrNotSearched):
			refuse(http.StatusConflict, failure{What: "That copy isn't on offer any more", Instead: "Nothing was changed. Open the list again to see what there is now."})
			return
		case errors.Is(err, supervisor.ErrNothingHere):
			refuse(http.StatusConflict, failure{What: "Those files aren't here any more", Instead: "Nothing was removed. Open its page again to see what there is now."})
			return
		case errors.Is(err, supervisor.ErrHalfFile):
			refuse(http.StatusConflict, failure{What: "One of the files has more episodes in it", Instead: "Nothing was removed. Pick every episode that is in the same file."})
			return
		case errors.Is(err, supervisor.ErrKeeping):
			refuse(http.StatusConflict, failure{What: "It's on its way to being kept", Instead: "Nothing was removed. Wait until that is done, or turn Keep off first."})
			return
		case errors.Is(err, supervisor.ErrSomeLeft):
			h.log.Error("could not remove every file", "err", err)
			refuse(http.StatusBadGateway, failure{What: "Some files couldn't be deleted", Instead: "The rest are gone. Open its page again to see what is left."})
			return
		case errors.Is(err, supervisor.ErrNotOnPlex):
			refuse(http.StatusConflict, failure{What: "Plex doesn't know this title", Instead: "Nothing was changed. Look for it in Plex, and add it there."})
			return
		case name == "files" && errors.Is(err, supervisor.ErrSwapping):
			refuse(http.StatusConflict, failure{What: "A swap is on its way", Instead: "Nothing was removed. Stop the swap first, or wait until it's done."})
			return
		case errors.Is(err, supervisor.ErrSwapping):
			refuse(http.StatusConflict, failure{What: "A swap is on its way already", Instead: "Stop that one first to pick another copy."})
			return
		case errors.Is(err, supervisor.ErrNoRoom):
			refuse(http.StatusConflict, failure{What: "There isn't enough free space for another copy", Instead: "Nothing was changed. The copy you have stays until the new one is in place, so there has to be room for both."})
			return
		case errors.Is(err, supervisor.ErrNoSeason):
			refuse(http.StatusConflict, failure{What: "The show has no such season any more", Instead: "Nothing was changed. Open its page again to see what there is now."})
			return
		case errors.Is(err, supervisor.ErrNotFollowed):
			refuse(http.StatusConflict, failure{What: "It isn't followed any more", Instead: "Nothing was changed. Open its page again to see how it is now."})
			return
		case errors.Is(err, supervisor.ErrNothingToGet):
			refuse(http.StatusConflict, failure{What: "There is nothing more to get", Instead: "Every episode that is out is here or on its way already."})
			return
		case errors.Is(err, supervisor.ErrNoStreams):
			refuse(http.StatusConflict, failure{What: "Your titles are downloaded, not streamed", Instead: "Nothing was changed. Set watchlist.mode to stream in the settings to stream them."})
			return
		case errors.Is(err, supervisor.ErrStillComing):
			refuse(http.StatusConflict, failure{What: "Something is still downloading for it", Instead: "Nothing was changed. Try again once that is here, or cancel it first."})
			return
		case errors.Is(err, supervisor.ErrSpecials):
			refuse(http.StatusConflict, failure{What: "It has specials, which can't be streamed", Instead: "Nothing was changed. Remove the specials first to stream the rest."})
			return
		case errors.Is(err, supervisor.ErrTurning):
			refuse(http.StatusConflict, turning)
			return
		case errors.Is(err, supervisor.ErrTooLate):
			refuse(http.StatusConflict, failure{What: "It's nearly a stream by now", Instead: "Wait until that is done, then turn Keep on again."})
			return
		case errors.Is(err, supervisor.ErrNowhereToKeep):
			refuse(http.StatusConflict, nowhereToKeep)
			return
		case errors.Is(err, supervisor.ErrNoPlex):
			h.log.Error("could not take a title off the watchlist", "err", err)
			refuse(http.StatusBadGateway, noPlex)
			return
		case errors.Is(err, supervisor.ErrSharedFolder):
			refuse(http.StatusConflict, sharedFolder)
			return
		case errors.Is(err, supervisor.ErrDryRun):
			nothing := "Nothing was changed."
			if name == "erase" || name == "files" {
				nothing = "Nothing was removed."
			}
			refuse(http.StatusConflict, failure{What: "This is a dry run", Instead: nothing})
			return
		case errors.Is(err, supervisor.ErrRemovingLater):
			h.wake()
			http.Redirect(w, r, path, http.StatusSeeOther) // which says so
			return
		case err != nil:
			h.log.Error("could not do what the page asked", "action", name, "err", err)
			refuse(http.StatusBadGateway, noAnswer(appOf(r.PostFormValue("kind"))))
			return
		}
		h.wake()
		page, query := "/", url.Values{}
		switch r.PostFormValue("from") {
		case "titles":
			page, query = "/titles", readFilter(r.PostFormValue("filter")).query()
		case "title":
			page = titlePath(r.PostFormValue("kind"), id)
		}
		if name == "erase" {
			if page = "/titles"; r.PostFormValue("from") != "titles" { // as its own is gone
				query = url.Values{}
			}
		}
		query.Set("done", name)
		http.Redirect(w, r, page+"?"+query.Encode(), http.StatusSeeOther)
	}
}

type row struct {
	supervisor.TitleStatus
	Again string // the label of the button that gets deleted files again
}

// notices is what the top of a page says about supervisarr itself.
type notices struct {
	Notice   string
	Undo     *undo // takes back what Notice says was done
	DryRun   bool
	Trial    *warning // says which titles are live, if not all of them
	Warnings []warning
	Checked  string
}

// warning is something the user may need to do something about. Detail is what the computer says.
type warning struct {
	Text, Detail string
	err          error // that Detail is from
}

// withStatus draws a page from where every title is up to.
func (h *handler) withStatus(w http.ResponseWriter, r *http.Request, page string, view func(supervisor.Status, notices) any) {
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	st, err := h.source.Status(ctx)
	if err != nil {
		h.unreadable(w, r, map[string]string{"overview": "Overview", "titles": "Titles"}[page], err)
		return
	}
	top := newNotices(st, r.URL.Query().Get("done"), h.now())
	for i := range top.Warnings {
		top.Warnings[i].Detail = h.source.Redact(top.Warnings[i].Detail)
	}
	h.render(w, http.StatusOK, page, view(st, top))
}

// onHold is why nothing is downloaded.
const onHold = "Downloads are on hold, as there is too little free space. Delete something you've finished with."

const someMissing = "Some titles are missing from this page."

func newNotices(st supervisor.Status, done string, now time.Time) notices {
	v := notices{DryRun: st.DryRun, Trial: trial(st.Limits), Checked: "The first check of your watchlist is still running.", Notice: doneNotice(done)}
	if !st.Last.At.IsZero() {
		v.Checked = "Watchlist checked " + ago(now.Sub(st.Last.At)) + "."
		if st.Last.Err != nil {
			v.Checked = ""
			v.Warnings = append(v.Warnings, warning{"The last check, " + ago(now.Sub(st.Last.At)) + ", didn't finish. It's tried again by itself.", st.Last.Err.Error(), st.Last.Err})
		}
	}
	if st.Last.Full {
		v.Warnings = append(v.Warnings, warning{Text: onHold})
	}
	for _, p := range st.Problems {
		v.Warnings = append(v.Warnings, warning{someMissing, p.Error(), p})
	}
	return v
}

// trial says for how many titles supervisarr is live, or nothing when that's all of them.
func trial(l supervisor.Limits) *warning {
	const rest = "For the rest it changes nothing, and Activity shows what it would do. That's set by `watchlist.only` in the configuration file."
	switch {
	case !l.On:
		return nil
	case !l.Known:
		return &warning{Text: "Only some titles are live.", Detail: rest}
	case l.Titles == 0:
		return &warning{Text: "No title is live.", Detail: "Nothing on your watchlist is in the configuration file's `watchlist.only`, so supervisarr changes nothing and Activity shows what it would do."}
	case l.Titles == 1:
		return &warning{Text: "Only 1 title is live.", Detail: rest}
	}
	return &warning{Text: fmt.Sprintf("Only %d titles are live.", l.Titles), Detail: rest}
}

// notLive is about a title that watchlist.only leaves out.
var (
	notLiveYet = warning{Text: "This title isn't live yet.", Detail: "supervisarr changes nothing for it and only says what it would do, so there are no buttons here. To make it live, add it to `watchlist.only` in the configuration file."}
	notLive    = failure{What: "This title isn't live yet", Instead: "supervisarr only acts on the titles in `watchlist.only`, in the configuration file. Add this one there to use its buttons."}
)

// doneNotice says what the button that was just pressed does.
func doneNotice(done string) string {
	switch done {
	case "search":
		return "Searching now. This page changes once something is found, which can take a few minutes."
	case "swap":
		return "Swapping it. The copy you have stays until the new one is ready."
	case "pick":
		return "Getting the copy you picked. This page shows how far it is."
	case "look":
		return "Looking for another copy. The one you have stays until there is one."
	case "stop":
		return "Stopped. What you have stays as it is."
	case "start":
		return "Starting from there. Episodes are looked for in the next check, which can take a few minutes."
	case "all":
		return "Getting them all. Episodes are looked for in the next check, which can take a few minutes."
	case "keep":
		return "Keeping it. It starts in the next check."
	case "kept":
		return "Keep is on."
	case "stream":
		return "Keep is off."
	case "match":
		return "Importing the files as you matched them. That can take a few minutes."
	case "copy":
		return "Getting the copy you picked. It takes the place of the download that didn't work."
	case "looking":
		return "Looking for another copy. The download stays until there is one."
	case "seasons":
		return "Saved. Sonarr now gets the seasons you picked."
	case "watched":
		return "Marked as watched. Plex hears of it in the next check."
	case "unwatched":
		return "Marked as unwatched. Plex hears of it in the next check."
	case "unfollow":
		return "Stopped following it. What you have stays. To follow it again, take it off your watchlist, and put it back after the next check."
	case "files":
		return "Removed the files. They won't be fetched again."
	case "listed":
		return "On your watchlist."
	case "unlisted":
		return "Off your watchlist. The files stay."
	case "erase":
		return "Removed."
	case "remove":
		return "Removed the download."
	case "again":
		return "Getting it again. This page changes once something is found, which can take a few minutes."
	}
	return ""
}

func newRow(t supervisor.TitleStatus) row {
	r := row{TitleStatus: t}
	if t.CanGetAgain() && !t.NotLive {
		r.Again = "Restore"
	}
	return r
}

// lastSearch says why the last search for a title came to nothing.
func lastSearch(t supervisor.TitleStatus) string {
	s := "Last search: " + t.Reason + "."
	if t.TurnedDown != "" {
		s += " Most common problem: " + strings.TrimSuffix(t.TurnedDown, ".") + "."
	}
	return s
}

func ago(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	return span(d) + " ago"
}

// span is a length of time in its largest unit.
func span(d time.Duration) string {
	n, unit := int(d.Round(time.Minute)/time.Minute), "minute"
	switch {
	case d >= 48*time.Hour:
		n, unit = int(d/(24*time.Hour)), "day"
	case d >= 90*time.Minute:
		n, unit = int(d.Round(time.Hour)/time.Hour), "hour"
	}
	return plural(max(n, 1), unit)
}

func plural(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

// serveAsset names the type of a script itself, as on Windows other programs can change what .js is, and a browser won't
// run one that's called something else.
func serveAsset(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, ".js") {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	}
	http.FileServerFS(assets).ServeHTTP(w, r)
}
