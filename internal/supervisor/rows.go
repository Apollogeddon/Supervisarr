package supervisor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/feed"
	"github.com/Apollogeddon/supervisarr/internal/plex"
	"github.com/Apollogeddon/supervisarr/internal/qbit"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// show looks at the picks in Plex, one library at a time, and brings each library's rows up to date.
func (r *rows) show(ctx context.Context) error {
	made, err := r.store.PickRows(ctx)
	if err != nil {
		return err
	}
	live := slices.ContainsFunc(r.picks, func(p *store.Pick) bool { return p.Live() })
	if !live && len(made) == 0 {
		return nil
	}
	libraries, err := r.server.Libraries(ctx)
	if err != nil {
		return err
	}
	type shelf struct {
		plex.Library
		picks []*store.Pick
		held  []plex.Held
	}
	var shelves []shelf
	taken := map[*store.Pick]bool{}
	var errs []error
	for _, l := range libraries {
		kind := kindOf(l.Type)
		if _, ok := r.titles[kind]; !ok {
			continue
		}
		var here []*store.Pick
		for _, p := range r.picks {
			// Two libraries can show one folder.
			if p.Live() && p.Kind == kind && l.Shows(p.Root) && !taken[p] {
				here, taken[p] = append(here, p), true
			}
		}
		_, you := made[store.RowKey{Library: l.Key}]
		_, lately := made[store.RowKey{Library: l.Key, Row: store.RowOutNow}]
		if len(here) == 0 && !you && !lately {
			continue
		}
		held, err := r.server.Contents(ctx, l)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		// Of every library, before anything is made of one that is gone.
		for _, p := range here {
			if !p.Arrived.IsZero() && p.Unlisted.IsZero() && heldAs(p, held) == nil {
				p.Unlisted = r.now()
				if err := r.save(r.about(ctx, p), p); err != nil {
					return err
				}
			}
		}
		shelves = append(shelves, shelf{l, here, held})
	}
	for _, l := range shelves {
		wanted := map[string]map[string]bool{"": {}, store.RowOutNow: {}}
		for _, p := range l.picks {
			on, err := r.look(r.about(ctx, p), p, l.Library, l.held)
			if r.warn(p, err); on && wanted[p.Row] != nil {
				wanted[p.Row][p.Key] = true
			}
		}
		// In this order, as the second goes after the first.
		for _, row := range []string{"", store.RowOutNow} {
			key := store.RowKey{Library: l.Key, Row: row}
			has := made[key]
			has.RowKey = key
			now, err := r.sync(serverWide(ctx), l.Library, has, made[store.RowKey{Library: l.Key}], wanted[row])
			made[key] = now
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// heldAs returns a pick as a library has it, or nil.
func heldAs(p *store.Pick, held []plex.Held) *plex.Held {
	for i, h := range held {
		known, tvdb := h.IDs()
		if p.Kind == kindShow {
			known = tvdb
		}
		if h.PlexID() == p.ID || known != 0 && known == p.Known {
			return &held[i]
		}
	}
	return nil
}

// look deals with what the user did with a pick, and reports whether it belongs in the row.
func (r *rows) look(ctx context.Context, p *store.Pick, l plex.Library, held []plex.Held) (bool, error) {
	t := r.titleOf(p.Kind, p.Known)
	h := heldAs(p, held)
	if t == nil {
		return h != nil && h.RatingKey == p.Key, nil // its app may only have lost it for now
	}
	if !r.isPick(p.Kind, *t) {
		return false, nil
	}
	if h == nil {
		if p.Arrived.IsZero() || r.dry(ctx) {
			return false, nil
		}
		return false, r.missing(ctx, p, held)
	}
	if p.Arrived.IsZero() || p.Key != h.RatingKey || !p.Unlisted.IsZero() {
		if p.Arrived.IsZero() {
			p.Arrived = r.now()
		}
		p.Key, p.Missing, p.Witness, p.Unlisted, p.Many = h.RatingKey, time.Time{}, 0, time.Time{}, false
		if err := r.save(ctx, p); err != nil {
			return false, err
		}
	}
	if !p.Played.IsZero() {
		return false, nil // the next pass takes it on
	}
	played, err := r.played(ctx, p, *h)
	if err != nil {
		return true, err
	}
	if played {
		if err := r.act(ctx, "request", p.Kind, p.Title, "you started it from "+plexRow{p.Kind, p.Row}.heading()+" in Plex", func() error { return r.plex.AddToWatchlist(ctx, p.ID) }); err != nil {
			return false, err
		}
		p.Played = r.now()
		return false, r.save(ctx, p)
	}
	if r.now().Sub(p.Arrived) >= pickKept && r.now().Sub(p.Checked) >= pickDoubt {
		err = r.expire(ctx, p, l)
	}
	return p.Live() && !turnedDown(r.marks[feed.Key{Kind: p.Kind, ID: p.ID}]), err
}

func (r *rows) played(ctx context.Context, p *store.Pick, h plex.Held) (bool, error) {
	if h.Played() || p.Kind == kindFilm {
		return h.Played(), nil
	}
	// The show itself says nothing of an episode that was only begun.
	return r.server.Started(ctx, h.RatingKey)
}

// missing deals with a pick that Plex had and doesn't list any more. That is only the user's doing if its app
// has looked and finds no file either, while everything around it is still there: the folder, another title in
// it, and nearly every other pick. All of that has to hold twice, an hour apart.
func (r *rows) missing(ctx context.Context, p *store.Pick, held []plex.Held) error {
	app, client := r.pickApp(p.Kind)
	if many, err := r.manyGone(ctx, p); err != nil || many || !p.Leaving.IsZero() {
		return err
	}
	if gone, err := r.server.Gone(ctx, p.Key); err != nil {
		return err
	} else if !gone {
		return r.unsure(ctx, p)
	}
	if p.Missing.IsZero() {
		i := slices.IndexFunc(r.titles[p.Kind], func(t arr.Shelved) bool {
			return t.ID != p.App && t.In(p.Root) && t.HasFiles() && inPlex(p.Kind, t, held)
		})
		if i < 0 {
			r.warnOnce("a suggestion is gone from Plex, and there is no other title in its library to tell whether you deleted it, so it's left alone", "title", p.Title)
			return nil
		}
		p.Missing, p.Witness = r.now(), r.titles[p.Kind][i].ID
		if err := r.save(ctx, p); err != nil {
			return err
		}
		return errors.Join(app.Rescan(ctx, p.App), app.Rescan(ctx, p.Witness))
	}
	since := r.now().Sub(p.Missing)
	if since < pickSure {
		return nil
	}
	sure, err := r.deleted(ctx, p, held, app, client)
	if err != nil {
		return err
	}
	if !sure {
		if since > pickDoubt {
			return r.unsure(ctx, p)
		}
		return nil
	}
	hashes, err := r.hashesOf(ctx, p)
	if err != nil {
		return err
	}
	why, ours := "you deleted it", false
	for _, hash := range hashes {
		_, err := r.torrents.Files(ctx, hash)
		if err != nil && !errors.Is(err, qbit.ErrNotFound) {
			return fmt.Errorf("ask the torrent client for a suggestion that is gone: %w", err)
		}
		if err == nil || r.cfg.Watchlist.Mode != config.Stream {
			continue
		}
		// A stream goes along with its torrent, and with some clients a torrent with its last file. Only when
		// supervisarr removed it is that not the user's word on the title.
		at, err := r.store.LastSearch(ctx, droppedKey(hash))
		if err != nil {
			return err
		}
		if !at.IsZero() {
			why, ours = "its download was removed", true
		}
	}
	r.pickLock.Lock()
	defer r.pickLock.Unlock()
	if still, err := r.still(ctx, p); err != nil || !still {
		return err
	}
	if on, err := r.onWatchlist(ctx, p); err != nil || on {
		return err
	}
	action := "pass over"
	if !ours {
		action = "stop suggesting"
		// First, as nothing else says that the user deleted it.
		if err := r.markPick(ctx, p, store.NotInterested); err != nil {
			return err
		}
	}
	p.Hashes = hashes
	if err := r.act(ctx, action, p.Kind, p.Title, why, func() error { return r.removeKeeping(ctx, p.Kind, p.App) }); err != nil {
		return err
	}
	return r.over(ctx, p, why)
}

// manyGone reports whether so many picks went at about the same time that it's hardly the user's doing. They
// are all left alone from then on, unless they come back.
func (r *rows) manyGone(ctx context.Context, p *store.Pick) (bool, error) {
	if p.Many {
		return true, nil
	}
	// Those that were settled since count too.
	var gone []*store.Pick
	for _, other := range r.picks {
		if !other.Unlisted.IsZero() && other.Unlisted.Sub(p.Unlisted).Abs() <= pickSure {
			gone = append(gone, other)
		}
	}
	if len(gone) <= pickMany {
		return false, nil
	}
	r.warnOnce("several suggestions are gone from Plex at once, so they are left alone: if you deleted them, remove them in Radarr or Sonarr too", "count", len(gone))
	for _, other := range gone {
		if other.Live() {
			other.Many = true
			if err := r.save(r.about(ctx, other), other); err != nil {
				return true, err
			}
		}
	}
	return true, nil
}

// unsure starts the wait for a pick that seemed to be deleted over.
func (r *rows) unsure(ctx context.Context, p *store.Pick) error {
	if p.Missing.IsZero() {
		return nil
	}
	p.Missing, p.Witness = time.Time{}, 0
	return r.save(ctx, p)
}

// inPlex reports whether Plex has a title and can find its files.
func inPlex(kind string, t arr.Shelved, held []plex.Held) bool {
	h := heldAs(&store.Pick{Kind: kind, ID: "-", Known: appID(kind, t.Details)}, held)
	return h != nil && h.Playable()
}

// deleted reports whether only a pick is gone, and not what it's kept in.
func (r *rows) deleted(ctx context.Context, p *store.Pick, held []plex.Held, app pickApp, client *arr.Client) (bool, error) {
	titles, err := app.Shelved(ctx)
	if err != nil {
		return false, err
	}
	gone, witness := false, false
	for _, t := range titles {
		switch t.ID {
		case p.App:
			gone = !t.HasFiles() && r.isPick(p.Kind, t)
		case p.Witness:
			witness = t.HasFiles() && t.In(p.Root) && inPlex(p.Kind, t, held)
		}
	}
	if !gone || !witness {
		return false, nil
	}
	folders, err := client.Folders(ctx)
	if err != nil || !slices.ContainsFunc(folders, func(f arr.Folder) bool { return f.At(p.Root) && f.Accessible }) {
		return false, err
	}
	empty, err := client.IsEmpty(ctx, p.Root)
	return !empty && err == nil, err
}

// onWatchlist reports whether a pick is on the watchlist right now. A title there without an ID could be it.
func (r *rows) onWatchlist(ctx context.Context, p *store.Pick) (bool, error) {
	items, err := r.plex.Watchlist(ctx)
	if err != nil {
		return true, err
	}
	for _, item := range items {
		if item.RatingKey == p.ID {
			return true, nil
		}
		if kindOf(item.Type) != p.Kind {
			continue
		}
		known, tvdb, err := r.plexIDs(ctx, item.RatingKey)
		if err != nil {
			return true, err
		}
		if p.Kind == kindShow {
			known = tvdb
		}
		if known == 0 || known == p.Known {
			return true, nil
		}
	}
	return false, nil
}

// expire removes a pick that nobody played, with its files. It asks everything again first, and leaves the
// pick alone when anything speaks against it or doesn't answer.
func (r *rows) expire(ctx context.Context, p *store.Pick, l plex.Library) error {
	// Nobody takes it on between the look and the removal.
	r.pickLock.Lock()
	defer r.pickLock.Unlock()
	if still, err := r.still(ctx, p); err != nil || !still {
		return err
	}
	hashes, against, err := r.mayGo(ctx, p, l)
	if err != nil || against != "" {
		if against != "" {
			r.log.Info("keeping a suggestion that nobody seems to have played", "title", p.Title, "reason", against)
		}
		p.Checked = r.now()
		return errors.Join(err, r.save(ctx, p))
	}
	p.Hashes, p.Leaving = hashes, r.now()
	if err := r.save(ctx, p); err != nil {
		return err
	}
	app, _ := r.pickApp(p.Kind)
	err = r.act(ctx, "drop pick", p.Kind, p.Title, "it was in Plex for two weeks", func() error { return app.RemoveWithFiles(ctx, p.App) })
	if err != nil {
		// It's asked all over again next time.
		p.Leaving, p.Hashes, p.Checked = time.Time{}, nil, r.now()
		return errors.Join(err, r.save(ctx, p))
	}
	if r.dry(ctx) {
		p.Leaving, p.Hashes = time.Time{}, nil
		return nil
	}
	return r.over(ctx, p, "nobody played it")
}

// mayGo returns the torrents of a pick that can be removed with its files, or what speaks against that.
func (r *rows) mayGo(ctx context.Context, p *store.Pick, l plex.Library) (hashes []string, against string, err error) {
	if p.Grabbed.IsZero() || p.Root == "" {
		return nil, "supervisarr didn't fetch it", nil
	}
	if on, err := r.onWatchlist(ctx, p); err != nil || on {
		return nil, "it may be on your watchlist", err
	}
	if kept, err := r.everKept(ctx, p); err != nil || kept {
		return nil, "you asked to keep it", err
	}
	if swapping, err := r.swappingNow(ctx, p.Kind, p.App); err != nil || len(swapping) > 0 {
		return nil, "it's being swapped", err
	}
	if against, err := r.asLeft(ctx, p); err != nil || against != "" {
		return nil, against, err
	}
	hash, against, err := r.onlyFile(ctx, p)
	if err != nil || against != "" {
		return nil, against, err
	}
	if unread, err := r.inUnreadable(ctx, hash); err != nil || unread {
		return nil, "it may be part of a swap", err
	}
	if against, err := r.unplayed(ctx, p, l); err != nil || against != "" {
		return nil, against, err
	}
	return []string{hash}, "", nil
}

func (r *rows) everKept(ctx context.Context, p *store.Pick) (bool, error) {
	keeps, err := r.store.Keeps(ctx)
	if err != nil {
		return true, err
	}
	for _, k := range keeps {
		if k.Kind == p.Kind && k.ID == p.App {
			return true, nil
		}
	}
	t := r.titleOf(p.Kind, p.Known)
	if t == nil {
		return true, nil
	}
	for _, name := range []string{p.Title, t.Title} {
		about, err := r.store.DecisionsAbout(ctx, p.Kind, name, recentDecisions)
		if err != nil {
			return true, err
		}
		if slices.ContainsFunc(about, func(d store.Decision) bool { return d.Action == "keep" && !d.DryRun }) {
			return true, nil
		}
	}
	return false, nil
}

// asLeft returns what is different in its app from how supervisarr left a pick there.
func (r *rows) asLeft(ctx context.Context, p *store.Pick) (string, error) {
	app, client := r.pickApp(p.Kind)
	tag, err := client.Tag(ctx, r.cfg.ForYouRows.Tag)
	if err != nil {
		return "", err
	}
	titles, err := app.Shelved(ctx)
	if err != nil {
		return "", err
	}
	folder := func(t arr.Shelved) string { return strings.TrimRight(t.Path, "/") + "/" }
	i := slices.IndexFunc(titles, func(t arr.Shelved) bool { return t.ID == p.App })
	if i < 0 || appID(p.Kind, titles[i].Details) != p.Known {
		return "its app has another title in its place", nil
	}
	t := titles[i]
	switch {
	case tag == 0 || len(t.Tags) != 1 || t.Tags[0] != tag:
		return "its tags were changed", nil
	case t.Monitored:
		return "its app looks after it", nil
	case !t.In(p.Root) || strings.Trim(strings.TrimPrefix(t.Path, strings.TrimRight(p.Root, "/")), "/") == "" || strings.Contains(t.Path, "/../"):
		return "it was moved", nil
	case p.Kind == kindFilm && !t.HasFile || p.Kind == kindShow && t.Statistics.Files != 1:
		return "it doesn't have just the one file", nil
	}
	for n, other := range titles {
		if n != i && other.Path != "" && (strings.HasPrefix(folder(other), folder(t)) || strings.HasPrefix(folder(t), folder(other))) {
			return "another title shares its folder", nil
		}
	}
	return "", nil
}

// onlyFile returns the torrent that the one file of a pick came from, if supervisarr fetched that.
func (r *rows) onlyFile(ctx context.Context, p *store.Pick) (hash, against string, err error) {
	const other = "its file may not be the one that supervisarr fetched"
	app, _ := r.pickApp(p.Kind)
	files, err := app.Files(ctx, p.App)
	if err != nil {
		return "", "", err
	}
	past, err := app.Past(ctx, p.App)
	if err != nil {
		return "", "", err
	}
	from := past.Origin(0)
	if p.Kind == kindShow {
		episodes, err := r.sonarr.Episodes(ctx, p.App)
		if err != nil {
			return "", "", err
		}
		i := slices.IndexFunc(episodes, func(e arr.Episode) bool { return e.HasFile })
		if i < 0 {
			return "", other, nil
		}
		from = past.Origin(episodes[i].ID)
	}
	if len(files) != 1 || from.Hash == "" || files[0].Added.IsZero() || files[0].Added.After(from.At.Add(importSlack)) {
		return "", other, nil
	}
	name, err := r.grabbedBySupervisarr(ctx, grabbed{kind: p.Kind, id: p.App, hash: from.Hash})
	if err != nil || name == "" {
		return "", other, err
	}
	return strings.ToLower(from.Hash), "", nil
}

// unplayed returns what says that anyone may have played a pick, or cares about it otherwise.
func (r *rows) unplayed(ctx context.Context, p *store.Pick, l plex.Library) (string, error) {
	held, err := r.server.Contents(ctx, l)
	if err != nil {
		return "", err
	}
	h := heldAs(p, held)
	if h == nil || h.RatingKey != p.Key || !h.Playable() {
		return "Plex doesn't list it, or has no file for it", nil
	}
	if h.Rating > 0 {
		return "you rated it", nil
	}
	if played, err := r.played(ctx, p, *h); err != nil || played {
		return "it was played", err
	}
	playing, err := r.server.Playing(ctx)
	if err != nil {
		return "", err
	}
	if slices.Contains(playing, h.RatingKey) {
		return "it's playing", nil
	}
	// The library only says what the owner played.
	history, err := r.server.AnyonesHistory(ctx, p.At.Add(-24*time.Hour))
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(history, func(w plex.Watched) bool {
		return w.RatingKey == h.RatingKey || plain(w.Title) == plain(h.Title) || plain(w.Title) == plain(p.Title)
	}) {
		return "somebody played it", nil
	}
	return "", nil
}

// sync has a library's collection for a row hold the picks that are wanted, by their rating keys, and returns
// it as it is then. It only touches the one that supervisarr made. A row other than the first goes after that.
func (r *rows) sync(ctx context.Context, l plex.Library, row, first store.PickRow, wanted map[string]bool) (store.PickRow, error) {
	none := store.PickRow{RowKey: row.RowKey}
	if row.Collection == "" && len(wanted) == 0 {
		return none, nil
	}
	name := plexRow{kindOf(l.Type), row.Row}.heading()
	there, err := r.server.Collections(ctx, l)
	if err != nil {
		return row, err
	}
	if row.Collection != "" && !slices.Contains(there, plex.Collection{RatingKey: row.Collection, Title: row.Title}) {
		// It was deleted, or renamed and so the user's now.
		if row = none; !r.cfg.DryRun {
			if err := r.store.ForgetPickRow(ctx, row.RowKey); err != nil {
				return row, err
			}
		}
	}
	if len(wanted) == 0 {
		if row.Collection == "" {
			return row, nil
		}
		err := r.act(ctx, "remove row", "", row.Title, "it has nothing in it", func() error { return r.server.DeleteCollection(ctx, row.Collection) })
		if err != nil || r.cfg.DryRun {
			return row, err
		}
		return none, r.store.ForgetPickRow(ctx, row.RowKey)
	}
	if row.Collection == "" {
		if slices.ContainsFunc(there, func(c plex.Collection) bool { return sameName(c.Title, name) }) {
			r.warnOnce("Plex has a collection called "+name+" already, which supervisarr didn't make, so there is no such row until you rename or delete it", "library", l.Title)
			return row, nil
		}
		keys := r.inOrder(wanted)
		row.Title = name
		err := r.act(ctx, "create row", "", name, "in "+l.Title, func() (err error) {
			row.Collection, err = r.server.CreateCollection(ctx, l, name, keys)
			return err
		})
		if err != nil || r.cfg.DryRun {
			return none, err
		}
		if err := r.store.SavePickRow(ctx, row); err != nil {
			return row, err
		}
	} else if err := r.fill(ctx, row, wanted); err != nil {
		return row, err
	}
	if row.Placed || r.cfg.DryRun {
		return row, nil
	}
	// Once, so that the user can move or hide it. It can only be moved once it's promoted.
	promoted := r.server.Promote(ctx, l, row.Collection)
	if row.Row != first.Row && first.Collection != "" {
		err = r.server.PutAfter(ctx, l, row.Collection, first.Collection)
	} else {
		err = r.server.PutFirst(ctx, l, row.Collection)
	}
	if err != nil {
		return row, errors.Join(promoted, err)
	}
	row.Placed = true
	return row, r.store.SavePickRow(ctx, row)
}

// inOrder returns rating keys in the order that the titles were picked in.
func (r *rows) inOrder(wanted map[string]bool) []string {
	var out []string
	for _, p := range r.picks {
		if p.Live() && wanted[p.Key] && !slices.Contains(out, p.Key) {
			out = append(out, p.Key)
		}
	}
	return out
}

func (r *rows) fill(ctx context.Context, row store.PickRow, wanted map[string]bool) error {
	has, err := r.server.InCollection(ctx, row.Collection)
	if err != nil || r.cfg.DryRun {
		return err
	}
	add := slices.DeleteFunc(r.inOrder(wanted), func(key string) bool { return slices.Contains(has, key) })
	// Before any are taken out, as Plex drops a collection that is empty.
	if len(add) > 0 {
		if err := r.server.AddToCollection(ctx, row.Collection, add); err != nil {
			return err
		}
	}
	for _, key := range has {
		if !wanted[key] {
			if err := r.server.TakeFromCollection(ctx, row.Collection, key); err != nil {
				return err
			}
		}
	}
	return nil
}
