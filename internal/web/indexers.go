package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/supervisor"
)

// indexersPage is where films and shows are searched for.
type indexersPage struct {
	Notice, Problem string
	SetUp           *setUpNote
	Connected       bool
	Locked          bool
	Cards           []indexerCard
	Ask             []indexerForm
}

type indexerCard struct {
	Name, Icon string
	Rows       []indexerRow
}

type indexerRow struct {
	N                 int // of its form, from 1, or 0 when it can't be changed
	Name, Says        string
	Mark, Tone, Heard string // the icon, its colour, and what it's for those who can't see it
}

// indexerForm is what is asked about an indexer.
type indexerForm struct {
	N                int
	Name, Site, Says string
	Addresses        []answer
	For, Searches    []answer
	Off, There, Bad  bool
}

// setUpNote says that an app isn't being set up, and what would change.
type setUpNote struct {
	Text, Key       string
	Next            string // what the button sets, or "" for no button
	Yes, Ask, Tells string
	Apps            []appState
}

const noProwlarr = "Prowlarr couldn't be reached, so what it has isn't known."

func (h *handler) indexers(w http.ResponseWriter, r *http.Request) {
	p := h.newIndexers(r.Context())
	switch r.URL.Query().Get("done") {
	case "saved":
		p.Notice = "Saved. " + when(h.source.Settings())
	case "added":
		p.Notice = "Added. " + when(h.source.Settings())
	case "removed":
		p.Notice = "Removed from Prowlarr."
	}
	h.render(w, http.StatusOK, "indexers", p)
}

// when says when Prowlarr gets what was saved.
func when(c config.Config) string {
	switch {
	case c.DryRun:
		return "This is a dry run, so Prowlarr stays as it is."
	case c.Prowlarr.Manage != config.ManageOn:
		return "Prowlarr gets it once you set it up."
	}
	return "Prowlarr has it in a moment."
}

func (h *handler) newIndexers(ctx context.Context) indexersPage {
	c := h.source.Settings()
	p := indexersPage{Connected: c.Prowlarr.Enabled(), Locked: c.Fixed("prowlarr.indexers")}
	if !p.Connected {
		return p
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	all, err := h.source.SetIndexers(ctx)
	if err != nil {
		h.log.Error("could not read the indexers in Prowlarr", "err", err)
		p.Problem = noProwlarr
	}
	p.Cards = []indexerCard{{Name: "All searches", Icon: "search"}, {Name: "Season packs", Icon: "pointer"}}
	for i, one := range all {
		row := rowOf(one, h.now(), err != nil)
		if !p.Locked {
			row.N = i + 1
			p.Ask = append(p.Ask, formOf(row.N, one))
		}
		at := 0
		if one.Searches == config.SeasonPacks {
			at = 1
		}
		p.Cards[at].Rows = append(p.Cards[at].Rows, row)
	}
	if err == nil && (c.Prowlarr.Manage == config.ManagePreview || c.Prowlarr.Indexers != nil || c.Prowlarr.Solver != "") {
		p.SetUp = h.setUpNote(c, "Prowlarr", "prowlarr.manage", c.Prowlarr.Manage, func() supervisor.SetUpState { return h.source.ProwlarrState(ctx) })
	}
	return p
}

// setUpNote returns what to say about an app that isn't being set up, or nil when it is.
func (h *handler) setUpNote(c config.Config, what, key string, manage config.Manage, compare func() supervisor.SetUpState) *setUpNote {
	n := &setUpNote{Key: key}
	switch {
	case manage == config.ManageOn && c.DryRun:
		n.Text = "This is a dry run, so " + what + " " + stays(what) + " as set up now."
	case manage == config.ManageOn:
		return nil
	case manage == config.ManagePreview:
		n.Text = "This is a preview, so " + what + " " + stays(what) + " as set up now."
		if !c.Fixed(key) {
			n.Next, n.Yes, n.Ask, n.Tells = "on", "Set up", "Set up "+what+"?", "Makes the changes in the list. Nothing is deleted."
		}
	case c.Fixed(key):
		return nil
	default:
		n.Text = "supervisarr can set up " + what + " for you."
		n.Next, n.Yes, n.Ask, n.Tells = "preview", "Preview", "Preview the changes?", "Lists what would change. Nothing is changed yet."
		return n
	}
	for _, a := range compare().Apps {
		if a.Err != nil {
			h.log.Error("could not compare how an app is set up", "app", a.Name, "err", a.Err)
		}
		n.Apps = append(n.Apps, stateOf(a))
	}
	return n
}

func stays(what string) string {
	if strings.Contains(what, " and ") {
		return "stay"
	}
	return "stays"
}

func forNames(f config.SearchFor) string {
	return map[config.SearchFor]string{config.ForAnime: "Anime", config.ForNotAnime: "All but anime"}[f]
}

func rowOf(one supervisor.SetIndexer, now time.Time, unread bool) indexerRow {
	row := indexerRow{Name: one.Name, Says: or(forNames(one.For), "Everything"), Mark: "circle-check", Tone: "ok", Heard: "Works"}
	switch {
	case one.Off:
		row.Says, row.Mark, row.Tone, row.Heard = "Turned off", "info", "off", ""
	case unread:
		row.Mark, row.Tone, row.Heard = "info", "off", "Not known"
	case one.Fault != "":
		row.Says, row.Mark, row.Tone, row.Heard = "Can't be added", "triangle-alert", "bad", ""
	case !one.There:
		row.Says, row.Mark, row.Tone, row.Heard = "Not added yet", "info", "off", ""
	case one.Until.After(now):
		row.Says, row.Mark, row.Tone, row.Heard = "Back in "+roughly(one.Until.Sub(now)), "triangle-alert", "bad", ""
	}
	return row
}

func roughly(d time.Duration) string {
	if d < time.Hour {
		return plural(max(1, int(d.Round(time.Minute).Minutes())), "minute")
	}
	return plural(int(d.Round(time.Hour).Hours()), "hour")
}

func formOf(n int, one supervisor.SetIndexer) indexerForm {
	f := indexerForm{N: n, Name: one.Name, Off: one.Off, There: one.There, Addresses: addressChoices(one.Address, one.Addresses)}
	f.For, f.Searches = forChoices(one.For), searchChoices(one.Searches)
	switch {
	case one.Off:
	case one.Fault != "":
		f.Bad, f.Says = true, sentence(one.Fault)
	case !one.Until.IsZero():
		f.Bad, f.Says = true, "Searches there failed, so Prowlarr is giving it a rest. It's tried again at "+one.Until.Local().Format("15:04")+"."
	}
	return f
}

func addressChoices(now string, all []string) (out []answer) {
	if now == "" && len(all) > 0 {
		now = all[0]
	}
	if now != "" && !slices.Contains(all, now) {
		all = append([]string{now}, all...)
	}
	for _, a := range all {
		out = append(out, answer{a, a, a == now})
	}
	return out
}

func forChoices(now config.SearchFor) []answer {
	now = cmp.Or(now, config.ForEverything)
	return []answer{
		{string(config.ForEverything), "Everything", now == config.ForEverything},
		{string(config.ForNotAnime), "All but anime", now == config.ForNotAnime},
		{string(config.ForAnime), "Anime", now == config.ForAnime},
	}
}

func searchChoices(now config.Searches) []answer {
	packs := now == config.SeasonPacks
	return []answer{{string(config.AllSearches), "All searches", !packs}, {string(config.SeasonPacks), "Season packs", packs}}
}

// --- Adding one ---

type siteRow struct{ Definition, Name, About, Words string }

// sites lists what Prowlarr can search for films and shows.
func (h *handler) sites(w http.ResponseWriter, r *http.Request) {
	all, err := h.source.Sites(r.Context())
	if err != nil {
		h.log.Error("could not read what Prowlarr can search", "err", err)
		h.render(w, http.StatusOK, "sites", nil)
		return
	}
	var rows []siteRow
	for _, s := range all {
		holds := s.Holds()
		if holds == "" {
			continue
		}
		about := "Public, " + holds
		if s.Privacy != "public" {
			about = "Needs an account"
		}
		rows = append(rows, siteRow{s.Definition, s.Name, about, strings.ToLower(s.Name + " " + s.Definition)})
	}
	slices.SortStableFunc(rows, func(a, b siteRow) int {
		// Those that can be picked come first.
		if public := strings.HasPrefix(a.About, "Public"); public != strings.HasPrefix(b.About, "Public") {
			if public {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Words, b.Words)
	})
	h.render(w, http.StatusOK, "sites", rows)
}

func (h *handler) site(ctx context.Context, definition string) (arr.Site, error) {
	all, err := h.source.Sites(ctx)
	if err != nil {
		return arr.Site{}, err
	}
	i := slices.IndexFunc(all, func(s arr.Site) bool { return s.Definition == definition })
	if i < 0 {
		return arr.Site{}, errNoSite
	}
	return all[i], nil
}

var errNoSite = errors.New("Prowlarr doesn't have that site") //nolint:staticcheck // it's shown

// pickSite asks about a site before it's added.
func (h *handler) pickSite(w http.ResponseWriter, r *http.Request) {
	s, err := h.site(r.Context(), r.URL.Query().Get("is"))
	if err != nil {
		h.log.Error("could not read what Prowlarr can search", "err", err)
		h.render(w, http.StatusOK, "sites", nil)
		return
	}
	f := indexerForm{Name: s.Name, Site: s.Definition, Addresses: addressChoices("", s.Addresses), Searches: searchChoices(""), For: forChoices(config.ForEverything)}
	if s.Holds() == "anime" {
		f.For = forChoices(config.ForAnime)
	}
	f.Bad = s.Privacy != "public"
	h.render(w, http.StatusOK, "add-indexer", f)
}

// changeIndexer does what was asked about one indexer.
func (h *handler) changeIndexer(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<14)
	do, name := r.PostFormValue("do"), r.PostFormValue("name")
	refuse := func(status int, problem string) {
		if do == "test" {
			h.render(w, http.StatusOK, "tried", tried{Text: problem})
			return
		}
		p := h.newIndexers(r.Context())
		p.Problem = problem
		h.render(w, status, "indexers", p)
	}
	c := h.source.Settings()
	if c.Fixed("prowlarr.indexers") || !c.Prowlarr.Enabled() {
		refuse(http.StatusUnprocessableEntity, "Nothing was changed. The indexers are set in the config file.")
		return
	}
	one, err := h.askedIndexer(r)
	if err != nil {
		h.log.Warn("could not find an indexer", "indexer", name, "err", err)
		refuse(http.StatusUnprocessableEntity, "Nothing was changed. "+sentence(err.Error())+".")
		return
	}
	done := "saved"
	switch do {
	case "test", "add":
		start := h.now()
		if one.Solver, err = h.tryIndexer(r.Context(), c, one); err != nil {
			h.log.Warn("an indexer didn't pass its test", "indexer", one.Name, "err", err)
			problem := "It doesn't work. " + whyNot(err)
			if do == "add" {
				problem = one.Name + " wasn't added. " + whyNot(err)
			}
			refuse(http.StatusUnprocessableEntity, problem)
			return
		}
		if do == "test" {
			h.render(w, http.StatusOK, "tried", tried{true, "It works. It answered in " + plural(max(1, int(h.now().Sub(start).Round(time.Second).Seconds())), "second") + "."})
			return
		}
		done = "added"
	case "save":
	case "off":
		one.Off = true
	case "on":
		one.Off = false
	case "remove":
		if err := h.source.RemoveIndexer(r.Context(), one.Name); err != nil {
			h.log.Error("could not remove an indexer", "indexer", one.Name, "err", err)
			problem := one.Name + " wasn't removed. Prowlarr didn't take that."
			if errors.Is(err, supervisor.ErrDryRun) {
				problem = one.Name + " wasn't removed. This is a dry run."
			}
			if errors.Is(err, supervisor.ErrNotManaged) {
				problem = one.Name + " wasn't removed. Prowlarr isn't set up from here yet."
			}
			refuse(http.StatusBadGateway, problem)
			return
		}
		done = "removed"
	default:
		refuse(http.StatusBadRequest, "supervisarr didn't understand that button.")
		return
	}
	is := func(i config.Indexer) bool { return strings.EqualFold(i.Name, one.Name) }
	if done == "removed" && !slices.ContainsFunc(c.Prowlarr.Indexers, is) {
		http.Redirect(w, r, "/setup/indexers?done=removed", http.StatusSeeOther)
		return
	}
	// Only the one changes, as another page may have saved others since.
	err = h.source.ChangeIndexers(func(list []config.Indexer) []config.Indexer {
		at := slices.IndexFunc(list, is)
		switch {
		case done == "removed":
			return slices.DeleteFunc(list, is)
		case at < 0:
			return append(list, one)
		}
		list[at] = one
		return list
	})
	if err != nil {
		h.log.Warn("could not save the indexers", "err", err)
		refuse(http.StatusUnprocessableEntity, "Nothing was saved. "+sentence(strings.ReplaceAll(err.Error(), "\n", ". "))+".")
		return
	}
	http.Redirect(w, r, "/setup/indexers?done="+done, http.StatusSeeOther)
}

type tried struct {
	OK   bool
	Text string
}

// askedIndexer returns the indexer that a form is about, as it's filled in.
func (h *handler) askedIndexer(r *http.Request) (one config.Indexer, err error) {
	name, definition := r.PostFormValue("name"), r.PostFormValue("site")
	if definition != "" {
		s, err := h.site(r.Context(), definition)
		switch {
		case err != nil:
			return one, err
		case s.Privacy != "public":
			return one, errors.New("It needs an account, which is added in Prowlarr itself") //nolint:staticcheck // it's shown
		}
		one = config.Indexer{Name: s.Name, Definition: s.Definition}
	}
	all, err := h.source.SetIndexers(r.Context())
	if err != nil {
		return one, errors.New(strings.TrimSuffix(noProwlarr, "."))
	}
	named := func(name string) int {
		return slices.IndexFunc(all, func(i supervisor.SetIndexer) bool { return strings.EqualFold(i.Name, name) })
	}
	if definition == "" {
		at := named(name)
		if at < 0 {
			return one, fmt.Errorf("there is no %q any more", name)
		}
		one = all[at].Indexer
	}
	for key, set := range map[string]func(string){
		"address": func(v string) { one.Address = v }, "for": func(v string) { one.For = config.SearchFor(v) }, "searches": func(v string) { one.Searches = config.Searches(v) },
	} {
		if r.PostForm.Has(key) {
			set(r.PostFormValue(key))
		}
	}
	if definition != "" {
		// A site can be in it twice, once for each kind of search.
		base := one.Name
		if one.Searches == config.SeasonPacks {
			base += " packs"
		}
		one.Name = base
		for n := 2; named(one.Name) >= 0; n++ {
			one.Name = fmt.Sprintf("%s %d", base, n)
		}
	}
	return one, nil
}

// tryIndexer tries an indexer out, with the solver when the site checks for robots. It returns whether that was needed.
func (h *handler) tryIndexer(ctx context.Context, c config.Config, one config.Indexer) (solver bool, err error) {
	err = h.source.TryIndexer(ctx, one)
	if err == nil || one.Solver || c.Prowlarr.Solver == "" || !strings.Contains(strings.ToLower(err.Error()), "cloudflare") {
		return one.Solver, err
	}
	one.Solver = true
	return true, h.source.TryIndexer(ctx, one)
}

// whyNot puts what Prowlarr says in a sentence, without its links.
func whyNot(err error) string {
	said, ok := errors.AsType[arr.Refusal](err)
	if !ok {
		if _, lost := errors.AsType[*url.Error](err); lost || errors.Is(err, context.DeadlineExceeded) {
			return "Prowlarr took too long to answer."
		}
		return "Prowlarr couldn't try it. The log has the details."
	}
	first, _, _ := strings.Cut(string(said), ". ")
	return strings.TrimSuffix(sentence(first), ".") + "."
}
