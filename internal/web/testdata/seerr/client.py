"""Uses supervisarr's Seerr API through python-overseerr, as Home Assistant's Seerr integration does.

TestSeerrClient starts the API and passes its port.
"""

import asyncio
import sys
from dataclasses import asdict

import aiohttp
from python_overseerr import OverseerrClient
from python_overseerr.exceptions import OverseerrError


def equal(what, got, want):
    if got != want:
        sys.exit(f"{what}: got {got!r}, want {want!r}")
    print("ok", what)


async def home_assistant(client):
    """What its get_requests action does with every request, which fails on anything that's missing."""
    out = []
    for request in await client.get_requests():
        found = asdict(request)
        details = client.get_movie_details if found["media"]["media_type"] == "movie" else client.get_tv_details
        asdict(await details(found["media"]["tmdb_id"]))["media_info"].pop("requests")
        for user in found["modified_by"], found["requested_by"]:
            for key in (
                "avatar_e_tag",
                "avatar_version",
                "permissions",
                "recovery_link_expiration_date",
                "settings",
                "user_type",
                "warnings",
            ):
                del user[key]
        out.append(found["media"]["tmdb_id"])
    return out


async def main():
    async with aiohttp.ClientSession() as session:
        client = OverseerrClient("127.0.0.1", int(sys.argv[1]), "k", ssl=False, session=session)
        wrong = OverseerrClient("127.0.0.1", int(sys.argv[1]), "wrong", ssl=False, session=session)

        equal("version", (await client.get_status()).version, "1.2.3")
        try:
            await wrong.get_request_count()
            sys.exit("a wrong key was let in")
        except OverseerrError:
            print("ok a wrong key")

        count = await client.get_request_count()
        equal("requests", (count.total, count.movie, count.tv), (5, 4, 1))
        equal("issues", (await client.get_issue_count()).open, 1)
        found = await client.search("film")
        equal("search", [r.id for r in found], [10, 20, 30, 31, 40])
        equal("film", (await client.get_movie_details(10)).title, "Film")
        show = await client.get_tv_details(20)
        equal("show", (show.name, len(show.seasons)), ("Show", 1))
        for issue in await client.get_issues():
            equal("issue", (await client.get_issue(issue.id)).id, issue.id)
        equal("watchlist", len(await client.get_watchlist()), 5)
        equal("Home Assistant's requests", sorted(await home_assistant(client)), [10, 11, 12, 13, 20])

        await client.create_request("movie", 30)
        await client.create_request("tv", 40, "all")
        print("ok requests made")


asyncio.run(main())
