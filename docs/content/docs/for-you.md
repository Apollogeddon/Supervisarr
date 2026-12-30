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
- **Films to come** and **Shows to come**, for what isn't out yet and suits you, up to a year ahead
- **More like …**, for up to three favourites that enough titles are really like
- **More from …**, for up to three people who directed or starred in at least two titles you liked, directors first
- **Next in a series**, for the next film of a series you started
- **Ready to watch**, for what you have and haven't started, with your watchlist first
- **Hidden gems**, for well-rated titles that few people have seen
- **A bit different**, for well-rated titles outside your favourite genre

A row with too little to show is left out, and a title is in one row at most. Only **More from …** has more than two titles by one person.

Pick a genre at the top to see only that one. There are ten: action, anime, comedy, crime, drama, fantasy, horror, romance, sci-fi and thriller. Each has its own picks: supervisarr also looks through what Plex lists for that genre, what is popular, new or coming soon in it, and ranks that by what you like.

{{< screenshot name="details" alt="A suggested show, with what it is about and its episodes" >}}

Pick a title to read about it first: what it's about, its genres, TMDB's rating, and for a show a map of its episodes with the ones that aren't out yet. What a search for something new finds has the same page, and so do the titles you have.

## Answering

Each title says why it's there, and has three buttons. **Watched** is the eye, and **Skip it** the thumb.

- **Stream** puts it on your Plex watchlist, and supervisarr fetches it like any other. A title that is ready to watch doesn't have this button. If you download rather than stream, the button says **Add it**.
- **Watched** hides it.
- **Skip it** hides it for good, and counts against titles like it.

A title that isn't out yet says when it is. **Add it** puts it on your watchlist too, and supervisarr looks for it once it's out: a film when Radarr says it can be had at home, which can be months after cinemas, and a show from its first episode. As nobody has rated these yet, they go by what you like alone.

## How they are picked

Suggestions start from the titles Plex lists as similar to the ones you liked or as by the same people, and from what is popular, new or coming soon on Plex. They are ranked by simple rules: how many titles you liked lead to one, then the genres and people they share, TMDB's rating, which counts for less when few people voted, and a little for how widely one is known.

- **What counts most** is what you played, more so the more of a show you watched and the more recently. Ratings in Plex say the most. Your watchlist counts for a little, and so does a title you only ticked as watched. A show you left after three episodes or fewer doesn't count.
- **What is left out** is what you've seen, have, had, or have on your watchlist, even after you delete it. So are titles with low ratings, unless several you liked lead there and the rating isn't terrible. Those from years you never watch come later. Of a series of films it suggests the first you haven't seen.
- **What changes** is that a title you don't answer for two weeks makes way for others, and one franchise or genre can't fill a row.

The page is made once a day, which takes a few minutes the first time. If Plex, Radarr or Sonarr doesn't answer, the last one stays and it's tried again within an hour. It asks Plex about titles with your Plex token, as the watchlist does. Posters come from Plex and TMDB, without your token. It learns only from the server owner's viewing.
