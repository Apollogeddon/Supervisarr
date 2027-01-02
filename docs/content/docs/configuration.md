---
title: Configuration
description: Every setting in the config file, with its default.
weight: 6
---

supervisarr reads `/config/supervisarr.yaml`, or the file that `-config` names. The secrets can come from the environment, which wins
over the file. [`supervisarr.example.yaml`](https://github.com/Apollogeddon/supervisarr/blob/main/supervisarr.example.yaml)
has most settings with a comment, and the rest are below. Most of those that the file leaves out can be changed on the [Setup](../web-interface/#setup) page. What the file sets is locked there.

To check a file without connecting to anything, add `-check`. It needs no secrets, and ends with an error if there is a mistake.

```bash
docker run --rm -v ./config:/config:ro ghcr.io/apollogeddon/supervisarr:latest -check
```

## Secrets

| Variable | In the file | What it is |
| :--- | :--- | :--- |
| `SUPERVISARR_PLEX_TOKEN` | `plex.token` | Your Plex token. Required |
| `SUPERVISARR_RADARR_API_KEY` | `radarr.api_key` | Radarr's API key |
| `SUPERVISARR_SONARR_API_KEY` | `sonarr.api_key` | Sonarr's API key |
| `SUPERVISARR_PROWLARR_API_KEY` | `prowlarr.api_key` | Prowlarr's API key. Only with [`prowlarr`](#indexers) |
| `SUPERVISARR_PASSWORD` | `web.password` | Turns on the web page. At least 12 characters |
| `SUPERVISARR_API_KEY` | `web.api_key` | Turns on [the API](../integration/). At least 24 characters |
| `SUPERVISARR_TORRENT_USERNAME`, `SUPERVISARR_TORRENT_PASSWORD` | `torrent.username`, `torrent.password` | The torrent client's login, if it has one |

## General

| Setting | Default | What it does |
| :--- | :--- | :--- |
| `dry_run` | `true` | Logs what would happen and changes nothing. `SUPERVISARR_DRY_RUN` sets it too |
| `interval` | `5m` | How often to check the watchlist, `1m` or more |
| `data_dir` | `/data` | Where the database goes |
| `listen` | `:8787` | The address of the web page, the API and the health check |
| `web.setup` | `change` | Whether the [Setup](../web-interface/#setup) page can change what this file leaves out. With `view` it only shows the settings, and this file has all of them |
| `for_you.enabled` | `false` | Turns on [For You](../for-you/). `for_you: true` does too. Needs `SUPERVISARR_PASSWORD` |
| `for_you.liked_after` | `6` | How many episodes you watch of a show once you like it, or half of it if that is fewer |
| `for_you.dropped_after_days` | `60` | A show that you left for this long after up to three episodes, and under half of it, counts as dropped. Never with `0` |
| `better_copies` | `false` | Lists the downloads and streams that have a [better copy](../web-interface/#better-copies). Needs `SUPERVISARR_PASSWORD` |
| `better_copies_gain` | `50` | How many more points a better copy needs to be listed, or twice that when a download would take twice the space |
| `languages.audio` | | The [languages](../web-interface/#languages) you want to listen to, such as `[original, English]` |
| `languages.subtitles` | | The languages you want to read, such as `[English]` |
| `apps` | | [Sets Radarr and Sonarr up](#setting-up-radarr-and-sonarr) |
| `prowlarr` | | Looks after the [indexers](#indexers) |
| `quality` | | Sets the [quality rules](#quality-rules) in Radarr and Sonarr |

## Radarr and Sonarr

Both `radarr` and `sonarr` have these. Leave one out to do without films or shows.

| Setting | Default | What it does |
| :--- | :--- | :--- |
| `url` | | Its address |
| `quality_profile` | the first one | The profile for titles from the watchlist |
| `root_folder` | the first one | Where they go, if you don't use `libraries` |
| `keep_profile` | the same | The profile for titles you press **Keep it** on |

## Torrent client

Set `torrent.url` to have supervisarr choose the files in a pack, check what it downloads and remove what it swapped.
It works with qBittorrent, and with others that have its API.

Set `torrent.save_folder` to keep the copy you're streaming when you press **Keep it**, instead of downloading another. It's off without it.
Your torrent client saves the files there, and Radarr or Sonarr import them into your permanent library. What the folder needs:

- **The same path** in your torrent client, Radarr and Sonarr, and all three can use it.
- **The same disk and mount** as your permanent libraries, with hard links on. Otherwise each file takes its space twice.
- **To be allowed,** if your client has a setting for which folders it may save to.

Set `torrent.stream_folder` if your client downloads everything until it's told to stream a torrent, by moving it to the folder it streams from. Radarr and Sonarr then need only that one client, without a tag. It's off without it, and you don't need it for qBittorrent or for a client that streams by itself.

- **What is moved:** each torrent for a title you're streaming, right after it's grabbed, and in the next pass if that was missed. It can have finished downloading by then, as long as Radarr or Sonarr hasn't imported it.
- **What isn't:** torrents for titles you download or keep, and any that supervisarr isn't sure of. The log says why.
- **The folder:** a full path that isn't in `save_folder`, or the other way round. Radarr and Sonarr need to see it under the same path as the client does.
- **With `save_folder`** too, **Keep it** has the client download the copy you're streaming. Set both if you use one client.

If the client can't move a torrent, it's tried again and goes on as a download meanwhile. With `dry_run` on, the log says what would be moved.

One client is enough. If Radarr or Sonarr send the titles you keep to another one, supervisarr leaves those torrents to you: swapping and turning **Keep it** off still work, but the old torrent stays there until you remove it.

## Plex and libraries

| Setting | Default | What it does |
| :--- | :--- | :--- |
| `plex.url` | | Your Plex server. Needed for `libraries`, and for suggestions from what you watched |
| `plex.set_up` | `false` | Turns on `discover`, `allow_deleting`, `turn_off_auto_trash` and `turn_off_analysis`. See [Setting up Plex](../plex/) |
| `plex.hide_channels` | `false` | Hides the free films, shows and live channels that Plex streams itself |
| `plex.ratings` | | Whose ratings film libraries show: `tmdb`, `imdb` or `rotten_tomatoes` |
| `plex.language` | | The language of the details, such as `en-AU`. Its country is also the one whose content ratings the web page shows |
| `libraries.temporary` | | The libraries for titles from the watchlist |
| `libraries.permanent` | | The libraries for titles you press **Keep it** on |

Each library has a `name` and a `type`, `movies` or `shows`. With a `folder` it's created if Plex doesn't have it. A `match`
by `genre`, `language` or `rating` sorts titles between them, and the first that fits wins, so leave the last one of each type without:

```yaml
libraries:
  permanent:
    - name: Anime
      type: shows
      match: { genre: anime }
    - name: TV Shows
      type: shows
```

## Watchlist and releases

| Setting | Default | What it does |
| :--- | :--- | :--- |
| `watchlist.mode` | `download` | `download` or `stream`. See [How it picks](../how-it-picks/#downloading-or-streaming) |
| `watchlist.tag` | `supervisarr` | Marks the titles it manages. It leaves others alone, unless you ask for something on their page or turn on `watchlist.follow` |
| `watchlist.only` | | Acts on these titles alone, and only logs the rest |
| `watchlist.follow` | `off` | Whether Radarr and Sonarr [go on with your downloads](../how-it-picks/#following-your-downloads) while they're on the watchlist: `off`, `preview`, which only logs what it would do, or `on` |
| `releases.min_seeders` | `10` | The best release with this many seeders wins, or the most seeded if none has |
| `releases.stalled_after` | `6h` | Swaps a download after this long without progress, `1h` or more. Never with `0` |
| `releases.search_gap` | `30s` | The least time between two searches, up to `1m` |
| `releases.retry_after` | `6h` | When to search again for what wasn't found, `1h` or more |
| `releases.retry_new` | `1h` | The same for an episode of the past two days, `15m` or more |
| `download.ahead` | `3` | Episodes to have ready, in `download` mode, `1` or more |
| `download.min_free_space_gb` | `50` | Stops fetching below this, in `download` mode |
| `stream.ahead` | `3` | Episodes to have ready, in `stream` mode. `0` gets the whole show |

## Setting up Radarr and Sonarr

With `apps`, supervisarr sets up the parts of Radarr and Sonarr that it relies on, so you don't have to in each. It's off by default.

1. Start with `manage: preview`. The [Setup](../web-interface/#setup) page then lists what would change, and nothing does.
2. Set `manage: on`. What's changed in the apps later is put back within the hour.

It adds the folders of your [libraries](#plex-and-libraries), your [torrent client](#torrent-client) and Plex to both. One that's there already is kept, with its name. A torrent client or Plex server that you added for something else is left alone: if there's only one at another address, supervisarr says so rather than adding a second. Nothing is ever taken away, and files that you have keep their names.

| Setting under `apps` | What it does |
| --- | --- |
| `manage` | `off`, `preview` or `on` |
| `new_releases` | How often they read what's new on the indexers, from `10m` to `2h`. `0` turns it off |
| `block_programs` | With `true`, a download with a program in it fails |
| `max_size_gb` | The largest release that they take. `0` is no limit |
| `film_delay_days` | How many days after a film is out Radarr starts to look for it |
| `burned_in_subtitles` | With `true`, Radarr takes films whose subtitles are part of the picture |
| `region` | Whose dates and age ratings they show: `AU`, `CA`, `GB`, `IE`, `NZ` or `US` |
| `names.film`, `names.film_folder` | What new films and their folders are called, such as `{Movie Title} ({Release Year})` |
| `names.episode`, `names.show_folder`, `names.season_folder`, `names.specials_folder` | The same for shows, such as `S{season:00}E{episode:00}`, `{Series Title}`, `Season {season:00}` and `Specials` |

What you leave out stays as it is. The names take the same parts as in Radarr and Sonarr. With a name for films or episodes, renaming is turned on.

Downloads are filed under `radarr` and `sonarr` in a torrent client that's added. Set `torrent.radarr_category` and `torrent.sonarr_category` for others.

## Indexers

With `prowlarr`, supervisarr links [Prowlarr](https://prowlarr.com) to Radarr and Sonarr and looks after its indexers. You can add them on the [Indexers](../web-interface/#indexers) page or list them here. What you add on the page is a preview until you press **Set up**.

```yaml
prowlarr:
  url: http://prowlarr:9696
  manage: preview # then on
  solver: http://flaresolverr:8191
  indexers:
    - { name: Example One, definition: exampleone, for: anime }
    - { name: Example Two, definition: exampletwo, for: not_anime, solver: true }
    - { name: Example Two packs, definition: exampletwo, for: not_anime, searches: packs, priority: 24 }
```

| Setting under `prowlarr` | What it does |
| --- | --- |
| `url` | Where Prowlarr is. Radarr and Sonarr must reach it there too |
| `manage` | `off`, `preview` or `on` |
| `solver` | FlareSolverr, or one that works like it, at the address that Prowlarr sees |
| `solver_timeout` | How long that may take, from `1s` to `3m` |
| `indexers` | All that supervisarr looks after. One that you take out is turned off in Prowlarr, and those you added there yourself are left alone |

| Setting of an indexer | What it does |
| --- | --- |
| `name` | What it's called in Prowlarr |
| `definition` | Which site it is: the name of its definition in Prowlarr. It defaults to `name` |
| `address` | Which of the site's addresses to use |
| `for` | `everything`, `anime` or `not_anime`. Radarr and Sonarr then tag each title as one or the other, with `anime` and `general`. If you use those tags for something else, rename yours first |
| `searches` | `all`, or `packs` for one that's only searched when supervisarr looks for a season or you swap or pick |
| `solver` | `true` for a site that checks for robots |
| `priority` | From 1, the first, to 50. The usual is 25 |
| `off` | `true` turns it off |
| `settings` | Any other setting that the site has in Prowlarr, by its name in Prowlarr's API |

Sites that need an account are added in Prowlarr itself, so that your login stays there.

supervisarr also checks that each indexer in Radarr and Sonarr searches its own site, as Prowlarr can mix up their addresses when several change at once.

## Quality rules

Radarr and Sonarr choose releases by their quality profiles, custom formats and scores. With `quality`, you write those once and supervisarr sets them in both. It's off by default.

1. Start with `manage: preview`. The [Quality rules](../web-interface/#quality-rules) page then shows what would change, and nothing does.
2. Set `manage: on` once that looks right. supervisarr checks every hour, and puts back what was changed in the apps. When a password or key in the configuration changes, the apps get the new one.

What you leave out stays as it is in the apps. So do custom formats and profiles that you don't list, and nothing is ever deleted there. If another tool sets the same things, stop it from doing so first, or the two will undo each other.

| Setting under `quality` | What it does |
| :--- | :--- |
| `manage` | `off`, `preview` or `on` |
| `upgrades` | Whether the apps replace files with better ones by themselves |
| `stop_at` | The score that is good enough to stop looking |
| `least` | The lowest score that is taken at all |
| `score_repacks` | Judges a repack by its score, rather than always taking it |
| `stay_deleted` | Stops the apps from looking for what you delete |
| `wait` | How long a new release waits for a better one. One that scores `stop_at` doesn't wait |
| `stream_wait` | The same, for titles with `watchlist.tag` |
| `radarr` and `sonarr` | The `profiles` and `sizes` of each, as they don't have the same qualities |
| `formats` | The custom formats, with their score in every profile above |

A profile has the qualities in `equal`, which the score decides between, and those in `better`, which each beat the ones before. Those in `leave` are never fetched, and never replaced if you have them.

A format can have `title`, `group` and `languages`, each one value or a list. A release needs one match for each that is there, and none for `not_title`, `not_group` and `not_languages`. Titles and groups are regular expressions. The [example file](https://github.com/Apollogeddon/supervisarr/blob/main/supervisarr.example.yaml) shows a few.
