package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// bookmark is the button that puts a title on the watchlist or takes it off.
type bookmark struct {
	ask
	On     bool
	Yes    string // the button of its question
	Filter string // of the page to come back to
	From   string // that page, unless it is Titles
}

// newBookmark returns the button for a title, or nil when it isn't known whether that is on the watchlist.
func newBookmark(t supervisor.TitleStatus, kept bool, follow config.Follow, filter string) *bookmark {
	if t.Listing == "" || t.NotLive {
		return nil
	}
	film, here := t.Kind == "movie", t.Has(supervisor.Ready)
	const only = "Only your Plex watchlist changes."
	if t.Listing == supervisor.OffList {
		tells := only
		switch {
		case !kept:
			tells = "It stays as it is."
			if !film {
				tells = "Gets its new episodes again."
			}
		case follow == config.FollowPreview && here:
			tells += " Following is still a preview."
		case follow == config.FollowOn && here && film:
			tells = "Gets better copies as they come. Your copy stays."
		case follow == config.FollowOn && here:
			tells = "Gets its missing and new episodes. Your copy stays."
		}
		return &bookmark{ask{"Add " + t.Title + " to your watchlist?", tells}, false, "Add it", filter, ""}
	}
	tells := only + " Your files stay."
	switch {
	case !here:
		tells = "It isn't looked for any more, and leaves " + appOf(t.Kind) + "."
	case !kept && !film:
		tells = "New episodes stop. Your files stay, and Remove deletes them."
	case !kept:
		tells = "Your file stays, and Remove deletes it."
	case follow == config.FollowOn && film:
		tells = "Better copies stop. Your files stay."
	case follow == config.FollowOn:
		tells = "New episodes stop. Your files stay."
	}
	return &bookmark{ask{"Take " + t.Title + " off your watchlist?", tells}, true, "Take off", filter, ""}
}

// errLeft means that an action went well, and that the title isn't there any more.
var errLeft = errors.New("the title is gone")

func leftIf(gone bool, err error) error {
	if err == nil && gone {
		return errLeft
	}
	return err
}

// unlists is the action of taking a title off the watchlist.
func unlists(do func(context.Context, string, int) (bool, error)) action {
	return func(r *http.Request, kind string, id, _ int) error { return leftIf(do(r.Context(), kind, id)) }
}

// unfiles is the action of removing the files that were ticked.
func unfiles(do func(context.Context, string, int, supervisor.Which) (bool, error)) action {
	return func(r *http.Request, kind string, id, _ int) error {
		which := supervisor.Which{All: r.PostFormValue("all") != ""}
		var err, err2 error
		which.Seasons, err = numbersIn(r.PostForm["season"])
		which.Episodes, err2 = numbersIn(strings.Split(r.PostFormValue("episodes"), ","))
		if err != nil || err2 != nil {
			return supervisor.ErrNoSeason
		}
		return leftIf(do(r.Context(), kind, id, which))
	}
}

// numbersIn reads IDs or seasons, of which none is below 1.
func numbersIn(all []string) (out []int, err error) {
	for _, s := range all {
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return nil, strconv.ErrSyntax
		}
		out = append(out, n)
	}
	return out, nil
}

// warnings are what is wrong with a title, for its card: the same as on its page.
func warnings(lacks []supervisor.Speaks, missing supervisor.Blank, p placed) []string {
	var out []string
	if p.Mark != nil && p.Mark.Tone == "warn" {
		out = append(out, p.Mark.Name)
	}
	for _, b := range lacking(lacks) {
		out = append(out, b.Name)
	}
	if missing != "" {
		out = append(out, mightNot)
	}
	return out
}

// erase is what removing a title can delete.
type erase struct {
	Kind, Title string
	ID          int
	App         string
	Whole       bool   // there are no files, so all that can go is the title
	Film        string // the size of its file
	Size        string // the same, or "" for a stream
	All         string // what there is of a show
	Specials    supervisor.Specials
	Seasons     []erasable
	Leaves      bool // it leaves its app once every file is gone
}

type erasable struct {
	Number int
	Has    string
}

func newErase(d supervisor.Details) *erase {
	if d.NotLive || d.Removing {
		return nil
	}
	out := &erase{Kind: d.Kind, Title: d.Title, ID: d.ID, App: appOf(d.Kind), Leaves: d.Leaves}
	streams := d.Streams && !d.Kept
	size := func(n int64) string {
		if streams {
			return "streamed, so it takes little space"
		}
		return sizeOf(n)
	}
	if d.Kind == "movie" {
		if d.State == supervisor.Ready {
			if out.Film = sentence(size(d.OnDisk)); !streams {
				out.Size = out.Film
			}
			return out
		}
	}
	files, total := 0, d.Specials.Size
	for _, s := range d.Seasons {
		n, of := 0, int64(0)
		counted := map[int]bool{}
		for _, e := range s.Episodes {
			if e.File == 0 {
				continue
			}
			if n++; !counted[e.File] {
				counted[e.File], of = true, of+e.Size
			}
		}
		if n > 0 {
			out.Seasons = append(out.Seasons, erasable{s.Number, strings.TrimSuffix(plural(n, "episode")+", "+size(of), ", ")})
		}
		files, total = files+n, total+of
	}
	if files+d.Specials.Files > 0 {
		if out.All = plural(files, "episode"); d.Specials.Files > 0 {
			out.All += " and " + plural(d.Specials.Files, "special")
		}
		out.Specials, out.All = d.Specials, strings.TrimSuffix(out.All+", "+size(total), ", ")
		return out
	}
	if d.Listing == supervisor.OnList { // that button does it
		return nil
	}
	out.Whole = true
	return out
}

// selectable is what the script needs to know of an episode to do something with several.
type selectable struct {
	ID, Season, File int
	Bytes            int64
	From             string // stands for the download that it shares with others
	Seen             bool
}

// sharing numbers the downloads that files are from, so that the page doesn't have their hashes.
func sharing(d supervisor.Details) map[string]string {
	var all []string
	for _, s := range d.Seasons {
		for _, e := range s.Episodes {
			if e.From != "" && !slices.Contains(all, e.From) {
				all = append(all, e.From)
			}
		}
	}
	out := map[string]string{}
	for i, hash := range all {
		out[hash] = strconv.Itoa(i + 1)
	}
	return out
}
