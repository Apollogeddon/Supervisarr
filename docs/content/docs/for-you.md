---
title: For You
description: How the suggestions are chosen, and how your answers change them.
weight: 5
---

{{< screenshot name="for-you" alt="For You, with a row of shows and one of films" >}}

Set `for_you: true` for a page of suggestions. It needs no key beyond the ones you have. Set `plex.url` as well, so that it learns from your watch history and ratings, and not only your watchlist.

You like a show once you've watched six episodes, and dropped it if you left it for 60 days after three or fewer. [`for_you`](../configuration/) can change both.

The rows are:

- **Shows for you** and **Films for you**, the best picks of each
- **New and popular**, for the half of it that suits you the most
- **Next in series**, for the next film of a series you started
- **Ready to watch**, for what you have and haven't started, with your watchlist first
- **Pick up again**, for shows you left unfinished for two months or more, after at least four episodes
- **Watch it again**, for what you liked and finished over a year ago
- **Comedy for you** and the like, for the three genres you watch the most, whichever they are. A title is only in the row of its main genre
- **More like …**, for up to three favourites that enough titles are really like. Each is of another genre, unless only one has enough to show. Cartoons and anime are only matched with each other
- **More from …**, for up to three people who directed or starred in at least two titles you liked, directors first
- **Gems you missed**, for titles that are well rated and little known next to what you watch, in genres you like or close to several titles you liked
- **A bit different**, for well-rated titles outside your three favourite genres. This row and the one before have only the best few
- **Films to come** and **Shows to come**, for what isn't out yet and suits you, up to a year ahead

A row gets longer when more titles suit you nearly as well as its first ones, up to 40. With more than 20, **See all** at the top of it lists them under one another.

**See all** at the end of a row opens all of it. A row with too little to show is left out, and a title is in one row at most. Only **More from …** has more than two titles by one person. **Pick up again** and **Watch it again** have titles you know, whether they are still in your library or not.

Pick a genre at the top to see only that one. There are ten: action, anime, comedy, crime, drama, fantasy, horror, romance, sci-fi and thriller. Each has its own picks: supervisarr also looks through what Plex lists for that genre, what is popular, new or coming soon in it, and ranks that by what you like.

{{< screenshot name="details" alt="A suggested show, with what it is about and its episodes" >}}

Pick a title to read about it first: what it's about, its genres, TMDB's rating, and for a show a map of its episodes with the ones that aren't out yet. What a search for something new finds has the same page, and so do the titles you have.

## Answering

Each title says why it's there, and has up to three buttons on its poster. **Stream** is the bookmark, **Watched** the eye and **Skip it** the cross.

- **Stream** puts it on your Plex watchlist, and supervisarr fetches it like any other. A title that is ready to watch doesn't have this button. If you download rather than stream, the button says **Add it**.
- **Watched** marks it as watched in Plex and hides it. For a show, say whether you saw all of it, one season, or everything up to an episode. Nothing is added to your library. The title counts towards your next suggestions, and a show you saw part of can turn up under **Pick up again**. A title that isn't out yet doesn't have this button, and nor do those under **Watch it again**.
- **Skip it** hides it for good, and counts against titles like it.

A title that isn't out yet says when it is. **Add it** puts it on your watchlist too, and supervisarr looks for it once it's out: a film when Radarr says it can be had at home, which can be months after cinemas, and a show from its first episode. As nobody has rated these yet, they go by what you like alone.

What a search for something new finds has **Watched** on its page too, so you can add what you saw elsewhere. **Unwatch** is there afterwards, and takes back only what supervisarr marked. Unticking a title in Plex works as well. If Plex doesn't answer, it's told in the next check. Plex may show what you mark to the friends you share your watch history with, on the day you mark it.

A show you stream from **Watch it again** starts from its first episode.

## Watch history

{{< screenshot name="history" alt="Watch history, with what was watched last first" >}}

**Watch history**, at the top right of **For You**, has everything you played or marked as watched, even if its files are gone. Sort it by when you last watched, name, genre or score, or search it.

The eye on a poster is **Unwatch**, which takes the title back here and in Plex. For a show, pick all of it, one season, or everything from an episode on. No files are deleted, and your suggestions no longer count what you took back. Plex keeps its own record of plays, so most titles that are no longer in your library can't be taken back.

## How they are picked

Suggestions start from the titles Plex lists as similar to the ones you liked or as by the same people, and from what is popular, new or coming soon on Plex. They are ranked by simple rules: how many titles you liked lead to one, and whether Plex lists it as similar to them or the other way round. Then TMDB's rating, which counts for less when few people voted, the people they share, and a little for being about as widely known as what you watch. Genres count mostly by the few favourites that a title is closest to, so liking both crime and comedy doesn't fill the page with crime comedies.

Nothing is set for one kind of viewer. What counts as a good rating or as well known starts from what most people watch, and follows your own titles as you watch more. If you like horror, which is seldom rated high, it asks for less. It never asks for more than it does at the start.

- **What counts most** is what you watched, more so the further you got, the more hours it took and the more recently it was. One you finished counts more than one you left halfway, and one you are still watching counts more than one you stopped. Ratings in Plex say the most. A title you marked as watched, here or in Plex, counts the same as one you played, from the day you marked it. Your watchlist counts for a little, and so does what you have for good and haven't watched. However large your library is, that never comes to more than half of what you watched, except when you've watched very little. What is in a temporary library counts once you watch it. A show you left after three episodes or fewer doesn't count, unless that was half of it.
- **What is left out** is what you've seen, have, had, or have on your watchlist, even after you delete it. So are titles with low ratings, unless several you liked lead there and the rating isn't terrible. Once it knows who at least five titles you watched are suitable for, so are those for people more than two years older than that. Titles without an age rating can still turn up. Shows from years you rarely watch come later, and so do films from years you never do. Of a series of films it suggests the first you haven't seen.
- **What changes** is that a title you don't answer for two weeks makes way for others, and one franchise or genre can't fill a row.

The page is made once a day, which takes a few minutes the first time. If Plex, Radarr or Sonarr doesn't answer, the last one stays and it's tried again within an hour. It asks Plex about titles with your Plex token, as the watchlist does. Posters come from Plex and TMDB, without your token. It learns only from the server owner's viewing.
