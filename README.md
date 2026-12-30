
<br />
<div align="center">
  <a href="https://apollogeddon.github.io/supervisarr/">
    <img src="docs/static/images/logo.svg" alt="supervisarr logo" width="96">
  </a>

  <h3 align="center">supervisarr</h3>

  <p align="center">
    Put it on your Plex watchlist. Come back when it's ready.
    <br />
    <a href="https://apollogeddon.github.io/supervisarr/docs/"><strong>Read the docs</strong></a>
    <br />
    <br />
    <a href="https://apollogeddon.github.io/supervisarr/docs/plex/">Setting up Plex</a>
    &middot;
    <a href="https://apollogeddon.github.io/supervisarr/docs/configuration/">Configuration</a>
    &middot;
    <a href="https://apollogeddon.github.io/supervisarr/docs/development/">Development</a>
  </p>
</div>

<br />

supervisarr is a Plex companion for Radarr and Sonarr. It follows your Plex watchlist, adds what is new to them, and picks a release that will actually download.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/static/images/screenshots/overview-dark.png">
  <img alt="The overview: what is ready to watch, whether the services and indexers work, and what is on its way" src="docs/static/images/screenshots/overview-light.png">
</picture>

## What it does

- **Follows your watchlist.** Add a film or show in Plex, watch it, and delete it there when you're done.
- **Picks what will download.** The best quality with enough seeders, by your own quality profiles.
- **Gets the next episodes,** and more as you watch, rather than the whole show at once.
- **Suggests what to watch** on a For You page, from what you watched and rated.
- **Swaps and keeps.** Pick another copy of what you have, or move a favourite to your permanent library and back.
- **Shows everything you have,** and fixes downloads that Radarr or Sonarr finished but couldn't add.
- **Sets Plex up for you,** with one setting.

It never deletes a film or show by itself. Only **Swap it**, **Keep it** and **Remove** delete files, and they ask first.

## Quick start

You need a Plex account, Radarr or Sonarr with a torrent client, and Docker.

1. Copy [`supervisarr.example.yaml`](supervisarr.example.yaml) to `config/supervisarr.yaml`, and set the addresses of Radarr and Sonarr.
2. Make a `data` folder that user 65532 can write to.
3. Set these variables to your [Plex token](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/), the two API keys and a password of 12 characters or more, then start it:

   ```bash
   docker run -d --name supervisarr -p 8787:8787 \
     -v ./config:/config:ro -v ./data:/data \
     -e SUPERVISARR_PLEX_TOKEN -e SUPERVISARR_RADARR_API_KEY -e SUPERVISARR_SONARR_API_KEY \
     -e SUPERVISARR_PASSWORD \
     ghcr.io/apollogeddon/supervisarr:latest
   ```

   If Radarr and Sonarr run in Docker, add `--network` and the name of the network they are on, or `http://radarr:7878` won't be found.

4. Open `http://localhost:8787`. It only logs what it would do until you set `dry_run: false`.

[Getting started](https://apollogeddon.github.io/supervisarr/docs/) goes through it in more detail.

## Licence

[GPL-3.0](LICENSE)
