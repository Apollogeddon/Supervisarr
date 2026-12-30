---
title: Integration
description: Connect Home Assistant and other tools made for Seerr, and check that supervisarr is healthy.
weight: 7
---

## Seerr's API

supervisarr answers the parts of [Seerr](https://github.com/seerr-team/seerr)'s API that make sense for one watchlist, so tools made for Seerr can use it. Set `SUPERVISARR_API_KEY` to a random key of at least 24 characters (`openssl rand -hex 32` makes one), and give them that key and supervisarr's address.

**The key can change things:** whoever has it can add to your Plex watchlist, start a search and set where events go. It can't remove or delete anything.

| Path, after `/api/v1` | What it does |
| :--- | :--- |
| `GET /status` | The version. supervisarr adds `dryRun`, `lastCheck` and `connections`, for monitoring |
| `GET /request`, `/request/{id}`, `/request/count` | What is on the watchlist, with Seerr's filters, sorting and pages |
| `POST /request` | Puts a title on your Plex watchlist, or gets one again that you deleted |
| `POST /request/{id}/retry` | Searches now |
| `DELETE /request/{id}`, `/media/{id}` | Takes a title off your Plex watchlist. Its files stay |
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
- Deleting a request answers the same when the title was off the watchlist already. The next check then stops getting anything new for it. Without files, it leaves Radarr or Sonarr. To delete the files as well, first use **Remove** on [the web page](../web-interface/).
- A request is always for a whole show, whichever seasons were asked for.
- A show can only be asked for after a search has found it, as Sonarr can't look one up by its TMDB ID.
- Shows have no poster in the API, as Seerr's posters come from TMDB and Sonarr's don't.
- The rest of Seerr's API isn't there: approving and declining requests, deleting files, discovering titles, and every other setting, which belongs in the config file.

## Home Assistant

Home Assistant's Seerr integration works with it.

Home Assistant can also hear when a title is ready to watch, or stuck for two days, as the `available` and `failed` events of its Seerr integration. Set `home_assistant.url` to its address as supervisarr reaches it, then reload the integration. Events only ever go to that address. Each is sent once per title, and one that can't be delivered within a day is dropped. Without the setting, Home Assistant logs an error at start that it couldn't register its webhook, and its counts still work.

## Health check

`GET /healthz` on port 8787 needs no login. It returns 503 once the last good pass is too long ago. The image checks it for Docker by itself, with `supervisarr -healthcheck`.
