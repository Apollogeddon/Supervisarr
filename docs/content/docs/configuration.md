---
title: Configuration
weight: 6
---

supervisarr reads `/config/supervisarr.yaml`, or the file that `-config` names. The secrets can come from the environment, which wins
over the file. [`supervisarr.example.yaml`](https://github.com/Apollogeddon/supervisarr/blob/main/supervisarr.example.yaml)
has every setting with a comment.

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
| `SUPERVISARR_PASSWORD` | `web.password` | Turns on the web page. At least 12 characters |
| `SUPERVISARR_API_KEY` | `web.api_key` | Turns on [the API](../integration/). At least 24 characters |
| `SUPERVISARR_TORRENT_USERNAME`, `SUPERVISARR_TORRENT_PASSWORD` | `torrent_client.username`, `torrent_client.password` | The torrent client's login, if it has one |
| `SUPERVISARR_PERMANENT_TORRENT_USERNAME`, `SUPERVISARR_PERMANENT_TORRENT_PASSWORD` | `permanent_torrent_client.username`, `permanent_torrent_client.password` | The same, for the client of the titles you keep |

## General

| Setting | Default | What it does |
| :--- | :--- | :--- |
| `dry_run` | `true` | Logs what would happen and changes nothing. `SUPERVISARR_DRY_RUN` sets it too |
| `interval` | `5m` | How often to check the watchlist |
| `data_dir` | `/data` | Where the database goes |
| `listen` | `:8787` | The address of the web page, the API and the health check |
| `for_you` | `false` | Turns on [For You](../for-you/) |
| `better_copies` | `false` | Lists the downloads and streams that have a [better copy](../web-interface/#better-copies) |
| `home_assistant.url` | | Where Home Assistant hears that a title is ready or stuck |

## Radarr and Sonarr

Both `radarr` and `sonarr` have these. Leave one out to do without films or shows.

| Setting | Default | What it does |
| :--- | :--- | :--- |
| `url` | | Its address |
| `quality_profile` | the first one | The profile for titles from the watchlist |
| `root_folder` | the first one | Where they go, if you don't use `libraries` |
| `keep_profile` | the same | The profile for titles you press **Keep** on |

## Torrent client

Set `torrent_client.url` to have supervisarr choose the files in a pack, check what it downloads and remove what it swapped.
It works with qBittorrent, and with others that have its API.

If the titles you keep come from another client, set `permanent_torrent_client.url` too. supervisarr then removes a download there once you've swapped it for another copy, or turned **Keep** off. With one client for everything, leave it out.

## Plex and libraries

| Setting | Default | What it does |
| :--- | :--- | :--- |
| `plex.url` | | Your Plex server. Needed for `libraries`, and for suggestions from what you watched |
| `plex.set_up` | `false` | Turns on `discover`, `allow_deleting`, `turn_off_auto_trash` and `turn_off_analysis`. See [Setting up Plex](../plex/) |
| `plex.hide_channels` | `false` | Hides the free films, shows and live channels that Plex streams itself |
| `plex.ratings` | | Whose ratings film libraries show: `tmdb`, `imdb` or `rotten_tomatoes` |
| `plex.language` | | The language of the details, such as `en-AU` |
| `libraries.temporary` | | The libraries for titles from the watchlist |
| `libraries.permanent` | | The libraries for titles you press **Keep** on |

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
| `watchlist.tag` | `supervisarr` | Marks the titles it manages. It never touches one without it |
| `watchlist.only` | | Acts on these titles alone, and only logs the rest |
| `watchlist.follow` | `off` | Whether Radarr and Sonarr [go on with your downloads](../how-it-picks/#following-your-downloads) while they're on the watchlist: `off`, `preview`, which only logs what it would do, or `on` |
| `releases.min_seeders` | `10` | The best release with this many seeders wins, or the most seeded if none has |
| `releases.stalled_after` | `6h` | Swaps a download after this long without progress. Never with `0` |
| `releases.search_gap` | `30s` | The least time between two searches |
| `download.ahead` | `3` | Episodes to have ready, in `download` mode |
| `download.min_free_space_gb` | `50` | Stops fetching below this, in `download` mode |
| `stream.ahead` | `3` | Episodes to have ready, in `stream` mode. `0` gets the whole show |
