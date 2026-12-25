# Does Plex show a row from outside?

Plex Media Server can take rows from an outside "media provider". This is the smallest one possible, with a single row, **For You (test)**, of five well-known films. It answers what Plex's documentation doesn't: do Plex's apps show such a row, and what happens when you pick a film you don't have?

It isn't part of supervisarr, adds nothing to your library, and can be deleted once you know.

## Run it

You need a computer with Docker that your Plex server can reach, and your [Plex token](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/).

1. Start it, and leave it running. It prints every request that Plex makes, without tokens.

   ```bash
   docker run --rm -p 8099:8099 golang:1.27 go run github.com/Apollogeddon/supervisarr/experiments/plex-provider@REVISION
   ```

   Replace `REVISION` with a commit of this repository.

2. In a second terminal, set these three. `PROVIDER` is the computer that runs step 1, by the address that the Plex server reaches it at, so not `localhost`.

   ```bash
   export PLEX=http://192.168.1.10:32400
   export PROVIDER=http://192.168.1.20:8099
   read -rs PLEX_TOKEN
   ```

   After the last one, paste your token and press Enter. It isn't shown.

3. Register it.

   ```bash
   curl -i -X POST -H "X-Plex-Token: $PLEX_TOKEN" "$PLEX/media/providers?url=$PROVIDER"
   ```

   It worked if the reply is `200` and the first terminal shows a request for `/`.

4. See that the server lists it. Look for `For You (test)`, and note its `id`, if it has one.

   ```bash
   curl -s -H "X-Plex-Token: $PLEX_TOKEN" -H "Accept: application/json" "$PLEX/media/providers"
   ```

5. Close Plex completely on your TV and phone, and open it again. Look at Home, then at the list of libraries under More.

## What to look for

| Question | Why it matters |
| :--- | :--- |
| Did step 3 answer `200`, and what did it say if not? | Whether the server takes a self-hosted provider at all |
| Is there a **For You (test)** row on Home, on the TV and on the phone? | Whether this can replace collections in your library |
| If not, is it anywhere else, such as under More or Online Media Sources? | It may need pinning |
| Do posters load? They are plain colours with a white border. The Godfather and Spirited Away use a full address, the others a short one | Which kind of address to use |
| What happens when you pick a film you **have**, and one you **don't**? Is there a Play or Add to Watchlist button, or an error? | Whether a row is any use for films that aren't there yet |

Copy what the first terminal printed too. It shows which app asked for what, and holds no tokens.

## Remove it

Use the `id` from step 4, or `com.github.apollogeddon.supervisarr.test` if it had none.

```bash
curl -i -X DELETE -H "X-Plex-Token: $PLEX_TOKEN" "$PLEX/media/providers/ID"
```

Run step 4 again to see that it's gone, then stop the first terminal with Ctrl+C. If the server refuses to delete it, stopping the first terminal is enough to empty the row.
