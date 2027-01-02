package web

import (
	"net/http"
)

// failure is the page that says why a button or a page didn't work, and what to do about it.
type failure struct {
	Tab     string // whose the page would have been
	What    string // what happened
	Instead string // what to do
	Path    string // where the link goes, and Link what it says
	Link    string
}

// fail draws a failure where the page that was asked for would be.
func (h *handler) fail(w http.ResponseWriter, status int, f failure) {
	h.render(w, status, "failed", f)
}

// wentAway reports whether the browser stopped waiting for a page, which cuts its reads short and is no fault.
func wentAway(r *http.Request) bool { return r.Context().Err() != nil }

func (h *handler) unreadable(w http.ResponseWriter, r *http.Request, tab string, err error) {
	if wentAway(r) {
		return
	}
	h.log.Error("could not load a page", "err", err)
	h.fail(w, http.StatusInternalServerError, failure{
		tab, "supervisarr couldn't read its database", "Try again in a moment. If it goes on, supervisarr's log has the details.", r.URL.RequestURI(), "Try again",
	})
}

const (
	oldPage  = "The page may be out of date. Go back to it and try again."
	tryLater = "Check that it's running, then try again. supervisarr's log has the details."
)

// cameFrom is the page that a button on a title was on, and what to call it.
func cameFrom(r *http.Request, id int) (tab, path, name string) {
	switch r.PostFormValue("from") {
	case "titles":
		return "Titles", readFilter(r.PostFormValue("filter")).Path(), "Titles"
	case "title":
		return "Titles", titlePath(r.PostFormValue("kind"), id), "the title"
	}
	return "Overview", "/", "Overview"
}

// appOf is the app that has titles of a kind.
func appOf(kind string) string {
	switch kind {
	case "movie":
		return "Radarr"
	case "series":
		return "Sonarr"
	}
	return "Radarr or Sonarr"
}

// gone is the failure for a title that isn't there any more.
func gone(tab string) failure {
	return failure{tab, "This title isn't here any more", "It may have left your watchlist.", "/titles", "See all titles"}
}

var (
	notSuggested = failure{What: "That title isn't suggested any more", Instead: "There are newer suggestions to pick from."}
	oldSearch    = failure{What: "That search is too old", Instead: "Search again, and then pick the title."}
)

var nowhereToKeep = failure{What: "There is no permanent library to keep it in", Instead: "Add one to libraries.permanent in the settings. If you just did, wait for the next check to finish."}

var (
	noPlex       = failure{What: "Nothing was removed", Instead: "Plex didn't answer, so the title couldn't come off your watchlist. Your files are untouched. Try again in a moment."}
	turning      = failure{What: "It's becoming a stream", Instead: "Nothing was removed. Wait until that is done, then remove it."}
	sharedFolder = failure{What: "Nothing was removed", Instead: "The title's folder has other things in it, which would be deleted too. Give it a folder of its own first."}
)

// at is a failure with a link back to the page it's about.
func (f failure) at(tab, path, name string) failure {
	f.Tab, f.Path, f.Link = tab, path, "Back to "+name
	return f
}

// noAnswer is the failure for an app that is down.
func noAnswer(app string) failure { return failure{What: app + " didn't answer", Instead: tryLater} }
