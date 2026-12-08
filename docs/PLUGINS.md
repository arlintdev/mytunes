# myTunes plugin architecture

## The core product

**myTunes is a personal media server and its client.** You run the server, it
indexes audio you put on disk, and the app plays it back to you over an
authenticated connection. That is the whole product, and it must be complete
and useful with **zero providers configured**.

Everything else — searching external sources, requesting, acquisition — is an
optional server-side capability the client discovers at runtime.

This is not a presentational nicety. It is a hard architectural rule, and the
rest of this document is how it is enforced:

> The client contains no knowledge of any provider. No provider names, no
> provider-specific UI, no provider-specific icons, no conditional code keyed
> on a provider. If a provider existed only on one person's server, their app
> would use it correctly without modification.

The practical consequences:

- A new provider ships without an app update, and without App Store review.
- A server with no providers presents as a pure library client, because that is
  what it is — the client has nothing to hide, it genuinely does not know.
- Anyone can write a provider in any language without touching this repository.

## Three tiers of provider

| Tier | Lives | Added by | Example |
| --- | --- | --- | --- |
| **Built-in** | compiled into the server | a Go package + one registry line | `lidarr`, `manual` |
| **Sidecar** | its own container, HTTP | config only | `youtube` |
| **External** | anywhere reachable, HTTP | config only | yours |

Tiers 2 and 3 are the same mechanism; the distinction is only whether the
process happens to ship alongside myTunes. **Neither requires rebuilding the
server**, which is the point. A provider that needs Python, ffmpeg, a browser
engine or a GPU does not drag those into the server image — the myTunes binary
stays a ~20 MB static binary on a `FROM scratch`, read-only, non-root image.

## Discovery: `GET /api/v1/providers`

The endpoint that makes the client generic. Authenticated.

```json
{
  "providers": [
    {
      "name": "youtube",
      "display_name": "Songs",
      "healthy": true,
      "capabilities": {
        "search": true,
        "kinds": ["track", "album"],
        "request": true,
        "cancel": true,
        "progress": true
      }
    }
  ]
}
```

- `name` — stable id, used in `ref` strings. The client passes it back and
  never parses it.
- `display_name` — the **only** provider string the client ever renders. It
  comes from the server, so the client needs no table of names.
  The built-in providers describe what they find rather than where it comes
  from — `youtube` is "Songs" and `lidarr` is "Albums" — and any provider's
  name can be overridden with `MYTUNES_PROVIDER_<NAME>_DISPLAY_NAME`.
- `capabilities` — what the UI may offer. A client must treat an absent or
  unknown capability as `false`, and an unknown extra capability as ignorable.

### Required client behaviour

1. **No providers, or none with `search`** → the Search and Wanted tabs are
   **not rendered at all**. The app is a library browser and player.
2. **Exactly one** → a plain search field. The provider is not named beyond
   `display_name` in a subtitle.
3. **More than one** → a source selector built from the list.
4. **`healthy: false`** → that source is shown as unavailable; the library is
   unaffected. A dead provider must never make the app look broken.

The client re-reads this after login and on resume. Enabling a provider on the
server changes the app's UI on next launch, with nothing shipped to the device.

## The external provider contract

Any HTTP service implementing these five endpoints is a provider. No SDK, no
language requirement, no dependency on this repo.

### `GET /healthz`
`200` with `{"status":"ok"}`. Anything else marks the provider unhealthy.

### `GET /search?q=<query>&kind=<artist|album|track|all>&limit=<n>`
```json
{ "results": [ {
    "ref": "<opaque, provider-defined>",
    "type": "album",
    "title": "In Rainbows",
    "artist": "Radiohead",
    "year": 2007,
    "art_url": "https://…",
    "duration_s": 2724
} ] }
```
myTunes namespaces `ref` as `provider:<name>:<ref>` before it reaches the
client, and strips the prefix on the way back. A provider never sees another
provider's refs.

### `POST /request` → `{"id": "<provider job id>"}`
```json
{ "ref": "<opaque>", "destination": "/music" }
```
`destination` is where the finished audio must be written, as the **provider**
sees it. The provider writes files; myTunes does not fetch them.

### `GET /request/{id}`
```json
{ "status": "downloading", "progress": 0.62,
  "detail": "2 of 10 tracks", "error": null }
```
Statuses are the contract's: `pending`, `searching`, `downloading`,
`importing`, `available`, `failed`, `cancelled`. A provider may report
`available` when done, but **does not have to** — the library scanner marks a
request available once matching audio appears on disk, so a provider that
simply writes files and forgets is still correct.

### `DELETE /request/{id}`
Cancels and removes partial files. `204`.

## Registration

Config only. No code, no rebuild:

```sh
MYTUNES_PROVIDERS=lidarr,youtube,myprovider

MYTUNES_PROVIDER_MYPROVIDER_URL=http://myprovider:8080
MYTUNES_PROVIDER_MYPROVIDER_DISPLAY_NAME=My Provider
MYTUNES_PROVIDER_MYPROVIDER_API_KEY=…          # optional, sent as X-API-Key
MYTUNES_PROVIDER_MYPROVIDER_TIMEOUT=30s        # optional
```

A provider that fails to start is logged and marked unhealthy; it never
prevents the server from booting. **The library must survive any provider
failure** — audio on disk is playable whether or not the thing that fetched it
still exists, or was ever installed.

## Catalog plugins

Providers fetch music. **Catalogs** only describe it: artist pages with photos,
popular songs, albums, singles and EPs, related artists and a bio, for music
that isn't in the library yet. They are built into the server
(`server/internal/catalog/…`) and are off until an admin turns them on in
**Settings → Find New Music**, because each artist search made through a
catalog is sent to that service.

| Name | Shown as | Needs | Best at |
| --- | --- | --- | --- |
| `musicbrainz` | MusicBrainz | nothing | complete discographies; MusicBrainz ids, so Lidarr gets the exact album |
| `deezer` | Deezer | nothing | photos, popular songs, related artists |
| `lastfm` | Last.fm | `MYTUNES_LASTFM_API_KEY` | listening-based popular songs, similar artists, bios |

The first catalog turned on answers artist searches. The others fill in what
it doesn't have (a photo, popular songs, related artists, a bio), matched to
the same artist by MusicBrainz id or by name; one catalog's albums are never
mixed with another's. Answers are cached in memory: searches for an hour,
pages for a day.

**Want** on a catalog page goes through the providers, which are the only
things that fetch music:

- A **song** goes to a provider that finds single songs (`youtube`).
- An **album** goes to a provider that finds albums (`lidarr`), by MusicBrainz
  id when the catalog has one, otherwise by artist and title. With no album
  provider, the album's songs are wanted one by one.
- An **artist** goes to a provider that follows artists, or failing that, their
  popular songs are wanted.

Songs and albums already in the library or already wanted are skipped. The
apps learn which catalogs are on from `GET /api/v1/catalogs` and render only
the names it returns: the rule at the top of this document holds for catalogs
too. The routes are in [API.md §20](API.md).

With a catalog on, Home also recommends music **like** what each person plays:
similar artists, their popular songs and "Similar to …" mixes, from the
catalogs that know similar artists (Deezer, Last.fm), mixed with what the
household's own listening says goes together. These lookups run in the
background, once a day per artist ([API.md §21](API.md)).

Set `MYTUNES_CATALOGS` (e.g. `musicbrainz,deezer`) to turn catalogs on before
anyone has chosen in Settings; once an admin chooses, their choice is kept in
the database and wins.

A new catalog is a Go package implementing `catalog.Catalog` (search, artist
page, album page), plus one line in `cmd/mytunes/main.go`. If it is good at
only some parts of a page, it implements `Fills()` to say which, so it is
asked only for those when it isn't the first catalog.

## Writing into the library

Providers that write audio need the music root mounted **read-write**. myTunes
**creates nothing in the music tree and modifies nothing in it** — it reads and
indexes. That asymmetry is intentional: a compromised or buggy provider cannot
corrupt the library through the server.

There is exactly one exception, added with the delete endpoints, and it is
worth stating precisely because this paragraph used to say the mount was
read-only: **myTunes moves a file out of the music tree when a user explicitly
deletes it** (`DELETE /api/v1/library/tracks/{id}`, `docs/API.md` §10.14). It
moves it to a trash directory outside the music root and sweeps it after a
retention period; it never writes *into* the library, never overwrites and
never unlinks directly.

So the mount can no longer be `:ro` on a deployment that wants delete to work.
A deployment that does not keeps the read-only mount and loses nothing but
those two endpoints, which fail loudly rather than appearing to succeed.
Providers are still the only thing that writes media.

Providers must:

- Sanitise every path component. Titles from the open internet contain `/`,
  `..`, newlines, control characters and unbounded length.
- Write new files only. Never delete or overwrite existing library files.
- Tag what they write (artist, title, album). An untagged file produces a
  useless library entry.
- Write to a temporary name and rename into place, so the scanner never indexes
  a half-written file.

## Security

- Providers are **not** internet-reachable. `traefik.enable=false`, bridge
  network only. They hold credentials and have library write access.
- Provider output is untrusted input. Titles, artists and artwork URLs come
  from the open internet and are rendered in an app — treat them as hostile.
- A provider never sees myTunes user accounts, tokens or the database.
- Credentials live in `.env` (mode 600, gitignored), never in compose files.
