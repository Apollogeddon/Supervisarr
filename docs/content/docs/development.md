---
title: Development
description: Build supervisarr from source, run its tests, and work on this site.
weight: 8
---

supervisarr is written in Go. Every task runs through [Task](https://taskfile.dev), which the project pins along with its other tools, so nothing
needs installing beyond Go 1.27:

```bash
go tool -modfile=.forgego/task/go.mod task lint type test
```

`task test:integration` runs supervisarr against real Radarr and Sonarr servers. It downloads both, about 230 MB, and needs
Linux on x86-64. `task test:clients` runs the API against the library that Home Assistant uses, and needs Python 3.13.

To run a single pass with a config file of your own:

```bash
go run ./cmd/supervisarr -config supervisarr.yaml -once
```

## This site

The site is in `docs/`, a module of its own. From there, this serves it with live reload:

```bash
go tool -modfile=.forgego/task/go.mod task dev
```

The screenshots show an invented library. Add both a light and a dark one of each.
