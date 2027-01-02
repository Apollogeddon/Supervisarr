---
title: How it picks
description: How supervisarr chooses releases, which episodes it gets, and what it leaves alone.
weight: 2
---

Radarr and Sonarr still find, download and import everything, and your quality profiles decide what is
acceptable. supervisarr decides which release to take, and how much of a show.

## Choosing a release

- **Chooses by seeders as well as quality.** Radarr and Sonarr still decide what is acceptable and score it, with your own quality profiles.
- **Waits as long as you do.** A release that is newer than the delay profile for these titles allows is left until the next search, unless it scores high enough to skip the wait.
- **Checks what it downloads.** With `torrent` set, it looks at a download's files as soon as the client knows them. One with a program or shortcut in it, no video, or clearly another film or other episodes is dropped before anything is imported, and the next best release taken. **Activity** says why. While the client doesn't answer it waits, and it never judges a download that you or another app started. It leaves one as it is if something was imported from it, or if the client already had it.
- **Knows a show by its other names.** A release that Sonarr can't place is read again by the other names Sonarr has for the show. One named after a later season, but numbered from there, is turned down when Sonarr takes it for an earlier season.
- **Swaps what doesn't work.** A download that makes no progress for six hours is dropped for another release (without `torrent`, a torrent stays in your client for you to remove), unless every download has stopped, as that is more likely your connection. For a copy that won't play, or to get a better one, press **Swap it** and pick another. The one you have stays until the new one has arrived, passed the same checks and been put in place.
- **Keeps trying.** When nothing is found it searches again every six hours, or every hour for an episode that has just aired. [`releases`](../configuration/) has both.
- **Lets you choose.** Press **Pick it** on a title that still waits to see all there is, with what your rules turn down, and take one yourself.

## Downloading or streaming

Set `watchlist.mode` to suit your torrent client:

- **`download`**, for a client such as qBittorrent. It stops when disk space runs low, and leaves a pack that is mostly
  episodes you don't need yet, unless it can choose the files.
- **`stream`**, for a client that fetches only what you play. It takes such a pack when single episodes have too few seeders,
  or first if it can choose the files, as only what you play takes space.

To send these titles to a download client of their own, give that client the same tag as `watchlist.tag` in Radarr and
Sonarr. If one client can do both, but only streams what it's told to, set
[`torrent.stream_folder`](../configuration/#torrent-client) instead: it needs no tag, and streams only these titles.

## Shows

- **Gets the next episodes, not the whole show.** It has the next 3 ready from the last one you watched in Plex, even if that was before you added the show, and gets more as you watch. On a show's page, **Start** picks any other episode, or the latest 3. You can also tap an episode there: it asks first, then starts from that one. **Get all**, for a season or the whole show, fetches every episode that is out, and any you deleted, without changing where you're up to. They stay with the rest of your watchlist, where **Keep it** has a show for good. Set `ahead` for another number, or to 0 in `stream` mode for the whole show.
- **What you watched is done.** An episode or film that Plex has ticked as watched isn't fetched again, whether you played it or only ticked it, and whether its file is still there or not. It looks on your server and in your Plex account, which remembers after a file is gone. New seasons still come. A film counts only if you watched it after you added it, so adding an old favourite gets it again. **Start**, **Get all** and **Restore** bring back what you've watched.
- **Takes shows as they are shared.** Single episodes, season packs and packs of several seasons all count, and a pack with enough seeders goes first when you want all of it. When you only want the next few episodes, it still takes a pack first if it can choose the files (see below): the best one that has them all, of one season or several, by quality, then score, then seeders. It then only takes single episodes while a season airs, or in its first two weeks after, when no pack has them. If it can't choose the files, it looks for each episode before settling for a pack. From a pack of several seasons it takes only the episodes you lack, and never one you deleted. When you need more of them, it has Sonarr import them from the pack you already have, even one that Sonarr turns down in a new search.
- **Takes only the files you want.** Give it your torrent client as `torrent` and it chooses the files in a pack: the next episodes, or one film of a collection. The client doesn't download the others. As you watch, it turns on the next file and has Sonarr import that, on into the pack's later seasons, without another search. Radarr and Sonarr still find, fetch and import everything. A collection is only taken when a film has no release of its own with enough seeders.

Choosing the files needs qBittorrent (tested with 5.3), or a client whose qBittorrent API has `torrents/filePrio`.

## Following your downloads

A download is a title that Radarr or Sonarr has without the tag. With `watchlist.follow` set to `on`, your watchlist says which of them go on:

- **On your watchlist**, a show gets its missing episodes and its new ones, also those that were turned off in Sonarr. Episodes you deleted or have watched stay away: use **Seasons** to get them again. Shows and films get better copies if their quality profile takes those. When several shows have episodes missing, they are searched for one show at a time. For a season that is missing altogether, supervisarr looks for the best pack that Sonarr's own rules allow, on the indexers you keep for searches by hand too. Without one, or when only some episodes are missing, Sonarr searches as it always does.
- **Taken off**, Radarr or Sonarr gets nothing more. The files stay, and episodes you asked for that aren't here yet still come.
- **Taken off once you've seen it all**, a show stays followed, as Plex can take it off by itself. This needs `plex.url`. Press **Unfollow** on its page to end it.
- **Never on your watchlist**, a title is left alone.

Only coming onto the watchlist or leaving it changes anything, so what you set in Radarr or Sonarr in between stays. If the watchlist is empty, or more than ten titles leave at once, nothing stops.
Set it to `preview` first: a title's page then says that following is only a preview, Activity marks what it would do as **Preview**, and nothing changes.

## Your titles stay yours

- **Follows your watchlist.** New titles are added to Radarr and Sonarr. A title you already have is left alone.
- **Keeps your favourites.** Press **Keep it** on a title's page and it moves to your permanent library. Radarr or Sonarr then downloads it for good, the whole show and new episodes included, and goes on to a better release when one turns up. Set `keep_profile` to give these titles a quality profile of their own. You can go on watching the stream until that is in place, and then it [goes](../web-interface/#keep). With [`torrent.save_folder`](../configuration/#torrent-client) set, a stream that is good enough is [saved instead](../web-interface/#keep-the-copy-youre-streaming) of downloading another copy. Press **Keep it** again to [stream the title instead](../web-interface/#keep).
- **Leaves deleting to you.** It never deletes a file you have, except when another copy takes its place after **Swap it** or **Fix it**, when you turn **Keep it** on (the stream) or off (the files on disk), or when you press **Remove**. It never fetches a title again after you delete it, in Plex or anywhere else, unless you ask for it. If you deleted the whole title in Radarr or Sonarr, search for it here and add it, or take it off your watchlist and put it back a few minutes later. Take a title off your watchlist and nothing more is fetched for it. Its files and its page stay. Without files, it leaves Radarr or Sonarr.
- **Is the only one to pick releases for your watchlist.** It turns off monitoring in Radarr and Sonarr for the titles with its tag, so neither fetches one by itself. Titles you keep, and those without the tag, are left as they are, except for what you ask for yourself, such as [another copy](../web-interface/#swap) or a download that you [fix or stop](../web-interface/#downloads).
- **Is careful.** It removes nothing when the watchlist comes back empty, incomplete or suspiciously short. Every decision is logged with its reason.
