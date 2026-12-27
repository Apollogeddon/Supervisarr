# supervisarr

A Plex companion for Radarr and Sonarr that decides what to fetch.

Put a film or show on your Plex watchlist and supervisarr adds it to Radarr or Sonarr and picks a release that will actually download: the best quality with enough seeders, or the most seeded one when nothing good has enough.

> **Early days.** supervisarr is new and still being built. It starts in dry-run mode, where it logs what it would do and changes nothing.

## What it does

- **Follows your watchlist.** New titles are added to Radarr and Sonarr. A title you already have is left alone.
- **Chooses by seeders as well as quality.** Radarr and Sonarr still decide what is acceptable and score it, with your own quality profiles.
- **Waits as long as you do.** A release that is newer than the delay profile for these titles allows is left until the next search, unless it scores high enough to skip the wait.
- **Works with both kinds of download client.**
  - `download` mode, for a client such as qBittorrent, stops when disk space runs low, and leaves a pack that is mostly episodes you don't need yet, unless it can choose the files.
  - `stream` mode, for a client such as [distribyted](https://github.com/Apollogeddon/distribyted), takes such a pack when single episodes have too few seeders, or first if it can choose the files, as only what you play takes space.
- **Gets the next episodes, not the whole show.** It has the next 3 ready from the last one you watched in Plex, even if that was before you added the show, and gets more as you watch. On a show's page, **Start from** picks any other episode, or the latest 3. You can also tap an episode there: it asks first, then starts from that one. **Get season** and **Get all** fetch every episode that is out, and any you deleted, without changing where you're up to. They stay with the rest of your watchlist, where **Keep** has a show for good. Set `ahead` for another number, or to 0 in `stream` mode for the whole show.
- **Takes shows as they are shared.** Single episodes, season packs and packs of several seasons all count, and a pack with enough seeders goes first when you want all of it. When you only want the next few episodes, it still takes a pack first if it can choose the files (see below): the best one that has them all, of one season or several, by quality, then score, then seeders. It then only takes single episodes while a season airs, or in its first two weeks after, when no pack has them. If it can't choose the files, it looks for each episode before settling for a pack. From a pack of several seasons it takes only the episodes you lack, and never one you deleted. When you need more of them, it has Sonarr import them from the pack you already have.
- **Takes only the files you want.** Give it your torrent client as `torrent_client` and it chooses the files in a pack: the next episodes, or one film of a collection. qBittorrent doesn't download the others, and distribyted leaves them out of its folders. As you watch, it turns on the next file and has Sonarr import that, on into the pack's later seasons, without another search. Radarr and Sonarr still find, fetch and import everything. A collection is only taken when a film has no release of its own with enough seeders.
- **Checks what it downloads.** With `torrent_client` set, it looks at a download's files as soon as the client knows them. One with a program or shortcut in it, no video, or clearly another film or other episodes is dropped before anything is imported, and the next best release taken. **Logs** says why. While the client doesn't answer it waits, and it never judges a download that you or another app started. It leaves one as it is if something was imported from it, or if the client already had it.
- **Uses your Plex libraries.** Name the libraries for watchlist titles and it finds their folders itself, or creates them if you give it the folders, so they stay apart from the ones you keep for good. Sort titles between libraries by genre, language or age rating.
- **Suggests what to watch next.** A For You page with films and shows picked from what you watched, rated and put on your watchlist. Nothing is added until you press **Stream**, unless you turn on [rows in Plex](#rows-in-plex) that have the best ones ready to play.
- **Uses the ratings you prefer.** Set `plex.ratings` to `tmdb` and every film library in Plex shows and sorts by TMDB's ratings, as shows already do.
- **Uses the language you prefer.** Set `plex.language`, such as `en-AU`, and the Plex libraries you named in the config show their details in it, including those you had already. Others are left alone, and so are all of them if you don't set it.
- **Keeps your favourites.** Press **Keep** on a title's page and it moves to your permanent library. Radarr or Sonarr then downloads it for good, the whole show and new episodes included, and goes on to a better release when one turns up. Set `keep_profile` to give these titles a quality profile of their own. A stream isn't copied: you can go on watching it until you delete it in Plex.
- **Leaves deleting to you.** It never deletes a file you have, except to put the copy you picked with **Swap** in its place, or when you turned on [rows in Plex](#rows-in-plex) and nobody played one of its suggestions for two weeks. It never fetches a title again after you delete it, in Plex or anywhere else, unless you ask for it. Taking a title off your watchlist removes it from Radarr or Sonarr and keeps its files.
- **Keeps Plex from downloading your streams.** In `stream` mode it turns off what makes Plex read whole files in the libraries for watchlist titles: preview thumbnails, and the detection of intros, credits, ads and voices. Three more, for chapter thumbnails, loudness and extensive media analysis, are for the whole server, so they are only turned off if you set `plex.turn_off_analysis`.
- **Checks the settings that streaming relies on.** In `stream` mode it turns on hard links in Radarr and Sonarr, as they would otherwise import a stream by copying, and so downloading, all of it. It warns when Plex doesn't allow deleting media, and when Plex empties its trash after every scan, which would drop every stream while your client is offline. Set `plex.turn_off_auto_trash` to have that turned off.
- **Is the only one to pick releases for your watchlist.** It turns off monitoring in Radarr and Sonarr for the titles with its tag, so neither fetches one by itself. Titles you keep, and those without the tag, are left as they are.
- **Swaps what doesn't work.** A download that makes no progress for six hours is dropped for another release (without `torrent_client`, a torrent stays in your client for you to remove), unless every download has stopped, as that is more likely your connection. For a copy that won't play, or to get a better one, press **Swap** and pick another. The one you have stays until the new one has arrived, passed the same checks and been put in place.
- **Keeps trying.** When nothing is found it searches again every six hours, or every hour for an episode that has just aired.
- **Is careful.** It removes nothing when the watchlist comes back empty, incomplete or suspiciously short. Every decision is logged with its reason.

## Status

| | |
| :--- | :--- |
| **Built, tested against real Radarr and Sonarr** | Adding and removing titles, choosing and swapping releases, both client modes, getting only the next episodes, choosing files in packs and collections, keeping titles, leaving deleted titles alone, reading how the apps are doing, dry-run |
| **Built, tested against stand-ins** | The web page |
| **Built, not yet tried with a real Plex** | Reading and adding to the watchlist, finding libraries, changing Plex's settings, suggestions and their rows (the titles are read from the real Plex, your history and libraries aren't yet) |

## What you need

- A Plex account
- Radarr, Sonarr, or both (tested with Radarr 7.1 and Sonarr 5.0), with their indexers and a torrent client set up. Packs of several seasons need Sonarr 5, and a season range in their name, such as `S01-S05`
- To choose the files in a pack: qBittorrent (tested with 5.3), or a distribyted whose qBittorrent API has `torrents/filePrio`
- Docker, or Go 1.27 to build it yourself

## Getting started

1. Copy [`supervisarr.example.yaml`](supervisarr.example.yaml) to `config/supervisarr.yaml` and set the addresses of Radarr and Sonarr. The file explains every setting.
2. Make a `data` folder that user 65532 can write to, for the database.
3. Start it. You need your [Plex token](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/), and the API keys from Settings → General in Radarr and Sonarr.

   ```bash
   docker run -d --name supervisarr \
     -v ./config:/config:ro -v ./data:/data \
     -e SUPERVISARR_PLEX_TOKEN -e SUPERVISARR_RADARR_API_KEY -e SUPERVISARR_SONARR_API_KEY \
     ghcr.io/apollogeddon/supervisarr:latest
   ```

4. Read the log. Once you are happy with what it would do, set `dry_run: false` and restart it. To try it on a few titles first, list them in `watchlist.only`: it acts on those, and goes on only logging what it would do for the rest.

To send these titles to their own download client, give that client the same tag as `watchlist.tag` in Radarr and Sonarr. If you use [rows in Plex](#rows-in-plex), give it the tag of `for_you_rows.tag` too.

To check a config file without connecting to anything, such as before you deploy it, add `-check`:

```bash
docker run --rm -v ./config:/config:ro ghcr.io/apollogeddon/supervisarr:latest -check
```

It needs no secrets, and ends with an error if there is a mistake.

`GET /healthz` on port 8787 returns 503 once the last good pass is too long ago.

## The web page

Set `SUPERVISARR_PASSWORD` (at least 12 characters) and open port 8787.

**Overview** opens with what is ready to watch, the latest first, and which episode of a show is next. Then comes what is on its way, with the time left if your client gives one, titles that haven't been found in two days, and what comes out in the next two weeks. The page updates by itself every minute.

**Needs a look** is at the top, and only there when something is in the way and you can do something about it. Each problem is one line. Open it for what it stops, what to do, and what the app said:

- **An app doesn't answer,** or turns down its key.
- **A library's folder is missing or empty** while titles should be in it. It gets ten minutes first, also after your client comes back, as a stream's folder takes a while to fill. While the client is down, a folder that only has streams is part of the client's line, as that's the cause. Any other folder keeps its own.
- **No indexer works.** Titles that wait for one aren't listed as well.
- **A disk is almost full:** less than a tenth is free, or less than 100 GB on a disk of over 1 TB. If you download, also when downloads stop, at `download.min_free_space_gb`. Folders that don't report a real size, as with streams, are left out.
- **A finished download wasn't imported.** It's only there once supervisarr and the app had time to deal with it themselves: half an hour, or over six hours for streams and for packs that were imported in part. One that **Swap** is still busy with is never listed.
- **Radarr or Sonarr reports an error,** or, if you stream, that the client removes finished downloads.

**Services** and **Indexers** come below what is ready to watch, with a mark for each app you've set up and for each indexer. **Client** is your torrent client. A tick means that it works. Indexers go by name, so one that both Radarr and Sonarr have is there once: **Off** when it's off everywhere, and **Off in Radarr** when it still works in Sonarr. Those that are off come first. That is no reason for a line under **Needs a look** while others work.

**Other checks**, at the bottom, opens a list of the rest: disks, folders, finished downloads, warnings from Radarr and Sonarr, versions, and what couldn't be checked and why. Messages about updates, RSS and automatic search are left out. **Logs** has when each problem started and ended.

supervisarr looks at both apps as often as it checks your watchlist, and again after a minute when one doesn't answer. It only reads what they know already, and never searches or tests an indexer. None of this affects `/healthz` or the API.

**Titles** lists everything from your watchlist. Filter it by where titles are up to, by films or shows, or by name. **Kept** has the titles you keep and those on your watchlist that Radarr or Sonarr already had, with one line each on where they're up to. supervisarr only shows those: it changes nothing about them, and neither the overview nor the API counts them. A show with some episodes ready and more on the way counts as both. Each title has a page of its own, which says where you're up to and shows the state of every episode. Open **Details** there for the release that was chosen, and **What happened** for what supervisarr did about it. From either you can:

- **Search now**, instead of waiting for the next search.
- **Get again**, to bring back what you deleted.
- **Swap**, on the title's own page, to pick another copy of what you have.

**Swap** searches your indexers and lists the other copies, best first by the same rules as always. The ones your rules turn down come after that with the reason, and you can still pick them. For a show it suggests replacing everything that came from the same download, and other seasons only where the new copy is better than yours. Press **Change** to replace the whole show, one season or one episode instead. It can go from a pack for each season to one pack for all of them, or the other way around, and never gets episodes you don't have.

You can go on watching the old copy until the new one is ready. Old downloads that supervisarr started are removed once nothing uses them, which needs `torrent_client` set. One stays in your torrent client when supervisarr can't tell, such as after you removed its title. If a download fails, you keep the copy you have and the page says so. You can stop a swap until it's done: what hasn't moved yet stays as it was. If there is no other copy, it can keep looking and swap when one turns up. Tick **Never pick my current copy again** if there is something wrong with the one you have.

Searching there also finds films and shows you don't have, through Radarr and Sonarr. Each has two buttons:

- **Stream** puts it on your Plex watchlist, and the next check adds it. **Undo** takes it off again. If you download rather than stream, the button says **Add**.
- **Keep** adds it to your permanent library for good, without your watchlist. It first shows how much space the title is likely to need, how much is free and how much would be left. The estimate comes from what you keep already, so it needs at least three kept films, or three complete seasons for a show. The button is there once `libraries.permanent` is set.

**Keep** on the page of a title from your watchlist shows the same figures.

**Logs** lists what supervisarr did and anything that went wrong, day by day, and follows along while it's open. New entries wait while you're reading further down. Search it, or pick one kind:

- **Decisions** are what it did with your titles, or would do in a dry run, and why, with the name of the release. A title links to its page, while Radarr or Sonarr has it. They stay for 90 days.
- **Errors**, **Warnings** and **Info** are the rest of the log. Something that goes on happening is one entry a day, with how often. The latest 1,000 are kept, in at most 2 MB beside the database, so they are still there after a restart.

Keys, passwords and magnet links are left out, and so is what follows the `?` in an address. The container's own log has every line as it was written.

### For You

Set `for_you: true` for a page of suggestions. It needs no key beyond the ones you have. Set `plex.url` as well, so that it learns from your watch history and ratings, and not only your watchlist. The rows are:

- **Shows for you** and **Films for you**, the best picks of each
- **New and popular**, for the half of it that suits you the most
- **Films to come** and **Shows to come**, for what isn't out yet and suits you, up to a year ahead
- **More like …**, for up to three favourites that enough titles are really like
- **More from …**, for up to three people who directed or starred in at least two titles you liked, directors first
- **Next in a series**, for the next film of a series you started
- **Ready to watch**, for what you have and haven't started, with your watchlist first
- **Hidden gems**, for well-rated titles that few people have seen
- **A bit different**, for well-rated titles outside your favourite genre

A row with too little to show is left out, and a title is in one row at most. Only **More from …** has more than two titles by one person.

Pick a genre at the top to see only that one. There are up to six, chosen by what you like and how much there is of it, and each has its own picks rather than what is left of the others.

Each title says why it's there, and has three buttons. **Seen it** is the eye, and **Not interested** the thumb.

- **Stream** puts it on your Plex watchlist, and supervisarr fetches it like any other. A title that is ready to watch doesn't have this button. If you download rather than stream, the button says **Add**.
- **Seen it** hides it.
- **Not interested** hides it for good, and counts against titles like it.

A title that isn't out yet says when it is. **Stream** puts it on your watchlist too, and supervisarr looks for it once it's out: a film when Radarr says it can be had at home, which can be months after cinemas, and a show from its first episode. As nobody has rated these yet, they go by what you like alone.

Suggestions start from the titles Plex lists as similar to the ones you liked or as by the same people, and from what is popular, new or coming soon on Plex. They are ranked by simple rules: how many titles you liked lead to one, then the genres and people they share, TMDB's rating, which counts for less when few people voted, and a little for how widely one is known.

- **What counts most** is what you played, more so the more of a show you watched and the more recently. Ratings in Plex say the most. Your watchlist counts for a little, and so does a title you only ticked as watched. A show you left after three episodes or fewer doesn't count.
- **What is left out** is what you've seen, have, had, or have on your watchlist, even after you delete it. So are titles with low ratings, unless several you liked lead there and the rating isn't terrible. Those from years you never watch come later. Of a series of films it suggests the first you haven't seen.
- **What changes** is that a title you don't answer for two weeks makes way for others, and one franchise or genre can't fill a row.

The page is made once a day, which takes a few minutes the first time. If Plex, Radarr or Sonarr doesn't answer, the last one stays and it's tried again within an hour. It asks Plex about titles with your Plex token, as the watchlist does. Posters come from Plex and TMDB, without your token. It learns only from the server owner's viewing.

### Rows in Plex

Set `for_you_rows.enabled: true` to have the best suggestions ready to play in Plex, in rows on your Home and in each library's Recommended. Only the server owner's Home gets them. With `dry_run` on, supervisarr lists what it would pick and fetches nothing.

| Row | Setting | Titles |
| :--- | :--- | :--- |
| **Films for you** | `films` | 10 |
| **Shows for you** | `shows` | 10 |
| **Films out now** | `films_out_now` | 0, so off |
| **Shows out now** | `shows_out_now` | 0, so off |

The last two are for what came out in the last year and a half and suits you, the best first. A film that is only in cinemas isn't picked. Plex has no list of new shows, so that row can stay short: older ones never fill it up. A title is in one row at most, and what both could have goes to the one for you, unless that leaves the other with next to nothing. In a library, the row for you comes first and what is out now right after. Move them in Plex if you like, as supervisarr only places them once.

A row can have up to 50 titles. A title leaves after two weeks unless you play it, so the rows need about a fourteenth of their titles a day to stay full. `per_day` is how many are fetched, 3 unless you change it and 20 at most:

| Rows | Titles | `per_day` to stay full |
| :--- | :--- | :--- |
| Two of 10 | 20 | 2 |
| Four of 10 | 40 | 3 |
| Two of 25 | 50 | 4 |
| Four of 25 | 100 | 8 |

A higher number fills them sooner, the emptiest first. Each title takes a search or a few, one title at a time, and an indexer may block you for too many, so go no higher than you need.

A show starts with one episode. Your watchlist always goes first, and one without a well-seeded copy is passed over for the next best. What happens to a title is up to you:

- **Play it**, or put it on your watchlist, and it's yours like any other: it leaves the row, and the next episodes of a show follow.
- **Delete it** in Plex, and it's never suggested again. If more than two go within an hour, supervisarr takes it for a fault and leaves them alone: remove those in Radarr or Sonarr too.
- **Leave it**, and after two weeks it makes way for another. It's removed with its files and its torrent.

That last one is the only time supervisarr deletes files of its own accord. Right before, it checks again that the title isn't on your watchlist, that you didn't keep or rate it, that nobody on the server played it, and that its one file is the one supervisarr fetched. If any of that is in doubt, or something doesn't answer, the title stays. Plex doesn't say when somebody else has only started a title, so one that they left halfway can go.

These titles have a tag of their own in Radarr and Sonarr, `supervisarr-picks`, and aren't counted or listed with your watchlist. Give that tag to whatever has `watchlist.tag` there: your download client, indexers and delay profile. None are fetched while they would go to another download client than your watchlist.

supervisarr only changes the collections that it made. If you have one with the same name, rename it to get the row. In `download` mode each title takes its full size on disk until it's played or removed, so you may want shorter rows. To stop, set the size of every row to 0 first and wait for the rows to empty, as supervisarr leaves everything where it is once the rows are off.

### Records

supervisarr also records how each search ended, what it grabbed and how long each title took to arrive, for a page of insights that is still to come. The records stay in its own database, for 400 days, and a dry run makes none.

Add the page to your phone's home screen and it opens like an app.

It has no HTTPS of its own, so put it behind a proxy that does if others share your network.

### The API

supervisarr answers the parts of [Seerr](https://github.com/seerr-team/seerr)'s API that make sense for one watchlist, so tools made for Seerr can use it. Set `SUPERVISARR_API_KEY` to a random key of at least 24 characters (`openssl rand -hex 32` makes one), and give them that key and supervisarr's address.

**The key can change things:** whoever has it can add to your Plex watchlist, start a search and set where events go. It can't remove or delete anything.

| Path, after `/api/v1` | What it does |
| :--- | :--- |
| `GET /status` | The version. supervisarr adds `dryRun`, `lastCheck` and `connections`, for monitoring |
| `GET /request`, `/request/{id}`, `/request/count` | What is on the watchlist, with Seerr's filters, sorting and pages |
| `POST /request` | Puts a title on your Plex watchlist, or gets one again that you deleted |
| `POST /request/{id}/retry` | Searches now |
| `GET /search`, `/movie/{id}`, `/tv/{id}` | Finds and describes titles, through Radarr and Sonarr |
| `GET /issue`, `/issue/{id}`, `/issue/count` | Titles that haven't been found in two days |
| `GET /discover/watchlist`, `/user`, `/user/{id}`, `/auth/me` | The watchlist and its one user |
| `GET` and `POST /settings/notifications/webhook` | Where events go |

| Seerr calls it | It counts titles that are |
| :--- | :--- |
| Pending | still being looked for |
| Processing | on their way |
| Approved | on their way, or not out yet |
| Available, completed | ready to watch |
| Open issues | still not found after two days |

Good to know:

- Answers about your titles can be a minute old.
- A dry run refuses requests, and so does a title that `watchlist.only` leaves out.
- A request is always for a whole show, whichever seasons were asked for.
- A show can only be asked for after a search has found it, as Sonarr can't look one up by its TMDB ID.
- Shows have no poster in the API, as Seerr's posters come from TMDB and Sonarr's don't.
- The rest of Seerr's API isn't there: approving, declining and deleting requests, discovering titles, and every other setting, which belongs in the config file.

#### Homepage and Home Assistant

Homepage's `seerr` widget and Home Assistant's Seerr integration both work with it.

Home Assistant can also hear when a title is ready to watch, or stuck for two days, as the `available` and `failed` events of its Seerr integration. Set `home_assistant.url` to its address as supervisarr reaches it, then reload the integration. Events only ever go to that address. Each is sent once per title, and one that can't be delivered within a day is dropped. Without the setting, Home Assistant logs an error at start that it couldn't register its webhook, and its counts still work.

## Development

Every task runs through the pinned [Task](https://taskfile.dev):

```bash
go tool -modfile=.forgego/task/go.mod task lint type test
```

`task test:integration` runs supervisarr against real Radarr and Sonarr servers. It downloads both, about 230 MB, and needs Linux on x86-64.

`go run ./cmd/supervisarr -config supervisarr.yaml -once` runs a single pass.

## Licence

[GPL-3.0](LICENSE)
