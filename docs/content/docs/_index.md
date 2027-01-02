---
title: Getting started
description: Install supervisarr with Docker, connect it to Plex, Radarr and Sonarr, and see what it would do first.
weight: 1
---

supervisarr is a Plex companion for Radarr and Sonarr. Put a film or show on your Plex watchlist, and
it adds the title and picks a release that will actually download.

{{< screenshot name="overview" alt="The overview: what is ready to watch, whether the services and indexers work, and what is on its way" >}}

## What you need

- A Plex account.
- Radarr 6 or later, Sonarr 4 or later, or both, with their indexers and a torrent client set up. Packs of
  several seasons need Sonarr 5. A service on the overview is marked when its version is one that supervisarr isn't tested with.
- Docker, or a binary from the [releases page](https://github.com/Apollogeddon/supervisarr/releases).

## 1. Write the config file

Make `config/supervisarr.yaml` with the addresses of Radarr and Sonarr. This is enough to start with:

```yaml
radarr:
  url: http://radarr:7878
sonarr:
  url: http://sonarr:8989
```

You can change most of the rest in the browser, on the [Setup](web-interface/#setup) page.
[`supervisarr.example.yaml`](https://github.com/Apollogeddon/supervisarr/blob/main/supervisarr.example.yaml) explains the settings. Copy only
those that you want to keep in the file, as Setup can't change what the file sets.

Make a `data` folder that user 65532 can write to, for the database.

## 2. Start it

You need your [Plex token](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/),
the API keys from **Settings → General** in Radarr and Sonarr, and a password of at least 12 characters for
the web page. Put each in the environment variable of its name, then run:

```bash
docker run -d --name supervisarr -p 8787:8787 \
  -v ./config:/config:ro -v ./data:/data \
  -e SUPERVISARR_PLEX_TOKEN -e SUPERVISARR_RADARR_API_KEY -e SUPERVISARR_SONARR_API_KEY \
  -e SUPERVISARR_PASSWORD \
  ghcr.io/apollogeddon/supervisarr:latest
```

Radarr and Sonarr have to be reachable at the addresses in the config file. If they run in Docker too, add `--network` and
the name of the network they are on, or `http://radarr:7878` won't be found.

## 3. See what it would do, then let it

{{< callout type="info" >}}
It starts with `dry_run` on: it logs what it would do, and changes nothing.
{{< /callout >}}

Open `http://localhost:8787` and read **Activity**. Once you're happy with it, open **Setup** and set **Acts on** to
**Every title**. If the config file sets `dry_run`, change it to `false` there and restart supervisarr.

To try it on a few titles first, list them in `watchlist.only`. It acts on those, and only logs what it would do for
the rest.

## Next

- [Set up Plex](plex/), so that you can do all of it from there.
- [How it picks](how-it-picks/) says what it does with your titles, and what it leaves alone.
- [Configuration](configuration/) has every setting.
