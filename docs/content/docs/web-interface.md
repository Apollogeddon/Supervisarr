---
title: The web page
description: What every page and button of the web page does.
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
- **A finished download couldn't be added.** Press **Fix it** next to it. It's only there once supervisarr and the app had time to deal with it themselves: half an hour, or over six hours for streams and for packs that were imported in part. One that a swap is still busy with is never listed.
- **Radarr or Sonarr reports an error,** or, if you stream, that the client removes finished downloads.

**Services** and **Indexers** come below what is ready to watch, with a mark for each app you've set up and for each indexer. **Torrent** is your torrent client, and Prowlarr is there if you've set it up. A tick means that it works. Indexers go by name, so one that both Radarr and Sonarr have is there once: **Off** when it's off everywhere, and **Off in Radarr** when it still works in Sonarr. Those that are off come first. That is no reason for a line under **Needs a look** while others work.

**Services** has the version of each app but Plex, and marks one that supervisarr isn't tested with. **Storage and downloads** has the disks, folders, finished downloads and messages from Radarr and Sonarr. Messages about updates, RSS and automatic search are left out. **Activity** has when each problem started and ended, what the messages say, and why something couldn't be checked.

supervisarr looks at both apps as often as it checks your watchlist, and again after a minute when one doesn't answer. It only reads what they know already, and never searches or tests an indexer. None of this affects `/healthz` or the API.

## Titles

{{< screenshot name="titles" alt="Titles, with what needs you or is ready to watch first" >}}

**Titles** opens on what is going on. **Needs you** has every title with a warning. Besides that, a title is on the first of the other shelves that fits, and an empty one isn't there:

- **Needs you** says what is wrong with each title, the most urgent first: a download that Radarr or Sonarr can't tell what is in, then **Might not play**, then what is missing, then a language that isn't there. **Fix it** opens the download or the title.
- **Up next** is what to watch: streams that are ready, and shows you keep and watched some of in the last month.
- **On its way** is being downloaded or searched for.
- **Finished** has films you've watched, and shows where you've watched the latest episode that is out, streams and downloads. They stay until you delete them. A show comes back to **Up next** or **On its way** with its next episode.

**Library** has every title as a poster, those on the shelves above too. A mark at the top right says what is unusual, such as an eye once you have watched it all. A warning takes its place.

On every poster is a bookmark, which is filled when the title is on your Plex watchlist. Press it to [add it or take it off](#watchlist). A triangle at the top right is a warning: hold the pointer over it for what is wrong, such as a language that is missing, or **Might not play** when Radarr or Sonarr still finds no picture or sound in a file a day after it came. Neither notices a video that is cut short. A stream that you've watched no longer warns that it might not play. The title's page has the same warnings in words. An episode with something wrong is orange there, and pressing it says what. When every episode lacks a language, only the words say so.

The row at the top has each of your libraries by its name in `libraries.temporary` and `libraries.permanent`, once there is something in it. Picking another one closes a list that you opened with **See all**. A title goes by the folder it's in, and one in none of them is only under **All**. The mark at the left of a poster says whether it's streamed or on disk. If you download rather than stream, it says **From the watchlist** or **Kept**.

Search looks through everything. **Filter** picks by genre, by state, and by where it is, and what is on can be taken off under the search box. A show with some episodes ready and more on the way counts as both. The posters can be in order of name, genre, score, when they were added or size, which is only known for what you keep. The score is TMDB's, or IMDb's when it has none. A show that isn't in Plex yet has the one from Sonarr. Who a title is suitable for goes by the country of your Plex library.

What only Plex has is there to look at only. Radarr and Sonarr look after what you keep themselves, and neither the overview nor the API counts it.

{{< screenshot name="show" alt="A show's page, with where you're up to and every episode" >}}

Each title has a page of its own. The steps at the top show how far it is: on your watchlist, being found, ready, and which episode of a show you're up to. Below them is the state of every episode, with a tick on what you've watched. The one or two buttons you're most likely to want are at the top, and **More** has the rest. A filled button is what the title waits for. Open **What happened** for the release that was chosen and what supervisarr did about the title. On its page you can:

- **Search**, instead of waiting for the next search.
- **Restore**, to bring back what you deleted. For a title you keep it's **Get all**, or **Search** for a film, and Sonarr or Radarr does the looking.
- **Watched**, to mark all of a show, one season or everything up to an episode as watched, or a film. It deletes nothing and ticks it in Plex too, and what is marked isn't fetched again. Tap an episode to mark only that one, or everything before it as well. Once you've watched it all, **Unwatch** is there instead. What you deleted stays deleted.
- **Swap it**, under **More** on the title's own page, to pick another copy of what you have. It's at the top when there is little else to do.
- **Pick it**, to choose a copy yourself when a title is still being looked for. It's also on each episode that waits.

To do something with several episodes, press **Select** beside **Episodes**. Then press episodes in any season, or tick a season for all of it, and choose **Watched** or **Remove** in the bar at the bottom.

Titles you keep have most of these too. Every button says what it will do and asks first, except for **Undo**.

## Watchlist

**Watchlist** on a title's page is filled when the title is on your Plex watchlist, as is the bookmark on its poster. Press it to add the title or take it off. It never deletes anything, and says first what changes:

- **A stream** you take off gets no new episodes. Its files and its page stay, so you can still watch it or remove it. Put it back and it goes on from there.
- **A title you keep** gets missing episodes, new ones or better copies only while it's on the list, if [`watchlist.follow`](../configuration/) is on.
- **A title without files** isn't looked for any more, and leaves Radarr or Sonarr.

## Remove

**Remove**, under **More**, deletes files. Tick all of them or some of the seasons, and it says how much goes before you press **Remove**. For single episodes, use **Select**. It never changes your watchlist, and what you remove isn't fetched again unless you ask for it.

- **The files** are deleted by Radarr or Sonarr. If it has a recycling bin, they go there first. A file with several episodes goes as a whole.
- **The downloads** go too, if they were grabbed for the title and nothing else uses them. After removing part of a pack, some of the space may only be free once the rest goes. The pack of a streamed show stays while the show is on your watchlist, as later episodes may come from it.

To clear a title completely, turn [**Watchlist**](#watchlist) off and remove all of its files. It then leaves Radarr or Sonarr too. The order doesn't matter. When another title's folder is inside, only the files go.

If Radarr or Sonarr is busy or doesn't answer, the page says **Being removed** and the next check finishes it. The title isn't suggested again, but you can add it again from a search or your watchlist whenever you like.

## Downloads

The page of a title you download has every episode too, and lists what is on its way. **Waiting at 40%** means that the download stands still while something plays, if your client puts streams first. It goes on by itself. **Stop it** ends a download and removes it from your torrent client.

{{< screenshot name="fix" alt="Matching the files of a download to episodes" >}}

**Fix it** is there when a download has finished, but Radarr or Sonarr can't tell what is in it. It's in **Titles**, on the title's page and under **Needs a look**, for any title that Radarr or Sonarr has. If they can't tell which title it is, pick that first. Then there are three ways out:

- **Match the files.** supervisarr suggests which file is which episode, and asks only about those it can't tell. Open **matched** to check the others, change what's wrong and add them. Files for episodes that you have already are matched too, and take the place of the old ones, so leave out any that you'd rather keep. The download goes on seeding.
- **Swap it.** This lists other copies, as [Swap](#swap) does. The faulty download is only removed once the new one is on its way. If there is none, it can keep looking.
- **Discard.** This deletes the download's files. Nothing else is searched for.

Radarr or Sonarr may get the same copy again after the last two. Tick **Never use this copy again** to stop that.

## Seasons

**Seasons** is on the page of a show you download. Tick the seasons that Sonarr should download, and **New episodes** for those still to come and later seasons. A season you tick is searched for in the next few minutes. Unticking one deletes nothing, and downloads that are on their way go on until you stop them.

## Pick

**Pick it** is for a title, or a part of one, that has no file and no download. It lists everything your indexers have, also what your rules turn down and why, and gets the one you choose. Packs come first, then single episodes. **Separate episodes** gets a copy for each, and **Change** beside an episode lists the others for it. Press **Change** at the top to pick for one season or one episode.

If the copy you picked doesn't work, the page says so and the normal search goes on.

## Swap

{{< screenshot name="swap" alt="Picking another copy of a film, best first" >}}

**Swap it** searches your indexers and lists the other copies, best first by the same rules as always. The first is ticked as the **Best match** if it's better than yours. If none is, it says so and leaves the choice to you. The ones your rules turn down come after that with the reason, and you can still pick them. For a show it suggests replacing everything that came from the same download, or the whole season if that download isn't known any more, and other seasons only where the new copy is better than yours. Press **Change** to replace the whole show, one season or one episode instead. It can go from a pack for each season to one pack for all of them, or the other way around, and never gets episodes you don't have.

An indexer that keeps failing is paused for a while, and a search goes without it. The list then says which one is paused and when to try again. Once it's back, press **Refresh**, or open **Swap it** again, to search for its copies too.

You can go on watching the old copy until the new one is ready. Old downloads that supervisarr started are removed once nothing uses them, which needs `torrent` set. One stays in your torrent client when supervisarr can't tell, such as after you removed its title. If a download fails, you keep the copy you have and the page says so. You can stop a swap until it's done: what hasn't moved yet stays as it was. If there is no other copy, it can keep looking and swap when one turns up. Tick **Never use this copy again** if there is something wrong with the one you have.

It works the same for the titles you keep. Radarr or Sonarr then leaves the copy you picked alone, even if it finds one that it likes better, and still gets new episodes. If the new copy turns out to be broken and the old one is gone, the app looks for another by itself. There has to be room for both copies until the new one is in place.

A download of a title you keep that is slow or stuck has **Swap it** next to it. The one that is on its way is removed once the new one has been sent to your client.

## Keep

Press **Keep it** on a title you stream to have it for good. The stream stays until your copy is in place, and then supervisarr removes it: Plex deletes its files, and its torrent goes from your client once nothing uses it. A show's streams go one torrent at a time, each once you have a copy of every episode that is from it. While someone is watching one, it stays. Plex has to [allow deleting](../plex/) for this, or the streams stay there until you delete them yourself.

The heart is filled on the page of a title that is in your permanent library, or on its way there. If you stream your titles, press it again to stream this one instead. It asks first, and says how much space that frees.

- **Nothing is there for good yet:** the title stays the stream that it was, and its download is called off.
- **You have it on disk:** supervisarr looks for a stream of everything you have, by the same rules as always. It then puts the title on your Plex watchlist, gets the stream, and deletes the files on disk only once that is in place. The empty folder goes too, and Plex forgets the old files if they are the only ones that it misses in that library. If there is no good stream, or it doesn't work, everything goes back to how it was and the page says why, such as too few people sharing it.

The page shows how far it is. Press **Keep it** meanwhile to have it stay after all, until the old files are being deleted. Episodes you deleted or never had aren't fetched, unless you ask for them.

It waits for you to deal with a few things first: a download of the title that is still on its way, a swap, and specials, which can't be streamed. A show is streamed as a whole, not by season. The old download is removed from your torrent client when supervisarr or your apps started it, and it's in the client you set as [`torrent`](../configuration/). Until it's gone, the space may not be free yet. A recycle bin in Radarr or Sonarr holds on to the files too.

### Keep the copy you're streaming

With [`torrent.save_folder`](../configuration/#torrent-client) set, keeping a title you're streaming saves the copy you have. It has to be good enough for your `keep_profile`: an allowed quality, at or above its cutoff and its custom format score. The page shows how much is saved, and you can go on watching. Press **Keep it** again before it's done to stop.

- **Films:** if your copy isn't good enough, or can't be saved, another one is downloaded as usual and the page says why.
- **No space:** if your copy doesn't fit with 1 GiB to spare, nothing is saved or downloaded. It stays a stream and the page says so.
- **Shows:** the episodes you have that are good enough are saved, and Sonarr gets the rest and new ones as they air. Episodes you deleted stay deleted. Sonarr then doesn't take a pack of their season, only its other episodes one by one. If none can be saved, it downloads the show without those.

## Better copies

{{< screenshot name="better-copies" alt="Better copies, with your copy beside the new one" >}}

With `better_copies: true`, **Better copies** in **Titles** lists the seasons and films, downloads and streams, that your indexers have something better for, the biggest improvement first. Your copy is beside the new one, with an arrow up where the quality or the source is better, and the space it takes on top. Below them is how many more points your rules give it, for the average episode, and the name of the release. Nothing is downloaded or replaced until you press **Swap it** and pick a copy. When your scores or languages change, what the last searches found is compared again. Other changes to your quality rules take new searches.

- **It goes by the app's own rules.** What already meets the cutoff of its quality profile isn't searched for.
- **A season counts only when every episode gets better,** so one good pack doesn't replace episodes that are better than it.
- **A pack of several seasons is one suggestion,** for all the seasons it has, and next to the size of all of them. It's left out when a season has a better copy of its own.
- **It has to be worth it.** A copy needs [`better_copies_gain`](../configuration/) more points, and a download that takes twice the space needs twice as many. One of a better quality in your profile is always listed.
- **Adds a language** has copies that are only there for audio you lack, and can have fewer points.
- **It takes its time.** It searches once every five minutes, so that indexers don't block you, and a large library can take a few days. Each is looked at again after a month, or once its files change.
- **An indexer that was down gets another chance.** What was compared or added without it can have missed a better copy. It's compared again once the indexer is back, after a day at the soonest.
- **Downloads go first.** Streams started with the best copy there was, so they come after. Seasons before the one you're up to aren't compared.
- **It keeps the names of releases.** Radarr and Sonarr rate a file by the name of its release, and sometimes lose it. supervisarr gives it back from their own history, a few titles at a time, and compares a title again once it's rated in another way.
- **Can't be sure** has downloads that Radarr or Sonarr don't know the release of, such as ones you renamed. supervisarr may rate them too low, so look at both before you swap. One by the same group and of the same size is taken for the copy you have.

## Languages

Set `languages.audio` and `languages.subtitles` to the languages you want, such as `[original, English]`. `original` is the one that a title was made in.

- **On a title:** what you can listen to and read, by season where that differs, and a mark for a language it lacks.
- **In Swap and Better copies:** what a copy adds or loses. Copies that lack a language you want go last, and of those with the same quality the ones that have it go first. **Better copies** also lists a copy of the same quality that adds audio you lack.

It only suggests. Nothing is downloaded, swapped or turned down because of a language.

What a title has comes from Radarr and Sonarr, which read it in the video file. They don't open every stream, and then nothing is said unless the name of the release tells. They don't list subtitles that are in a file of their own. What another copy has comes from its name, which can leave things out, so check **May lose** before you swap.

## Setup

{{< screenshot name="setup" alt="Setup, with a lock on what the config file sets" >}}

**Setup** shows the settings you're most likely to change, and changes those that your [config file](../configuration/) doesn't set. **Save it** has supervisarr start again with them at once, and you stay logged in.

- **The config file wins.** What it sets has a lock here. Take a setting out of the file to change it on the page.
- **What you change here is saved** as `settings.yaml` in the data folder, in the form of the config file. If some of it no longer goes with the config file, the rest still counts, and the page says so.
- **To keep every setting in the file,** set `web.setup: view`. The page then only shows them, and anything saved here before isn't used.
- **Some settings are only in the file:** addresses, keys, folders, libraries, quality profiles and quality rules, `watchlist.tag` and `watchlist.only`, `download.min_free_space_gb`, and the single switches under `plex`. Keys and passwords are never shown.
- **Radarr and Sonarr can be [set up for you](../configuration/#setting-up-radarr-and-sonarr).** **Preview** lists what would change, and **Set up** does it.

### Indexers

**Indexers** in **Setup** shows where films and shows are searched for, once Prowlarr [is connected](../configuration/#indexers). Those under **Season packs** are left out of what Radarr and Sonarr search by themselves. A warning marks one that's failing, with when Prowlarr tries it again.

Unless the config file lists them, you can change them here. **Add new** finds a site, tries it out and adds it. **Change** sets what it's used for, tests it, turns it off or removes it.

## Quality rules

With [`quality`](../configuration/#quality-rules) set, **Quality rules** in **Setup** shows how copies are chosen: the scores, which qualities win and how large each may be, and how long a release waits. At the top is whether Radarr and Sonarr have those rules, or what is different. The rules are changed in the configuration file.

## Find something new

Searching in **Titles** also finds films and shows you don't have, through Radarr and Sonarr. Each has two buttons:

- **Stream** puts it on your Plex watchlist, and the next check adds it. **Undo** takes it off again. If you download rather than stream, the button says **Add it**.
- **Keep it** adds it to your permanent library for good, without your watchlist. It first shows how much space the title is likely to need, how much is free and how much would be left. The estimate comes from what you keep already, so it needs at least three kept films, or three complete seasons for a show. The button is there once `libraries.permanent` is set.

**Keep it** on the page of a title from your watchlist shows the same figures.

## Activity

{{< screenshot name="logs" alt="Activity, with what was decided and why" >}}

**Activity** lists what supervisarr did and anything that went wrong, day by day, and follows along while it's open. New entries wait while you're reading further down. Search it, or pick one kind:

- **Decisions** are what it did with your titles, or would do in a dry run, and why, with the name of the release. What it only would do is marked **Preview**. A title links to its page, while Radarr or Sonarr has it. They stay for 90 days.
- **Errors**, **Warnings** and **Info** are the rest of the log. Something that goes on happening is one entry a day, with how often. The latest 1,000 are kept, in at most 2 MB beside the database, so they are still there after a restart.

Keys, passwords and magnet links are left out, and so is what follows the `?` in an address. The container's own log has every line as it was written.

## On a phone

{{< screenshot name="mobile" alt="The overview and For You on a phone" >}}

Add the page to your phone's home screen and it opens like an app.

It has no HTTPS of its own, so put it behind a proxy that does if others share your network.

## Records

supervisarr also records how each search ended, what it grabbed and how long each title took to arrive, for a page of insights that is still to come. The records stay in its own database, for 400 days, and a dry run makes none.
