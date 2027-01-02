---
title: Setting up Plex
description: The Plex settings that supervisarr changes for you, and the few that are up to you.
weight: 3
---

You can do all of it from Plex: find something in Discover, put it on your watchlist, watch it once it's in your library, and delete it there when you're done. With `plex.set_up: true`, supervisarr turns on these four. Set one of them to `false` to leave it out, or leave out `set_up` and turn on only those you want.

| Setting | What it changes in Plex | For |
| :--- | :--- | :--- |
| `discover` | Turns on Discover, and titles from anywhere in search | your account |
| `allow_deleting` | Allows deleting titles, with their files. It lets supervisarr remove the stream of a title you [keep](../web-interface/#keep) | the whole server |
| `turn_off_auto_trash` | Stops emptying the trash after every scan. In `stream` mode only | the whole server |
| `turn_off_analysis` | Stops chapter thumbnails, loudness analysis and extensive media analysis. In `stream` mode only | the whole server |

The last two also need `libraries.temporary`.

These are never changed unless you set them:

- `libraries` creates the libraries that have a folder and turns off what reads whole files in the temporary ones, in `stream` mode.
- `ratings` and `language` choose whose ratings your libraries show, and the language of their details.
- `hide_channels` hides the free films, shows and live channels that Plex streams itself, everywhere you use this Plex account.

With `dry_run` on, the log and **Activity** say what it would change. The server's settings are checked with your watchlist, and the account's once a day.

Plex has no way for supervisarr to do these, so they are up to you:

- **Choose what is on Home,** in each Plex app, as each keeps its own.
- **Pick your streaming services** in Discover. Plex's suggestions are from those, and you don't need to subscribe to any of them.
- **Sync your watch state and ratings,** in your Plex account's settings, for suggestions that go by what you watched. It sends your watch history to Plex, so supervisarr only tells you when it's off.

## Libraries

- **Uses your Plex libraries.** Name the libraries for watchlist titles and it finds their folders itself, or creates them if you give it the folders, so they stay apart from the ones you keep for good. Sort titles between libraries by genre, language or age rating.
- **Uses the ratings you prefer.** Set `plex.ratings` to `tmdb` and every film library in Plex shows and sorts by TMDB's ratings, as shows already do.
- **Uses the language you prefer.** Set `plex.language`, such as `en-AU`, and the Plex libraries you named in the config show their details in it, including those you had already. Others are left alone, and so are all of them if you don't set it.
- **Keeps Plex from downloading your streams.** In `stream` mode it turns off what makes Plex read whole files in the libraries for watchlist titles: preview thumbnails, and the detection of intros, credits, ads and voices. Three more, for chapter thumbnails, loudness and extensive media analysis, are for the whole server, so they are only turned off if you set `plex.turn_off_analysis`.
- **Checks the settings that streaming relies on.** In `stream` mode it turns on hard links in Radarr and Sonarr, as they would otherwise import a stream by copying, and so downloading, all of it. It warns when Plex doesn't allow deleting media, and when Plex empties its trash after every scan, which would drop every stream while your client is offline. Set `plex.allow_deleting` and `plex.turn_off_auto_trash` to have it change those.
