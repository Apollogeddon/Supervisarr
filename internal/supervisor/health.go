package supervisor

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Apollogeddon/supervisarr/internal/arr"
	"github.com/Apollogeddon/supervisarr/internal/config"
	"github.com/Apollogeddon/supervisarr/internal/logs"
	"github.com/Apollogeddon/supervisarr/internal/store"
)

// An app that answers can still be of no use. Its health is looked at apart from the passes, so that
// neither holds up or fails the other, and from what the app knows already: nothing here has it
// search or test an indexer.

const (
	// healthTimeout is how long one question may take, as on a disk that has to wake up.
	healthTimeout = 20 * time.Second
	// settling is how long a folder may be gone or empty. After a restart, a torrent client takes a
	// while to have its folder back with everything in it.
	settling = 10 * time.Minute
	// A disk is low when less than one part in lowPart is free, or less than lowMost if that's
	// smaller: a tenth of a big disk is still room for many seasons.
	lowPart = 10
	lowMost = 100e9
	// sameDisk is how much the free space of one disk may differ between two answers.
	sameDisk = 256 << 20
)

// The checks, by what they are called when one can't be made.
const (
	checkIndexers  = "indexers"
	checkMessages  = "health messages"
	checkDisks     = "disk space"
	checkFolders   = "folders"
	checkDownloads = "downloads"
)

// Health is what Radarr and Sonarr know about how things are. What both say is in it once.
type Health struct {
	At        time.Time // zero before the first look
	Indexers  []Indexer
	NoIndexer []NoIndexer
	Messages  []Message // errors first
	Disks     []Disk    // the least room first
	NoSize    []string  // folders that don't say how much room they have, or make it up
	Folders   []Folder
	Refused   []Refused
	Unknown   []Unknown
}

// Indexer is one that can be searched. Off is the apps that have switched it off after failures, and
// Since when that was first seen. The apps don't say when they try it again.
type Indexer struct {
	Name      string
	Apps, Off []string
	Since     time.Time
	key       string // its name and address, as two can share either
}

// NoIndexer is an app without a single indexer that works. None is set when it never had one.
type NoIndexer struct {
	App  string
	None bool
}

// Message is what an app says is wrong with it.
type Message struct {
	Apps   []string
	Source string
	Error  bool // rather than a warning
	Chosen bool // it's how the app is set up, which supervisarr does fine with
	Text   string
}

// Disk is a disk with libraries on it.
type Disk struct {
	Folders     []string
	Free, Total int64
	Low         bool
}

// Folder is a library's folder that isn't as it should be. Titles is how many have files in it.
type Folder struct {
	App, Path string
	Missing   bool // rather than empty
	Titles    int
	Since     time.Time
	Settling  bool // too soon to call it a problem
}

// Refused is a finished download that needs a person to import it. ID is 0 unless it's of a title
// that supervisarr manages.
type Refused struct {
	App, Kind   string
	ID          int
	Title, Name string // Title is "" when the app can't tell
	Reasons     []string

	key  string
	wait time.Duration // how long it may take before it needs anyone
}

// Unknown is what an app didn't say.
type Unknown struct {
	App    string
	Checks []string
	Err    error
}

// Searchable reports whether an app may have an indexer that works.
func (h Health) Searchable(app string) bool {
	return !slices.ContainsFunc(h.NoIndexer, func(n NoIndexer) bool { return n.App == app })
}

// Known reports whether every app answered a check.
func (h Health) Known(check string) bool {
	return !slices.ContainsFunc(h.Unknown, func(u Unknown) bool { return slices.Contains(u.Checks, check) })
}

// WatchHealth keeps looking at how things are until ctx is done.
func (s *Supervisor) WatchHealth(ctx context.Context) {
	c := s.newCheckup()
	tick := time.NewTicker(s.cfg.Interval)
	defer tick.Stop()
	for {
		c.look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// checkup is what is remembered between looks.
type checkup struct {
	*Supervisor
	// since is when each thing was first seen, by check, app and what it's about.
	since map[string]time.Time
	// logged is the problems that the log has the start of.
	logged map[string]trouble
	// The torrent client: whether it was down, and when it was last back.
	down bool
	back time.Time
}

func (s *Supervisor) newCheckup() *checkup {
	return &checkup{Supervisor: s, since: map[string]time.Time{}, logged: map[string]trouble{}}
}

// source is an app to ask.
type source struct {
	name, kind string
	*arr.Client
	shelved func(context.Context) ([]arr.Shelved, error)
}

// answers is what an app said, with an error for what it didn't.
type answers struct {
	source
	messages                             []arr.Message
	indexers                             []arr.Indexer
	folders                              []arr.Folder
	disks                                []arr.Disk
	titles                               []arr.Shelved
	refusals                             []arr.Refusal
	tag                                  int
	empty                                map[string]bool // by the path of a folder
	messagesErr, indexersErr, foldersErr error
	disksErr, titlesErr, refusalsErr     error
	emptyErr                             error
}

// ask puts every question at once, so that a slow one holds nothing up but itself.
func ask(ctx context.Context, from source, tag string) *answers {
	a := &answers{source: from, empty: map[string]bool{}}
	var wg sync.WaitGroup
	question := func(do func(context.Context)) {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, healthTimeout)
			defer cancel()
			do(ctx)
		})
	}
	question(func(ctx context.Context) { a.messages, a.messagesErr = from.Messages(ctx) })
	question(func(ctx context.Context) { a.indexers, a.indexersErr = from.Indexers(ctx) })
	question(func(ctx context.Context) { a.folders, a.foldersErr = from.Folders(ctx) })
	question(func(ctx context.Context) { a.disks, a.disksErr = from.Disks(ctx) })
	question(func(ctx context.Context) { a.titles, a.titlesErr = from.shelved(ctx) })
	question(func(ctx context.Context) {
		if a.refusals, a.refusalsErr = from.Refusals(ctx); a.refusalsErr == nil {
			a.tag, a.refusalsErr = from.Tag(ctx, tag)
		}
	})
	wg.Wait()
	var mu sync.Mutex
	for _, f := range a.folders {
		if !f.Accessible || a.titlesIn(f.Path) == 0 {
			continue
		}
		question(func(ctx context.Context) {
			empty, err := from.IsEmpty(ctx, f.Path)
			mu.Lock()
			defer mu.Unlock()
			if a.empty[f.Path] = empty && err == nil; err != nil {
				a.emptyErr = err
			}
		})
	}
	wg.Wait()
	return a
}

// titlesIn returns how many titles have files in a root folder.
func (a *answers) titlesIn(root string) int {
	n := 0
	for _, t := range a.titles {
		if t.HasFiles() && t.In(root) {
			n++
		}
	}
	return n
}

func (c *checkup) look(ctx context.Context) {
	var from []source
	if c.radarr != nil {
		from = append(from, source{"Radarr", kindFilm, &c.radarr.Client, c.radarr.Shelved})
	}
	if c.sonarr != nil {
		from = append(from, source{"Sonarr", kindShow, &c.sonarr.Client, c.sonarr.Shelved})
	}
	said := make([]*answers, len(from))
	var wg sync.WaitGroup
	for i := range from {
		wg.Go(func() { said[i] = ask(ctx, from[i], c.cfg.Watchlist.Tag) })
	}
	wg.Go(func() { c.meetClient(ctx) })
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	h := c.examine(ctx, said)
	c.report(h)
	c.mu.Lock()
	c.health = h
	c.mu.Unlock()
}

// meetClient notes when the torrent client is back.
func (c *checkup) meetClient(ctx context.Context) {
	if c.torrents == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	_, err := c.torrents.Version(ctx)
	if c.down && err == nil {
		c.back = c.now()
	}
	c.down = err != nil
}

// examine makes one picture of what the apps said.
func (c *checkup) examine(ctx context.Context, said []*answers) Health {
	h := Health{At: c.now()}
	was := c.since
	c.since = map[string]time.Time{}
	swaps, err := c.store.Replacing(ctx)
	for _, a := range said {
		c.examineIndexers(&h, a)
		c.examineFolders(&h, a, swaps)
		c.examineDisks(&h, a)
		if err := cmp.Or(a.refusalsErr, a.titlesErr, err); err != nil {
			h.unknown(a.name, checkDownloads, err)
		} else {
			c.examineDownloads(ctx, &h, a, waitedFor(swaps))
		}
		c.examineMessages(&h, a)
	}
	// What an app didn't say this time isn't over.
	for key, at := range was {
		check, rest, _ := strings.Cut(key, "\n")
		app, _, _ := strings.Cut(rest, "\n")
		if slices.ContainsFunc(h.Unknown, func(u Unknown) bool { return u.App == app && slices.Contains(u.Checks, check) }) {
			c.since[key] = at
			continue
		}
		if _, still := c.since[key]; still {
			c.since[key] = at
		}
	}
	c.settle(&h)
	slices.SortStableFunc(h.Messages, func(a, b Message) int { return cmp.Compare(rankOf(a.Error), rankOf(b.Error)) })
	slices.SortStableFunc(h.Disks, func(a, b Disk) int { return cmp.Compare(a.Free, b.Free) })
	return h
}

func rankOf(first bool) int {
	if first {
		return 0
	}
	return 1
}

// see notes that something is there, for examine to find out since when.
func (c *checkup) see(check, app, what string) {
	c.since[check+"\n"+app+"\n"+what] = c.now()
}

func (c *checkup) seen(check, app, what string) time.Time {
	return c.since[check+"\n"+app+"\n"+what]
}

// unknown notes that a check couldn't be made. An app that is down has all of them in one place.
func (h *Health) unknown(app, check string, err error) {
	for i, u := range h.Unknown {
		if u.App == app && u.Err.Error() == err.Error() {
			h.Unknown[i].Checks = append(h.Unknown[i].Checks, check)
			return
		}
	}
	h.Unknown = append(h.Unknown, Unknown{app, []string{check}, err})
}

func (c *checkup) examineIndexers(h *Health, a *answers) {
	if err := cmp.Or(a.indexersErr, a.messagesErr); err != nil {
		h.unknown(a.name, checkIndexers, err)
		return
	}
	off := a.switchedOff()
	total, working := 0, 0
	for _, i := range a.indexers {
		if !i.CanSearch() {
			continue
		}
		total++
		key := strings.ToLower(i.Name + "\n" + i.Address)
		at := slices.IndexFunc(h.Indexers, func(o Indexer) bool { return o.key == key })
		if at < 0 {
			at = len(h.Indexers)
			h.Indexers = append(h.Indexers, Indexer{Name: i.Name, key: key})
		}
		one := &h.Indexers[at]
		one.Apps = append(one.Apps, a.name)
		if slices.Contains(off, i.Name) {
			one.Off = append(one.Off, a.name)
			c.see(checkIndexers, a.name, key)
		} else {
			working++
		}
	}
	if working == 0 {
		h.NoIndexer = append(h.NoIndexer, NoIndexer{a.name, total == 0})
	}
}

// switchedOff returns the names of the indexers that the app has switched off.
func (a *answers) switchedOff() []string {
	var off []string
	for _, m := range a.messages {
		names, _ := m.SwitchedOff(a.indexers)
		off = append(off, names...)
	}
	return off
}

func (c *checkup) examineFolders(h *Health, a *answers, swaps map[string]store.Replacing) {
	if err := cmp.Or(a.foldersErr, a.titlesErr, a.emptyErr); err != nil {
		h.unknown(a.name, checkFolders, err)
	}
	for _, f := range a.folders {
		if !f.Accessible || a.empty[f.Path] && !a.replacingAll(f.Path, swaps) {
			h.Folders = append(h.Folders, Folder{App: a.name, Path: f.Path, Missing: !f.Accessible, Titles: a.titlesIn(f.Path)})
			c.see(checkFolders, a.name, f.Path)
		}
	}
}

// replacingAll reports whether every title in a root folder is having its file replaced right now, which
// the app does by deleting the old one first. That can leave the folder empty for a moment.
func (a *answers) replacingAll(root string, swaps map[string]store.Replacing) bool {
	busy := map[int]bool{}
	for _, r := range swaps {
		if r.Kind == a.kind && slices.ContainsFunc(r.Parts, store.Part.Importing) {
			busy[r.ID] = true
		}
	}
	return !slices.ContainsFunc(a.titles, func(t arr.Shelved) bool { return t.HasFiles() && t.In(root) && !busy[t.ID] })
}

func (c *checkup) examineDisks(h *Health, a *answers) {
	if a.foldersErr != nil {
		h.unknown(a.name, checkDisks, a.foldersErr)
		return
	}
	unknown := false
	for _, f := range a.folders {
		if !f.Accessible {
			continue // which is a problem of its own
		}
		if f.Total == nil && a.disksErr != nil {
			unknown = true
			continue
		}
		free, total := a.room(f)
		// A mount that isn't a disk can say anything: nothing at all, or a lot with none of it in use.
		if total <= 0 || free >= total {
			if !slices.Contains(h.NoSize, f.Path) {
				h.NoSize = append(h.NoSize, f.Path)
			}
			continue
		}
		at := slices.IndexFunc(h.Disks, func(d Disk) bool { return d.Total == total && max(d.Free-free, free-d.Free) <= sameDisk })
		if at < 0 {
			h.Disks = append(h.Disks, Disk{Folders: []string{f.Path}, Free: free, Total: total})
		} else if !slices.Contains(h.Disks[at].Folders, f.Path) {
			h.Disks[at].Folders = append(h.Disks[at].Folders, f.Path)
		}
	}
	if unknown {
		h.unknown(a.name, checkDisks, a.disksErr)
	}
}

// room returns the free space and size of a folder's disk. Radarr only says how big its mounts are.
// One of those is the folder's if it's above it with as much free: not every mount is listed.
func (a *answers) room(f arr.Folder) (free, total int64) {
	if f.FreeSpace == nil {
		return 0, 0
	}
	free = *f.FreeSpace
	if f.Total != nil {
		return free, *f.Total
	}
	longest := 0
	for _, d := range a.disks {
		under := strings.HasPrefix(strings.TrimRight(f.Path, "/")+"/", strings.TrimRight(d.Path, "/")+"/")
		if under && len(d.Path) > longest && max(d.Free-free, free-d.Free) <= sameDisk {
			longest, total = len(d.Path), d.Total
		}
	}
	return free, total
}

func (c *checkup) examineDownloads(ctx context.Context, h *Health, a *answers, swapping map[string]bool) {
	for _, d := range a.refusals {
		if swapping[strings.ToLower(d.Hash)] {
			continue // the swap imports it itself, or drops it. Its time only starts once that is over
		}
		r := Refused{App: a.name, Kind: a.kind, Name: d.Name, key: d.Hash, wait: longPass}
		for _, why := range d.Reasons() {
			r.Reasons = append(r.Reasons, logs.Redact(why))
		}
		at := slices.IndexFunc(a.titles, func(t arr.Shelved) bool { return t.ID == cmp.Or(d.Movie, d.Series) })
		if at >= 0 {
			t := a.titles[at]
			r.Title = t.Title
			if managed(t.Tags, a.tag) {
				r.ID, r.wait = t.ID, c.patience(c.forTitle(ctx, a.kind, t.Details), a.kind, t.ID, d.Hash)
			}
		}
		c.see(checkDownloads, a.name, d.Hash)
		h.Refused = append(h.Refused, r)
	}
}

// patience is how long a refused download is left to whatever else deals with it: the app, which goes
// on trying, and the passes, which swap streams and clear packs that did their work. Only what is
// still there after that needs a person.
func (c *checkup) patience(ctx context.Context, kind string, id int, hash string) time.Duration {
	wait := longPass
	if c.dry(ctx) {
		return wait
	}
	if c.cfg.Watchlist.Mode == config.Stream {
		wait += c.cfg.Releases.StalledAfter
	}
	if kind == kindShow {
		if partly, err := c.sonarr.Imported(ctx, id, hash); err != nil || partly {
			wait = max(wait, retryAfter+longPass)
		}
	}
	return wait
}

// news is the checks that are about updating the app.
var news = []string{"UpdateCheck", "ReleaseBranchCheck", "AppDataLocationCheck"}

func (c *checkup) examineMessages(h *Health, a *answers) {
	if a.messagesErr != nil {
		h.unknown(a.name, checkMessages, a.messagesErr)
		return
	}
	for _, m := range a.messages {
		if m.Type != "warning" && m.Type != "error" || slices.Contains(news, m.Source) || c.covered(h, a, m) {
			continue
		}
		text := logs.Redact(m.Text)
		at := slices.IndexFunc(h.Messages, func(o Message) bool { return o.Source == m.Source && o.Text == text })
		if at < 0 {
			// What is left of these is about the app fetching by itself, which supervisarr does for it.
			chosen := m.Source == "IndexerRssCheck" || m.Source == "IndexerSearchCheck"
			h.Messages = append(h.Messages, Message{Source: m.Source, Error: m.Type == "error", Chosen: chosen, Text: text})
			at = len(h.Messages) - 1
		}
		h.Messages[at].Apps = append(h.Messages[at].Apps, a.name)
	}
}

// covered reports whether another check says what a message does.
func (c *checkup) covered(h *Health, a *answers, m arr.Message) bool {
	anyOff := func(does func(arr.Indexer) bool) bool {
		return len(a.switchedOff()) > 0 && slices.ContainsFunc(a.indexers, does)
	}
	switch m.Source {
	case "IndexerStatusCheck", "IndexerLongTermStatusCheck":
		_, ok := m.SwitchedOff(a.indexers)
		return ok
	case "IndexerRssCheck":
		return anyOff(func(i arr.Indexer) bool { return i.RSS })
	case "IndexerSearchCheck":
		return !h.Searchable(a.name) || anyOff(func(i arr.Indexer) bool { return i.Automatic })
	case "RootFolderCheck":
		return slices.ContainsFunc(a.folders, func(f arr.Folder) bool { return strings.Contains(m.Text, strings.TrimRight(f.Path, "/")) })
	case "DownloadClientCheck", "DownloadClientStatusCheck":
		return c.down
	}
	return false
}

// settle leaves out what isn't a problem yet, now that it's known since when things are there.
func (c *checkup) settle(h *Health) {
	for i := range h.Indexers {
		one := &h.Indexers[i]
		for _, app := range one.Off {
			if at := c.seen(checkIndexers, app, one.key); one.Since.IsZero() || at.Before(one.Since) {
				one.Since = at
			}
		}
	}
	for i := range h.Folders {
		f := &h.Folders[i]
		f.Since = c.seen(checkFolders, f.App, f.Path)
		from := f.Since
		if c.back.After(from) {
			from = c.back
		}
		f.Settling = h.At.Sub(from) < settling
	}
	h.Refused = slices.DeleteFunc(h.Refused, func(r Refused) bool { return h.At.Sub(c.seen(checkDownloads, r.App, r.key)) < r.wait })
	for i := range h.Disks {
		d := &h.Disks[i]
		d.Low = d.Free < c.lowAt(*d)
	}
}

// lowAt is how much free space counts as low.
func (c *checkup) lowAt(d Disk) int64 {
	low := min(float64(d.Total)/lowPart, lowMost)
	if c.cfg.Watchlist.Mode == config.Download {
		low = max(low, c.cfg.Download.MinFreeSpaceGB*1e9) // when downloads stop
	}
	if _, was := c.logged[d.key()]; was {
		low *= 1.1 // or it would come and go around the limit
	}
	return int64(low)
}

func (d Disk) key() string { return checkDisks + "\n" + strings.Join(d.Folders, "\n") }

// trouble is a problem as the log has it.
type trouble struct {
	check, start, end string
	about             []any
	details           []any // only worth saying at the start
}

func (c *checkup) troubles(h Health) map[string]trouble {
	out := map[string]trouble{}
	for _, f := range h.Folders {
		if f.Settling {
			continue
		}
		start := "a library's folder is empty, and shouldn't be"
		if f.Missing {
			start = "a library's folder is missing"
		}
		out[checkFolders+"\n"+f.App+"\n"+f.Path] = trouble{checkFolders, start, "a library's folder is back", []any{"app", f.App, "folder", f.Path}, []any{"titles", f.Titles}}
	}
	for _, n := range h.NoIndexer {
		out["none\n"+n.App] = trouble{checkIndexers, "no indexer is working, so nothing can be found", "an indexer is working again", []any{"app", n.App}, nil}
	}
	for _, i := range h.Indexers {
		if len(i.Off) > 0 {
			out[checkIndexers+"\n"+i.key] = trouble{checkIndexers, "an indexer is switched off after failures", "an indexer is back on", []any{"indexer", i.Name}, []any{"app", strings.Join(i.Off, ", ")}}
		}
	}
	for _, d := range h.Disks {
		if d.Low {
			out[d.key()] = trouble{checkDisks, "a disk is low on space", "a disk has enough space again", []any{"folders", strings.Join(d.Folders, ", ")}, []any{"free_gb", int(float64(d.Free) / 1e9)}}
		}
	}
	for _, m := range h.Messages {
		if m.Chosen {
			continue
		}
		apps := strings.Join(m.Apps, ", ")
		out[checkMessages+"\n"+apps+"\n"+m.Source] = trouble{checkMessages, "an app reports a problem", "an app no longer reports a problem", []any{"app", apps, "check", m.Source}, []any{"message", m.Text}}
	}
	for _, r := range h.Refused {
		out[checkDownloads+"\n"+r.App+"\n"+r.key] = trouble{checkDownloads, "a finished download can't be imported", "a download that couldn't be imported is dealt with", []any{"app", r.App, "download", r.Name}, []any{"reason", strings.Join(r.Reasons, " ")}}
	}
	for _, u := range h.Unknown {
		out["unknown\n"+u.App] = trouble{"", "could not check how an app is doing", "an app says how it's doing again", []any{"app", u.App}, []any{"missing", strings.Join(u.Checks, ", "), "err", logs.Redact(u.Err.Error())}}
	}
	return out
}

// report logs what started and what is over.
func (c *checkup) report(h Health) {
	now := c.troubles(h)
	for _, key := range slices.Sorted(maps.Keys(now)) {
		if _, told := c.logged[key]; !told {
			c.log.Warn(now[key].start, slices.Concat(now[key].about, now[key].details)...)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(c.logged)) {
		was := c.logged[key]
		if _, still := now[key]; still {
			continue
		}
		if !h.Known(was.check) {
			now[key] = was // nobody said that it's over
			continue
		}
		c.log.Info(was.end, was.about...)
	}
	c.logged = now
}
