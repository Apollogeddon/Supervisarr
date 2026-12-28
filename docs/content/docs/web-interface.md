---
title: The web page
weight: 4
---

Set `SUPERVISARR_PASSWORD` (at least 12 characters) and open port 8787.

## Overview

{{< screenshot name="overview" alt="The overview" >}}

**Overview** opens with what is ready to watch, the latest first, and which episode of a show is next. Then comes what is on its way, with the time left if your client gives one, titles that haven't been found in two days, and what comes out in the next two weeks. The page updates by itself every minute.

**Needs a look** is at the top, and only there when something is in the way and you can do something about it. Each problem is one line. Open it for what it stops, what to do, and what the app said:

- **An app doesn't answer,** or turns down its key.
- **A library's folder is missing or empty** while titles should be in it. It gets ten minutes first, also after your client comes back, as a stream's folder takes a while to fill. While the client is down, a folder that only has streams is part of the client's line, as that's the cause. Any other folder keeps its own.
- **No indexer works.** Titles that wait for one aren't listed as well.
- **A disk is almost full:** less than a tenth is free, or less than 100 GB on a disk of over 1 TB. If you download, also when downloads stop, at `download.min_free_space_gb`. Folders that don't report a real size, as with streams, are left out.
- **A finished download couldn't be added.** Press **Fix** next to it. It's only there once supervisarr and the app had time to deal with it themselves: half an hour, or over six hours for streams and for packs that were imported in part. One that **Swap** is still busy with is never listed.
- **Radarr or Sonarr reports an error,** or, if you stream, that the client removes finished downloads.

**Services** and **Indexers** come below what is ready to watch, with a mark for each app you've set up and for each indexer. **Torrent** is your torrent client. A tick means that it works. Indexers go by name, so one that both Radarr and Sonarr have is there once: **Off** when it's off everywhere, and **Off in Radarr** when it still works in Sonarr. Those that are off come first. That is no reason for a line under **Needs a look** while others work.

**Other checks**, at the bottom, opens a list of the rest: disks, folders, finished downloads, warnings from Radarr and Sonarr, versions, and what couldn't be checked and why. Messages about updates, RSS and automatic search are left out. **Logs** has when each problem started and ended.

supervisarr looks at both apps as often as it checks your watchlist, and again after a minute when one doesn't answer. It only reads what they know already, and never searches or tests an indexer. None of this affects `/healthz` or the API.

## Titles

{{< screenshot name="titles" alt="Titles, with those on their way first" >}}

**Titles** has everything you have, in two sections. A title is only ever in one of them:

- **Streaming** is what supervisarr manages from your watchlist. If you download rather than stream, it's called **Watchlist**.
- **Downloads** is your permanent library: what you keep, and what Radarr or Sonarr already had, with its quality and size. What only Plex has comes last, to look at only.

Search and filter both by where titles are up to, by films or shows, or by name. A show with some episodes ready and more on the way counts as both. Radarr and Sonarr look after your downloads themselves, and neither the overview nor the API counts them.

{{< screenshot name="show" alt="A show's page, with where you're up to and every episode" >}}

Each title has a page of its own, which says where you're up to and shows the state of every episode. Open **Details** there for the release that was chosen, and **What happened** for what supervisarr did about it. From either you can:

- **Search now**, instead of waiting for the next search.
- **Get again**, to bring back what you deleted. For a title you keep it's **Get missing episodes**, or **Look for it now** for a film, and Sonarr or Radarr does the looking.
- **Swap**, on the title's own page, to pick another copy of what you have.

Those are for titles from your watchlist. Every button says what it will do and asks first, except for **Undo**.

## Downloads

The page of a title you download has every episode too, and lists what is on its way. **Cancel** stops a download and removes it from your torrent client.

{{< screenshot name="fix" alt="Matching the files of a download to episodes" >}}

**Fix** is there when a download has finished, but Radarr or Sonarr can't tell what is in it. It's in **Titles**, on the title's page and under **Needs a look**, for any title that Radarr or Sonarr has. If they can't tell which title it is, pick that first. Then there are three ways out:

- **Match the files.** supervisarr suggests which file is which episode. Change what's wrong and add them. Files for episodes that you have already are matched too, and take the place of the old ones, so leave out any that you'd rather keep. The download goes on seeding.
- **Try another copy.** It lists other copies, as **Swap** does. The faulty download is only removed once the new one is on its way. If there is none, it can keep looking.
- **Remove the download.** Nothing else is searched for.

Radarr or Sonarr may get the same copy again after the last two. Tick **Never pick this copy again** to stop that.

## Choose seasons

**Choose seasons** is on the page of a show in **Downloads**. Tick the seasons that Sonarr should download, and **New episodes** for those still to come and later seasons. A season you tick is searched for at once. Unticking one deletes nothing, and downloads that are on their way go on until you cancel them.

## Swap

{{< screenshot name="swap" alt="Picking another copy of a film, best first" >}}

**Swap** searches your indexers and lists the other copies, best first by the same rules as always. The ones your rules turn down come after that with the reason, and you can still pick them. For a show it suggests replacing everything that came from the same download, and other seasons only where the new copy is better than yours. Press **Change** to replace the whole show, one season or one episode instead. It can go from a pack for each season to one pack for all of them, or the other way around, and never gets episodes you don't have.

You can go on watching the old copy until the new one is ready. Old downloads that supervisarr started are removed once nothing uses them, which needs `torrent_client` set. One stays in your torrent client when supervisarr can't tell, such as after you removed its title. If a download fails, you keep the copy you have and the page says so. You can stop a swap until it's done: what hasn't moved yet stays as it was. If there is no other copy, it can keep looking and swap when one turns up. Tick **Never pick my current copy again** if there is something wrong with the one you have.

It works the same for the titles you keep. Radarr or Sonarr then leaves the copy you picked alone, even if it finds one that it likes better, and still gets new episodes. If the new copy turns out to be broken and the old one is gone, the app looks for another by itself. There has to be room for both copies until the new one is in place. If those titles have a torrent client of their own, set [`permanent_torrent_client`](../configuration/) to have the old download removed.

A download of a title you keep that is slow or stuck has **Try another copy** next to it. The one that is on its way is removed once the new one has been sent to your client.

## Keep

The heart is filled on the page of a title that is in your permanent library, or on its way there. If you stream your titles, press it again to stream this one instead. It asks first, and says how much space that frees.

- **Nothing is there for good yet:** the title stays the stream that it was, and its download is called off.
- **You have it on disk:** supervisarr looks for a stream of everything you have, by the same rules as always. It then puts the title on your Plex watchlist, gets the stream, and deletes the files on disk only once that is in place. If there is no good stream, or it doesn't work, everything goes back to how it was and the page says why.

The page shows how far it is. Press **Keep** meanwhile to have it stay after all, until the old files are being deleted. Episodes you deleted or never had aren't fetched, unless you ask for them.

It waits for you to deal with a few things first: a download of the title that is still on its way, a swap, and specials, which can't be streamed. A show is streamed as a whole, not by season. The old download is removed from your torrent client when supervisarr or your apps started it, which needs `torrent_client` or [`permanent_torrent_client`](../configuration/) set. Until it's gone, the space may not be free yet. A recycle bin in Radarr or Sonarr holds on to the files too.

## Better copies

With `better_copies: true`, **See better copies** in **Titles** lists the seasons and films, downloads and streams, that your indexers have something better for, the biggest improvement first. It shows the quality, score and size of both, and how much space swapping all the downloads would take. Nothing is downloaded or replaced until you press **Swap** and pick a copy.

- **It goes by the app's own rules.** What already meets the cutoff of its quality profile isn't searched for.
- **A season counts only when every episode gets better,** so one good pack doesn't replace episodes that are better than it.
- **It takes its time.** It searches once every five minutes, so that indexers don't block you, and a large library can take a few days. Each is looked at again after a month, or once its files change.
- **An indexer that was down gets another chance.** What was compared or added without it can have missed a better copy. It's compared again once the indexer is back, after a day at the soonest.
- **Downloads go first.** Streams started with the best copy there was, so they come after. Seasons before the one you're up to aren't compared.
- **Can't be sure** has downloads that Radarr or Sonarr don't know the release of, such as ones you renamed. Their score is often too low, so check before you swap.

## Find something new

Searching in **Titles** also finds films and shows you don't have, through Radarr and Sonarr. Each has two buttons:

- **Stream** puts it on your Plex watchlist, and the next check adds it. **Undo** takes it off again. If you download rather than stream, the button says **Add**.
- **Keep** adds it to your permanent library for good, without your watchlist. It first shows how much space the title is likely to need, how much is free and how much would be left. The estimate comes from what you keep already, so it needs at least three kept films, or three complete seasons for a show. The button is there once `libraries.permanent` is set.

**Keep** on the page of a title from your watchlist shows the same figures.

## Logs

{{< screenshot name="logs" alt="The log, with what was decided and why" >}}

**Logs** lists what supervisarr did and anything that went wrong, day by day, and follows along while it's open. New entries wait while you're reading further down. Search it, or pick one kind:

- **Decisions** are what it did with your titles, or would do in a dry run, and why, with the name of the release. A title links to its page, while Radarr or Sonarr has it. They stay for 90 days.
- **Errors**, **Warnings** and **Info** are the rest of the log. Something that goes on happening is one entry a day, with how often. The latest 1,000 are kept, in at most 2 MB beside the database, so they are still there after a restart.

Keys, passwords and magnet links are left out, and so is what follows the `?` in an address. The container's own log has every line as it was written.

## On a phone

{{< screenshot name="mobile" alt="The overview and For You on a phone" >}}

Add the page to your phone's home screen and it opens like an app.

It has no HTTPS of its own, so put it behind a proxy that does if others share your network.

## Records

supervisarr also records how each search ended, what it grabbed and how long each title took to arrive, for a page of insights that is still to come. The records stay in its own database, for 400 days, and a dry run makes none.
