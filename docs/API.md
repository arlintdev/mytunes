# myTunes API Contract v1

The single source of truth shared by the Go backend (`server/`) and the iOS app
(`ios/`). Both are built against this document. If something here is wrong or
insufficient, change **this file first**, then the code.

Base URL: `https://<host>/api/v1`
Content type: `application/json; charset=utf-8` unless stated otherwise.

---

## 1. Design principles

**Acquisition is pluggable.** The app never mentions Lidarr. It asks myTunes to
"request" something; how that gets satisfied is the backend's business. The
backend defines a `Provider` interface and ships a Lidarr implementation. Adding
Soulseek, a manual upload path, or anything else must not require an app change.

**The library is the source of truth, not the provider.** Once audio exists on
disk and has been scanned, it is playable regardless of how it arrived — or
whether the provider that fetched it still exists.

**Per-user organisation.** Playlists, favourites and play history are per user.
The underlying files are shared.

---

## 2. Authentication

JWT bearer tokens. `Authorization: Bearer <access_token>` on every JSON
endpoint except the four below, which cannot require one:

| endpoint | why it is exempt |
|---|---|
| `GET /healthz` | unauthenticated by design (§8) |
| `POST /auth/login` | it establishes the session |
| `POST /auth/refresh` | the access token has normally *expired* by the time a client refreshes; requiring a valid one would defeat the purpose of refresh tokens. The refresh token is itself the credential. |
| `POST /auth/logout` | same: it is authenticated by the refresh token it revokes |

Media endpoints (`/tracks/{id}/stream`, `/albums/{id}/art`,
`/artists/{id}/art`, `/requests/{id}/art`) authenticate with a signed stream
token in the query string instead — see §3. They also accept a Bearer access
token, which is a convenience for clients that *can* set headers (curl, a web
client) and grants nothing extra, since an access token is strictly more
privileged than a stream token.

- **Access token**: 1 hour, HS256 (`MYTUNES_ACCESS_TOKEN_TTL`; the contract
  originally said 15 minutes — see §10.11).
- **Refresh token**: 30 days, opaque random 32 bytes, stored hashed server-side,
  rotated on every use. Reuse of a rotated token revokes every session for the
  account, with one narrow exception for a client whose concurrent refreshes
  raced each other — §10.11.

Passwords: bcrypt, cost 12. Never returned by any endpoint.

### `POST /auth/login`
```json
{ "username": "austin", "password": "..." }
```
→ `200`
```json
{
  "access_token": "eyJ...",
  "refresh_token": "a1b2...",
  "expires_in": 3600,
  "user": { "id": 1, "username": "austin", "display_name": "Austin", "is_admin": true }
}
```
→ `401` on bad credentials. Rate limit: 5 failures per username per minute, then
`429`. Timing must not reveal whether a username exists.

### `POST /auth/refresh`
```json
{ "refresh_token": "a1b2..." }
```
→ same shape as login. The presented refresh token is invalidated. Presenting
it again returns `401` and revokes every session for the account, except inside
the grace window described in §10.11, where the server answers with the session
the first call produced.

### `POST /auth/logout`
Revokes the supplied refresh token. → `204`.

### `GET /me`
→ `200` the `user` object above.

---

## 3. Streaming tokens

`AVPlayer` cannot reliably attach an `Authorization` header, so media URLs carry
a short-lived signed token in the query string instead.

### `POST /stream-token`
→ `200`
```json
{ "token": "...", "expires_in": 3600 }
```

The token is an HMAC-SHA256 over `user_id|expiry`, base64url-encoded. It grants
**read-only access to audio and artwork only**, never to the JSON API. The app
fetches one on login, caches it, and refreshes it when a media request returns
`401`.

---

## 4. Search and Wanted

**Wanted** is the list of music a person wants that is not in the library yet.
It was called *requests*; the apps now say Wanted, and the API has both names.
`/wanted` and `/requests` are the same endpoints with the same bodies and
responses — including the `requests` key in the list response and the
`requested`/`request_id` fields on search results — so an app from before the
rename keeps working unchanged against a newer server. New clients use
`/wanted`. Stored data did not change: a Wanted item is a Request object.

| Wanted | older name |
|---|---|
| `POST /wanted` | `POST /requests` |
| `GET /wanted` | `GET /requests` |
| `DELETE /wanted/{id}` | `DELETE /requests/{id}` |
| `GET /wanted/{id}/art` | `GET /requests/{id}/art` |
| `GET /sync` → `wanted` | `GET /sync` → `requests` (always equal) |
| MCP `add_to_wanted`, `list_wanted`, `remove_from_wanted` | `request_music`, `list_requests`, `cancel_request` |

The sections below use the older paths, which are the same thing.

### `GET /search?q=<query>&type=<artist|album|video|all>&limit=<n>`
Proxies to the active provider. `limit` defaults to 25, max 100.

`type` filters what the provider looks for. `video` was added in v1 for
providers whose catalogue is single pieces of audio rather than releases — see
§10.10. A provider that has nothing of the requested type returns no results,
which is not an error.

→ `200`
```json
{
  "results": [
    {
      "ref": "provider:lidarr:album:3f9c...",
      "type": "album",
      "title": "In Rainbows",
      "artist": "Radiohead",
      "year": 2007,
      "mbid": "4b9b...",
      "art_url": "https://...",
      "in_library": false,
      "requested": false,
      "request_id": null,
      "album_id": null
    }
  ]
}
```

`ref` is an **opaque provider handle**. The app stores and returns it verbatim
and must never parse it. `in_library` and `requested` let the UI avoid offering
duplicates.

`album_id` is the library album this result corresponds to, and is non-null
only when `in_library` is true. Without it a result marked "in library" is a
dead end in the UI — the app knows the user already has the record but has no
way to open it. It is nullable for artist-type results and for any backend that
cannot cheaply resolve it. A `video` result resolves it the same way an album
result does, because a video lands in the library as a single-track album.

`type` is one of `album`, `artist` or `video`, and **the app must treat an
unrecognised value as `album`** rather than failing to decode — the same
forward-compatibility rule the status values get below, for the same reason:
new providers must not break shipped apps.

### `POST /requests`
```json
{ "ref": "provider:lidarr:album:3f9c...", "note": "optional free text" }
```
→ `201` a Request object. → `409` if this user already has an open request for
the same `ref`.

### `GET /requests?status=<filter>&limit=&offset=`
Own requests. Admins may pass `&user_id=` or `&all=true`.

→ `200`
```json
{
  "requests": [
    {
      "id": 42,
      "user_id": 1,
      "ref": "provider:lidarr:album:3f9c...",
      "artist": "Radiohead",
      "title": "In Rainbows",
      "year": 2007,
      "art_url": "/api/v1/requests/42/art",
      "status": "downloading",
      "progress": 0.62,
      "status_detail": "2 of 10 tracks",
      "error": null,
      "album_id": null,
      "created_at": "2026-12-01T17:30:00Z",
      "updated_at": "2026-12-01T17:41:12Z"
    }
  ],
  "total": 1
}
```

**Status values** — the full set, and the only ones the app must handle:

| status | meaning |
|---|---|
| `pending` | accepted, not yet sent to a provider |
| `searching` | provider is looking for a release |
| `downloading` | a release was found and is transferring; `progress` is 0.0–1.0 |
| `importing` | transfer finished, being moved/tagged into the library |
| `available` | in the library and playable; `album_id` is now set |
| `failed` | gave up; `error` holds a human-readable reason |
| `cancelled` | cancelled by a user |

`progress` is `null` for every status except `downloading`. Clients must treat
any unrecognised status as `pending` rather than erroring — this lets new
providers introduce states without breaking shipped apps.

### `DELETE /requests/{id}`
Cancels. Own requests, or any if admin. → `204`.

---

## 5. Library

All library endpoints support `?limit=` (default 50, max 200) and `?offset=`,
and return `{"items": [...], "total": n}`.

### `GET /library/artists`
```json
{ "items": [ { "id": 1, "name": "Radiohead", "album_count": 3, "track_count": 41,
               "art_url": "/api/v1/artists/1/art" } ], "total": 1 }
```

### `GET /library/artists/{id}` — artist plus its albums.
```json
{ "artist": { ...the artist object above... },
  "albums": [ ...album objects, newest first... ] }
```

### `GET /library/albums?artist_id=&sort=<added|title|year|artist>`
```json
{ "items": [ { "id": 7, "artist_id": 1, "artist": "Radiohead", "title": "In Rainbows",
               "year": 2007, "track_count": 10, "duration_s": 2724,
               "art_url": "/api/v1/albums/7/art",
               "added_at": "2026-12-01T17:41:12Z" } ], "total": 1 }
```

### `GET /library/albums/{id}` — album plus its ordered tracks.
```json
{ "album": { ...the album object above... },
  "tracks": [ ...track objects, ordered by disc then number... ] }
```

### `GET /library/tracks?album_id=&artist_id=&q=`
```json
{ "items": [ { "id": 101, "album_id": 7, "artist": "Radiohead", "album": "In Rainbows",
               "title": "15 Step", "disc": 1, "number": 1, "duration_s": 238,
               "format": "flac", "bitrate": 1004, "size": 29857123,
               "stream_url": "/api/v1/tracks/101/stream",
               "favorite": false } ], "total": 1 }
```

### `GET /tracks/{id}/stream?token=<stream_token>`
Audio bytes. **Must** support HTTP range requests (`Accept-Ranges: bytes`,
`206 Partial Content`, correct `Content-Range`) — seeking and background
playback depend on it. `Content-Type` from the file (`audio/flac`,
`audio/mpeg`, `audio/mp4`). No transcoding in v1.

### `GET /albums/{id}/art?token=&size=<sm|md|lg>`
JPEG/PNG. `sm`=200px, `md`=600px, `lg`=original. Cached on disk server-side.
Returns `404` when absent — the app draws a placeholder, it does not retry.

`GET /artists/{id}/art` and `GET /requests/{id}/art` take the same `token` and
`size` parameters and behave identically; they are the targets of the `art_url`
fields on artist and request objects. An `art_url` that is an absolute URL
(provider artwork on a search result) is fetched as-is, with no token.

---

## 6. Playlists, favourites, history

A **Playlist** object:
```json
{ "id": 1, "name": "Late Night Drive", "track_count": 12, "duration_s": 2890,
  "owner_id": 1, "created_at": "...", "updated_at": "..." }
```

### `GET /playlists` → `200` `{"items": [ Playlist ], "total": n}`
### `POST /playlists` `{"name": "..."}` → `201` a bare Playlist object.
### `GET /playlists/{id}` → `200`
```json
{ "playlist": { ...Playlist... }, "tracks": [ ...Track, in playlist order... ] }
```
### `PATCH /playlists/{id}` `{"name": "..."}` → `200` the updated Playlist.
### `DELETE /playlists/{id}` → `204`.

### `POST /playlists/{id}/tracks` `{"track_ids": [101, 102], "position": null}`
Appends when `position` is null.

### `DELETE /playlists/{id}/tracks/{track_id}`
### `PUT /playlists/{id}/order` `{"track_ids": [102, 101]}` — full reorder.

### `PUT /tracks/{id}/favorite` `{"favorite": true}` → `204`
### `GET /library/favorites` — same shape as `/library/tracks`.

### `POST /history` `{"track_id": 101, "played_at": "...", "ms_played": 238000}`
Fire and forget, → `202`. The app may batch these.

---

## 7. Errors

Every non-2xx response:
```json
{ "error": { "code": "not_found", "message": "album 7 does not exist" } }
```

Codes: `bad_request`, `unauthorized`, `forbidden`, `not_found`, `conflict`,
`rate_limited`, `provider_unavailable`, `internal`.

`provider_unavailable` is distinct on purpose: search and requests can fail
while the library stays perfectly playable, and the app should say so rather
than appearing broken.

---

## 8. Health

### `GET /healthz` — unauthenticated.
```json
{ "status": "ok", "version": "0.1.0", "library": { "artists": 12, "albums": 40,
  "tracks": 512, "last_scan": "..." }, "providers": [ { "name": "lidarr",
  "healthy": true } ] }
```

---

## 9. The Provider interface (backend only)

```go
type Provider interface {
    Name() string
    Healthy(ctx context.Context) error
    Search(ctx context.Context, q string, kind Kind, limit int) ([]Result, error)
    Request(ctx context.Context, ref string) (providerRequestID string, err error)
    Status(ctx context.Context, providerRequestID string) (Status, error)
    Cancel(ctx context.Context, providerRequestID string) error
}
```

`ref` strings are namespaced `provider:<name>:<kind>:<id>` so the registry can
route them. `<kind>` is `artist`, `album` or `video`. A provider that cannot
search still satisfies the interface by returning `ErrUnsupported`, which the
API surfaces as `provider_unavailable`.

A poller reconciles open requests against provider status on an interval, and
the library scanner marks a request `available` once matching audio appears on
disk — so a request still completes even if the provider loses track of it. A
provider never reports `available` itself; only the library decides what is
playable.

**Implementations.** `lidarr` (Lidarr v1 API), `youtube` (YouTube, through the
`mytunes-ytdl` sidecar), `manual` (acquires nothing; a request waits for the
scanner) and `fake` (in-memory, development only). More than one can be
registered at once: `MYTUNES_PROVIDER` is a comma-separated list whose first
entry serves new searches and requests, while every entry stays registered so
refs minted by any of them keep routing and `/healthz` reports each separately.
All of them pass one shared conformance suite.

---

## 10. Backend amendments (v1 server)

Changes made while implementing the server. Everything above is authoritative;
this section records what was added or corrected and why, so the client side
can see it.

### 10.1 §2 corrected: which endpoints are unauthenticated

§2 originally said a Bearer token was required "on every endpoint except
`/auth/login` and `/healthz`". That could not be implemented as written:
`/auth/refresh` exists precisely for the case where the access token has
expired, so demanding a valid one would make refresh tokens useless, and
`/auth/logout` is authenticated by the refresh token it revokes. The table in
§2 now lists all four exemptions. No client change is needed — this documents
what a working client must already do.

### 10.2 Stream token wire format (§3)

§3 said the token is "an HMAC-SHA256 over `user_id|expiry`, base64url-encoded",
which omits that the signed payload has to travel *with* the signature or there
would be nothing to verify it against. The exact construction is:

```
base64url_nopad( "<user_id>|<expiry_unix>|<hex(HMAC_SHA256(key, "<user_id>|<expiry_unix>"))>" )
```

The result is a single unpadded base64url blob needing no URL escaping. It is
**opaque to the client**: the app treats it as a bearer string, and the server
may change the construction without notice. Stream tokens are signed with a key
derived separately from the JWT secret, so a leaked media URL can never be
replayed against the JSON API.

### 10.3 `POST /admin/scan` — added

Rescanning the library on demand, rather than waiting for the scan interval.
Admin only; `403 forbidden` for anyone else.

- `POST /admin/scan` → `202` `{"started": true}`. Scans in the background.
- `POST /admin/scan?wait=true` → `200` `{"started": true, "result": {...}}`,
  blocking until the scan finishes. Intended for scripts and tests, not the app.
- `409 conflict` if a scan is already running.

The `result` object reports `scanned`, `added`, `updated`, `removed`,
`unchanged`, `errors`, `requests_completed` and `duration_s`.

### 10.4 Response shapes §6 left open

`POST /playlists/{id}/tracks` and `PUT /playlists/{id}/order` had no documented
response. Both return `200` with the same envelope as `GET /playlists/{id}`
(`{"playlist": {...}, "tracks": [...]}`), so a client that mutates a playlist
need not immediately re-fetch it. A client that ignores the body is equally
correct.

### 10.5 Pagination defaults outside §5

§5 fixed `limit` (default 50, max 200) for the library endpoints. The same
defaults apply to `GET /requests` and `GET /playlists`, which §4 and §6
mentioned without giving numbers. `GET /search` keeps its own documented
default of 25 and cap of 100. An out-of-range `limit` is clamped, not refused;
a non-numeric or negative one is `400 bad_request`.

### 10.6 `HEAD /tracks/{id}/stream`

Supported, returning the same headers as `GET` with no body, so a player can
learn the length and confirm `Accept-Ranges` before committing to a download.

### 10.7 Range request behaviour

Beyond the `206`/`Content-Range` requirement in §5, the server:

- answers `416` with `Content-Range: bytes */<size>` for a range starting at or
  past EOF;
- clamps an end offset past EOF rather than failing, which is what `AVPlayer`
  does when it guesses a buffer size;
- supports suffix (`bytes=-500`) and open-ended (`bytes=1000-`) ranges, and
  multi-range requests via `multipart/byteranges`;
- honours `If-Range`, `If-None-Match` and `If-Modified-Since`;
- ignores a `Range` header whose unit is not `bytes`, per RFC 9110 §14.2.

### 10.8 `/healthz` is served at both paths

§8 writes the endpoint as a bare `/healthz`, but §7 gives the base URL as
`https://<host>/api/v1`, so a client that resolves the documented path against
the documented base URL asks for `/api/v1/healthz`. Infrastructure probes —
container health checks, load balancers — conventionally want the unprefixed
path. Rather than force a choice, the server answers **both**, identically:

- `GET /healthz`
- `GET /api/v1/healthz`

Either is correct; clients need not change.

### 10.9 Request `art_url` for a request with no album yet

A request's `art_url` (`/requests/{id}/art`) serves the album cover once the
audio is in the library. Before that there is only the provider's own image, so
the endpoint answers `302` redirecting to it rather than proxying a third-party
URL through the server. Clients must follow redirects on artwork requests —
`URLSession` and `AVPlayer` both do by default. `404` when there is no artwork
at all, per §5.

### 10.10 The `video` result type and kind — added

Added with the YouTube provider. YouTube's catalogue is not artists and albums:
an upload is one piece of audio with a title and a channel and no release it
belongs to. Calling that an `album` would be a lie told to every client, so
`video` is a third value for a search result's `type` and a third `<kind>` in a
`ref` (`provider:youtube:video:<id>`).

For clients this changes nothing that was not already required:

- `type` is an opaque label for display. An unrecognised value renders as an
  album, it never fails to decode.
- `GET /search?type=video` is accepted; `type=album` is unchanged.
- A video is **requested** exactly like an album — `POST /requests` with the
  `ref` — and goes through the same status lifecycle.
- In the library a video becomes a single-track album, so `album_id`,
  `/library/albums/{id}` and streaming are all unchanged. There is no "video"
  anywhere in the library model, and no video is ever played: only the audio is
  downloaded.

Why a single-track album rather than an album named after the channel or a
bucket called "YouTube": the library is keyed on *(artist, album)* and an open
request records *(artist, title)*, which is what lets the scanner complete a
request without the provider's help (§9). A shared bucket album would never
match, and the request could never reconcile.

---

### 10.11 Access token lifetime, and the refresh reuse grace window

§2 specified a 15-minute access token and said a reused refresh token revokes
the family. Both are amended, because together they logged the user out every
15 minutes.

The iOS app fires several requests at once when it resumes. They all see the
same expired access token, and they all refresh with the same stored refresh
token. One of them rotates it; the rest arrive moments later holding a token
that was live when they started and is now spent. That is indistinguishable
from a replay by the old rule, so the family was revoked and the session was
destroyed — on every expiry, four times an hour.

Two changes:

- **The access token lives an hour** (`MYTUNES_ACCESS_TOKEN_TTL`, default
  `1h`). `expires_in` is `3600`. Four times fewer refreshes is four times fewer
  chances to race, and the cost is that a leaked access token is useful for an
  hour rather than 15 minutes — bearer access that cannot change a password or
  mint a refresh token.
- **A refresh token has a grace window** (`MYTUNES_REFRESH_GRACE`, default
  `10s`, `0` disables it). If the *immediate predecessor of the live token* is
  presented inside the window, the server returns **the same tokens the first
  call produced** — the same `access_token` and the same `refresh_token`, not a
  new pair. Nothing is minted and nothing is revoked, so concurrent refreshes
  converge on one chain.

Reuse detection is not weakened. The window applies only to the one token the
live one directly replaced, and only for those seconds:

| presented | within window | outcome |
|---|---|---|
| the live token | — | rotated normally |
| its immediate predecessor | yes | `200`, the successor's existing tokens |
| its immediate predecessor | no | `401`, every session revoked |
| anything further back in the chain | either | `401`, every session revoked |
| a token revoked by logout or a password change | either | `401`, every session revoked |

A token two or more rotations behind cannot be produced by one client's
concurrent burst, which is why the chain depth and not just the clock decides.

The window is in-memory, because a refresh token is persisted only as a
SHA-256 and writing plaintext successors to the database for ten seconds would
undo that. A server restart inside the window therefore answers a racing
refresh with `401` — but it does **not** revoke anything, so the client's
newest token still works and the session survives the retry.

Clients should still refresh single-flight: one refresh in flight at a time,
with the others waiting for its result. The window exists so that a client
which does not is merely inefficient rather than logged out.

### 10.12 A finished download is scanned immediately

§9 keeps the library scanner as the only thing that decides what is playable,
and nothing here changes that. What changed is when it is asked.

With `MYTUNES_SCAN_INTERVAL` at its `1h` default, a download that finished a
minute after a scan stayed at `importing` / "waiting for the library scan" for
the best part of an hour with the audio already on disk. So a provider that
reports it has finished writing now triggers a scan:

- A provider may report the path it wrote (relative to the music root) along
  with its status. The YouTube provider does, from the sidecar's own job record.
  It is optional and advisory; a provider that cannot say leaves it empty.
- With a path, only that directory is scanned. Without one, the whole library
  is. Either way the scan reconciles open requests exactly as the scheduled one
  does, so a request becomes `available` as soon as its audio is indexed.
- Scan requests are debounced (`MYTUNES_SCAN_DEBOUNCE`, default `2s`): ten
  downloads finishing together cost one scan, not ten.
- A directory scan prunes only that directory, and does not update the
  `last_scan` reported by `/healthz` — that remains the last full sweep.

The scheduled scan is unchanged and remains the backstop: this closes the
latency, it is not a new route to completion.

### 10.13 `GET /providers` — added, and `?provider=` on search

`docs/PLUGINS.md` specifies provider discovery, and this is where it lands in
the contract. `GET /api/v1/providers` is authenticated like the rest of the
JSON API and answers with the shape PLUGINS.md gives:

```json
{ "providers": [ { "name": "youtube", "display_name": "Songs",
    "healthy": true,
    "capabilities": { "search": true, "kinds": ["video"],
                      "request": true, "cancel": true, "progress": true } } ] }
```

Points the client depends on, which §8's `/healthz` provider list does not
give it:

- `providers` is always an array. A server with no providers answers `[]`; it
  is not an error, and it is how the app learns to be a pure library client.
- `providers[0]` is the **active** provider — the one that serves a search
  with no `provider=` parameter — and the rest follow in registration order.
  There is no `active` field; the order carries it, which is what lets a
  client default its source selector to the same provider the server would
  have picked.
- `display_name` is always non-empty. It is a configured override
  (`MYTUNES_PROVIDER_<NAME>_DISPLAY_NAME`), else the provider's own display
  name, else a presentable form of `name`. This matters because it is the only
  provider string a client may render.
- `capabilities` is **derived from the implementation**, never from a table of
  provider names: each operation is called with a dead context and throwaway
  arguments, and an `ErrUnsupported` answer — which §9 defines as permanent and
  structural — is reported as `false`. A provider that is merely *down* keeps
  its capabilities and gets `healthy: false`; capabilities describe what it is,
  health describes how it is. `kinds` lists the kinds a provider can both find
  and fetch, because a result that cannot be requested is a dead end.
- Clients must treat an absent or unrecognised capability as `false` and an
  unknown extra capability as ignorable, so a newer server cannot break a
  shipped app.

`GET /search` accordingly takes an optional `provider=<name>`, which is what
makes the source selector PLUGINS.md requires mean anything: with more than one
search-capable provider the client offers a choice and passes the chosen `name`
back verbatim. Omitting it keeps the previous behaviour exactly — the active
provider answers. A name that is not registered is `400 bad_request` (a stale
client list is a parameter error, not an outage); a provider that cannot search
is `503 provider_unavailable` as before.

### 10.14 Deleting from the library — added

`DELETE /library/tracks/{id}` and `DELETE /library/albums/{id}`. Both authenticated
like the rest of the JSON API, both `204 No Content` on success.

```
DELETE /api/v1/library/tracks/101   → 204
DELETE /api/v1/library/albums/7     → 204
```

| status | when |
|---|---|
| `204` | deleted |
| `404 not_found` | no such track or album — including a second delete of the same id, which is how a client learns its list is stale |
| `400 bad_request` | the id is not a positive integer |
| `500 internal` | the row's recorded path does not resolve to a regular file inside the music root (see "refusal" below) |

No response body. `DELETE /playlists/{id}` and `DELETE /requests/{id}` have the
same shape, and a body describing what cascaded would be a body no client
reads — the app updates its list from what it already knows.

#### Delete is a move to the trash, not an unlink

**This is the one thing a client may rely on and a deployment must understand.**
A deleted track's audio is *moved out of the music root* into a trash directory
under the data directory, and swept after a retention period. The gesture that
triggers a delete is a swipe on a phone; a mistap must not be able to destroy
music the user may have no other copy of.

- `MYTUNES_TRASH_DIR` — default `<MYTUNES_DATA_DIR>/trash`.
- `MYTUNES_TRASH_RETENTION` — default `720h` (30 days). Zero and negative are
  refused: a zero retention is unlink wearing a disguise.

The trash directory **must not be inside the music root**, and the server
refuses to boot if it is. The scanner indexes whatever audio it finds in the
music tree, so a bin inside it would be re-indexed on the next sweep and every
delete would silently undo itself a scan interval later.

One batch directory per delete, holding a `manifest.json` and the files under
their path relative to the music root:

```
<trash dir>/20261202T174500Z-3f9c1a/
    manifest.json
    files/Evan Honer/Foolin' Ourselves/Foolin' Ourselves.m4a
```

The manifest records when, by whom, which rows, and every file's original
absolute path, so restoring a batch is `cp -a files/. "$MYTUNES_MUSIC_ROOT"/`
and the next scan re-indexes it. The retention is enforced at the end of a full
library scan rather than on a timer of its own — one scheduled job, and a
server that is not scanning is not deleting either. `POST /admin/scan`'s
`result` gains a `trash_swept` count.

#### What a delete cascades into

A track row on its own is not the whole of a track. Everything that pointed at
it goes too, or the library grows entries that can never be cleared:

1. **The audio**, and the album's `cover.jpg` **when the album is left with no
   tracks**. A cover is kept while any track remains, and art embedded in a
   track file is not a separate file to move.
2. **The track row**, then **the album when it has no tracks left**, then **the
   artist when they have no albums left**.
3. **Every playlist entry**, across all users, with the playlist's positions
   renumbered so no gap is left in the ordering.
4. **Every favourite row**, across all users, and the play history.
5. **Any request pointing at a deleted album** becomes `cancelled` with
   `album_id` cleared. Not `failed` — nothing failed, a user withdrew the
   result — and `cancelled` is also the state that lets the same `ref` be
   requested again, which is what someone who deleted by accident does next.
6. **Empty directories** the audio left behind are removed, album then artist.
   Only genuinely empty ones: a folder still holding a log or another album is
   left exactly as it is.

#### A deleted track stays deleted

The scanner adds whatever audio it finds in the music root, so the only thing
that keeps a delete from being undone is that the file is *no longer in the
music root at all*. Nothing is marked as deleted and nothing needs to be:
absence is the mechanism. A full scan, a directory scan and `POST /admin/scan`
all leave a deleted track deleted.

The ordering is what makes that true under failure. Files move **before** rows
are removed. If the row removal then fails, the library has rows pointing at
files that are gone and the next scan prunes them — it heals. Rows first would
leave audio in the music tree that nothing refers to, and the next scan would
index it straight back in.

#### Refusal

Before anything is touched, each path is resolved and checked:

- it must be absolute and lexically inside the music root;
- it must be a **regular file**, never a symlink — moving the link would leave
  the audio in place for the next scan to re-index, and following it could move
  a file from anywhere on the filesystem;
- its **parent directory is resolved for real** (`EvalSymlinks`) and re-checked,
  because a path that is lexically inside the root can still resolve elsewhere
  through a symlinked directory.

Any of these fails the whole delete — a half-done delete is worse than a
refused one — and is logged with the offending path. The client sees
`500 internal`: a library row pointing outside the library is not the client's
fault and is not retryable.

A row whose file is **already missing** is not an error. The row is removed and
the delete succeeds: the point of the gesture is to make the entry go away, and
refusing because the audio had already gone would leave the user with a row
they cannot remove.

#### Who may delete

Any authenticated user, like the rest of the library API — not admin-only.
Playlists and favourites are the per-user layer and the library deliberately is
not; a household server whose second account cannot tidy up is a worse product.
What makes that safe is not a role check: it is the trash with its retention,
the confirmation in the client that names the track, and the manifest recording
who asked. A role check would only move the mistake, and would not make it
recoverable.

#### The write the server now needs

`docs/PLUGINS.md` says myTunes "keeps its own mount read-only — it reads and
indexes, it never writes media". That is amended, narrowly and deliberately:
**the only write myTunes makes to the music tree is moving a file a user
explicitly deleted out of it.** It still creates nothing there and modifies
nothing there; providers remain the only thing that writes *media*.

The practical consequence for a deployment is that the library mount can no
longer be `:ro` if delete is to work, and the server's uid needs write
permission on the directories it deletes from. A server that cannot write there
keeps working exactly as before — it scans, serves and streams; only the two
delete endpoints fail, and they fail loudly rather than silently doing nothing.

#### No bulk delete

There is deliberately no "delete everything", no multi-select and no
delete-by-artist. One track or one album at a time. The album endpoint exists
because an album is a thing a user points at and means; a sweep is not.

---

## 11. Volume equalisation

Two tracks in a row should be the same loudness. A library assembled from
whatever source had the audio will not be: a 2007 CD rip, a loudness-war
remaster and a YouTube rip of the same song can differ by 12 dB, and reaching
for the volume knob between every track is the single most noticeable way a
personal library feels worse than a streaming service.

### 11.1 What a client gets

Every track in every response may carry two extra fields:

```json
{
  "id": 412,
  "title": "Weird Fishes / Arpeggi",
  "gain_db": 2.4,
  "loudness_lufs": -16.4
}
```

- **`gain_db`** — the adjustment, in decibels, that brings this track to the
  server's loudness target. A client that equalises volume applies it; one that
  does not ignores it.
- **`loudness_lufs`** — the measurement it was derived from. The client has no
  use for it. It is there so a track that sounds wrong can be diagnosed from an
  API response instead of by re-running the analyser.

**Both are absent, not zero, when the file has not been measured.** This is the
part worth being careful about: `0` is a real answer meaning "already at the
target", and a client cannot tell "leave this alone" from "we don't know yet"
if both arrive as `0`. An unmeasured track plays at its own level, which is
what every client did before any of this existed.

`gain_db` is derived on read from the stored measurement and the configured
target, so changing `MYTUNES_LOUDNESS_TARGET_LUFS` takes effect on the next
request with no re-analysis.

### 11.2 How the gain is clamped

The server does not hand out `target - measured` and leave the consequences to
the client. Two clamps are applied first, both in `audio.Gain`:

- **Clipping.** The result may not push the track's true peak above −1 dBTP.
  Lossy codecs reconstruct a waveform that overshoots the samples they were
  encoded from, so a file peaking at exactly 0 dBFS on disk clips on decode;
  one decibel of headroom is the usual allowance. A quiet master that still
  peaks near full scale therefore gets less than the full boost, which is the
  correct answer rather than a compromise.
- **±12 dB.** Without a limit, a measurement taken from a nearly silent file —
  a long ambient intro, a mis-tagged fragment, a download that produced two
  seconds of nothing — asks for 40 dB of boost, and applying that to someone
  wearing headphones is genuinely dangerous. The clamp makes a bad measurement
  sound wrong rather than harmful.

A measurement outside the range a real master can occupy (above 0 LUFS, below
−60 LUFS, infinite, NaN) yields no gain at all.

The target is −14 LUFS by default, which is where the streaming services
converged. Deliberately not −23 LUFS (EBU R128 broadcast): broadcast has
headroom to spare and an audience that will not reach for the volume knob, and
a phone on a noisy bus has neither.

### 11.3 The analyser endpoints

myTunes cannot measure loudness itself. Integrated loudness means decoding
every sample of every file, and the server image is `FROM scratch` — a static
Go binary with no ffmpeg, no Python and no shell. Adding a decoder to it so it
could compute a number that never changes would trade the whole hardening
posture for a batch job, so the job runs outside and reports back.

The analyser is **a worker, not a user and not a provider.** It has no account,
it acquires nothing, it appears in no search, and it has no entry in
`/api/v1/providers`. It authenticates with a shared key — `X-Worker-Key` — and
these are the only two endpoints that accept one.

**Both routes are registered only when `MYTUNES_WORKER_KEY` is set.** A
deployment that does not run the analyser has nothing to probe, and answers
`404` rather than `401`.

#### `GET /api/v1/loudness/pending?limit=<n>`

```json
{
  "pending": [
    { "track_id": 412, "path": "/music/Radiohead/In Rainbows/04 ….m4a",
      "mtime": "2026-11-28T09:12:44Z" }
  ],
  "analysed": 118,
  "total": 142,
  "target_lufs": -14
}
```

"Pending" means never measured **or** measured before the file was rewritten —
the `mtime` comparison is what makes the second case work, because a transcode
or a retag in place changes a file's loudness and must invalidate what was
measured from the old bytes.

Ordered newest-scanned first: a library that has just gained an album gets it
measured before the analyser works back through files that have been sitting
unmeasured for a week. The ones you just asked for are the ones you are about
to play.

Paths are as the **server** sees them. The analyser is expected to mount the
same library, which is the assumption a provider's `destination` already makes.

#### `POST /api/v1/loudness`

```json
{ "results": [
    { "path": "/music/…/04 ….m4a", "mtime": "2026-11-28T09:12:44Z",
      "lufs": -16.4, "peak_dbtp": -0.9 }
] }
```

→ `200 {"stored": 24, "rejected": 1}`

At most 500 per request. Measurements are **validated, not trusted**: a wrong
figure becomes a gain, and a gain becomes someone's headphones at the wrong
volume.

A measurement that cannot be right is **dropped without failing the batch**.
The analyser is reporting honestly about a file it could not read, and failing
twenty-four good measurements over one bad file would stall the queue behind
it. A dropped file stays in the pending list, which is where an unmeasured file
belongs.

### 11.4 The failure mode is the point

Nothing here is on a request path. Stop the analyser and tracks keep their last
measurement. Never deploy it and tracks have no `gain_db`, so clients play
files at their own level. Delete the whole table and the library is unaffected.

A measurement is an enhancement to playback, never a precondition for it —
audio on disk is playable whether or not the thing that measured it still
exists, or was ever installed. That is the same rule providers follow, for the
same reason.

---

## 12. Playback handoff

See that you are listening somewhere else, and move the music to where you are
without losing your place. Spotify's "listening on" and "transfer to this
device", for a server that has no socket to the phone in someone's pocket.

### 12.1 Why it rides the heartbeat

A push channel would make a handoff instant. It would also mean a persistent
connection per device, a reconnect policy, and a second delivery path to keep
correct — a large amount of machinery for a feature whose whole job is measured
in seconds.

So everything travels on the heartbeat a playing client already has to send.
The response to `PUT /playback/state` tells a device whether it is still the
active one, and carries any instruction to take over. A handoff therefore
completes within one heartbeat interval rather than instantly, which for a
human walking between rooms is indistinguishable.

Clients should heartbeat **every 5 seconds while playing**, and immediately on
play, pause, track change, seek and resume from background. A client that is
not playing may heartbeat as little as once a minute; it only needs to be
visible in the device list.

### 12.2 `PUT /api/v1/playback/state`

```json
{
  "device_id": "A1B2C3D4-…",
  "device_name": "Austin's iPhone",
  "device_kind": "iphone",
  "track_id": 412,
  "position_ms": 45200,
  "is_playing": true,
  "source": "In Rainbows"
}
```

`device_id` is **generated by the client and stable across launches** — not a
hardware identifier, which the platform does not offer and which would be the
wrong thing anyway. A reinstall generating a new id is correct: its queue and
its position really are new.

```json
{
  "is_active": true,
  "devices": [ { "device_id": "…", "device_name": "Austin's iPhone",
                 "device_kind": "iphone", "track_id": 412,
                 "position_ms": 45200, "is_playing": true,
                 "is_active": true, "stale": false,
                 "is_this_device": true, "last_seen": "…" } ],
  "active_device": { "…": "only when it is not the caller" },
  "resume": { "track": { "…": "a full track object" }, "position_ms": 12500 }
}
```

- **`is_active: false` is the signal to pause.** It means the user moved the
  music to another device. This is the only thing a client has to act on to
  support handoff at all.
- **`resume`** means this device has been handed playback: start playing that
  track at that position. It is handed out **once** — a second heartbeat
  arriving behind the first will not get it — and the track arrives with its
  `stream_url` already filled, so there is no extra round trip before the
  music starts.
- A device collecting a `resume` is always told `is_active: true`. Saying
  otherwise in the same response that tells it to start playing would have it
  pause itself immediately.

A heartbeat is also a claim when nothing else owns playback, so the first
device to start playing after a server restart becomes active without having to
ask.

### 12.3 Positions are advanced to now

A device's reported position is **extrapolated to the moment of the request**
if it was playing when it reported. A client that hands off using the raw last
heartbeat would drop the user up to five seconds back in the song, which is the
exact thing this feature exists to avoid. The server does it rather than each
client, because the server is the only party that knows both timestamps on one
clock.

Two cases deliberately do not extrapolate:

- **A paused device** stays where it is.
- **A stale device** — one that has not reported for more than 45 seconds —
  reports its last known position unchanged, and reports `is_playing: false`
  whatever it last said. It has been killed, suspended or lost the network, and
  advancing its position by ten minutes would hand off to a point past the end
  of the track. `stale: true` says so explicitly.

`track_id` becomes `null` if the track is deleted, so a handoff is never
offered to a file that no longer exists.

### 12.4 `POST /api/v1/playback/transfer`

One endpoint for both directions, because they are the same intent — "play it
there instead" — and the direction is decided by whether the target is the
caller.

**Pull** (`to_device_id == from_device_id`) is "transfer to this device":

```json
{ "to_device_id": "mac-…", "from_device_id": "mac-…" }
```
→ `{ "is_active": true, "track": {…}, "position_ms": 45200, "from": {…} }`

The caller becomes active and is told what to play and where. It starts
playing locally; the old device stops when its next heartbeat says so.

**Push** (`to_device_id` is another device) is "listen on that device instead":

```json
{ "to_device_id": "mac-…", "from_device_id": "phone-…",
  "track_id": 412, "position_ms": 45500 }
```
→ `{ "is_active": false, "to": {…}, "position_ms": 45500 }`

The target becomes active and collects the instruction on its next heartbeat.
The caller is told `is_active: false` in this very response rather than having
to wait for its own heartbeat to learn what it just did.

`track_id` and `position_ms` are optional and fall back to the caller's last
report — but a client transferring playback knows its position better than its
last heartbeat does, so sending them is preferred. A push with nothing playing
and no `track_id` is a `400`: there is nothing to send.

An uncollected push **expires after two minutes**. Sending playback to a device
that turns out to be asleep should fail as a transfer, not have it lurch into
music an hour later.

### 12.5 `GET /api/v1/playback/devices?device_id=<mine>` and `DELETE /api/v1/playback/devices/{device_id}`

The list on its own, for a device picker, and forgetting a device. `device_id`
on the GET is optional and only sets `is_this_device`.

Devices not seen for 30 days are forgotten automatically on the scan tick.

### 12.6 Invariants

- **Exactly one device is active**, and it is the one that claimed most
  recently. This is a property of the ordering, not of a flag, so "two devices
  are both active" is not a state the data can be in.
- **Devices are per user.** One account's devices are invisible to another, and
  a transfer naming a device that is not yours is a `404`, not a `403` —
  it is not a device that exists as far as that account is concerned.

---

## 13. Alternatives and replacement

The copy in the library is a bad rip, the wrong mix, mono, clipped, eight
seconds short, or has an intro someone talked over. Hold the row, ask for
something better, and either take a copy alongside or swap it out.

### 13.1 `GET /api/v1/library/tracks/{id}/alternatives?limit=&provider=`

**It takes a track id, not a query, and that is the design decision.** The
client could build `"title artist"` itself and call `/search` — but then the
client would own what "an alternative" means, and would need a second opinion
about it for every provider. Naming a track it is looking at keeps the rule
that the client contains no provider knowledge (`docs/PLUGINS.md`).

```json
{
  "track":    { "…": "the track being replaced, echoed back" },
  "query":    "Weird Fishes / Arpeggi Radiohead",
  "provider": "youtube",
  "results":  [ { "ref": "provider:youtube:…", "type": "video",
                  "title": "…", "artist": "…", "duration_s": 318,
                  "requested": false } ]
}
```

- **`query`** is what was actually searched for, and it is in the response
  because a search that returns nothing useful is far easier to understand
  when you can see the words it used.
- The query is **title and artist, never the album.** An alternative to a song
  is the song, and pinning the search to the release it happens to sit in is
  what stops a provider finding the better copy that exists on a different one
  — which is the usual reason for looking. The album is used only when there
  is no artist at all.
- Results are annotated with `requested` exactly as `/search` is, so the UI can
  avoid offering something already on its way.
- The search asks for `all` kinds. There is no "track" kind in the provider
  contract — a catalogue is artists, albums and videos — and one song arrives
  as whichever of those its provider models it as.
- A client should offer this **only when a provider reports `search`**
  (`GET /providers`). With no such provider the menu item does not exist,
  because the feature does not.

### 13.2 Requesting a replacement

The same `POST /api/v1/requests`, with one extra field:

```json
{ "ref": "provider:youtube:…", "replaces_track_id": 412 }
```

The track is checked **at request time**, so a bad id is a `404` the user gets
an answer to rather than a download that succeeds and then silently replaces
nothing. Requests carry `replaces_track_id` in their responses, so a client can
show a pending replacement as such instead of as an unexplained duplicate
request for something already in the library.

Omit the field and it is an ordinary request: you get both copies.

### 13.3 What happens when it arrives

**The original is never deleted until the replacement is actually in the
library.** Everything about the implementation exists to enforce that, and the
order is not negotiable:

1. **Identify** the new track in the delivered album.
2. **Transplant** playlist places and favourites onto it.
3. **Delete** the original, moving its audio to the trash.

Every failure before step 3 leaves the library exactly as it was. The worst
outcome of a replacement going wrong is a duplicate the user can see and
remove; the outcome this must never produce is a library that lost a track in
exchange for nothing.

It runs on the scan tick rather than at the moment a request completes, because
a request can be completed by either route — the library scanner matching audio
on disk, or the provider poller reporting `available` — and neither knows which
track the new audio became. By the tick, the file has been scanned and has a
row.

#### Identifying the replacement, and refusing to guess

Matching is on the normalised title (lowercased, non-alphanumerics dropped), in
passes from strict to loose:

1. A **one-track album** is unambiguous whatever it is called. This is the
   common single-track provider result, and insisting on a title match here
   would reject correct replacements whose title the provider spelled
   differently.
2. **Exactly one** exact normalised match.
3. **Exactly one** candidate that contains the target or is contained by it —
   "Weird Fishes" against "Weird Fishes / Arpeggi".

There is no fuzzy-distance pass. That is where a replacement quietly deletes
the wrong song, and the cost of giving up is a duplicate. Two equally good
matches give up rather than flip a coin.

When no match can be made, the replacement is **abandoned permanently** —
`replaces_track_id` is cleared and `status_detail` says why — rather than
re-matched on every scan for the life of the database. The user has both copies
and can choose.

#### What moves, and what does not

Playlist membership and favourites move, **with their positions**: replacing a
track with a better copy must not drop it out of the four playlists it was in.
A playlist already holding both ends up with one entry, not two. Favourites
move for every user who had one. Any device parked on the old track follows it,
so a handoff straight after a replacement does not point at a file that is
about to be deleted.

Play history stays on the old row. It records what was played, which is a fact
about the past.

#### Degrading without a trash bin

A deployment with no `Remover` configured still downloads the replacement,
still transplants playlists and favourites, and simply leaves the original
alone — the user has both copies. That is the right behaviour for a server that
cannot delete safely, and it is not an error.

If the original is deleted by hand while the replacement is still downloading,
the request becomes an ordinary request (`replaces_track_id` is set to null by
the foreign key), not a swap with nothing to swap.

---

## 14. Family accounts

The admin creates the household's accounts and decides what music each child
can see. Every account is one of three roles:

| Role | Library | Search & request | Delete | Manage accounts & sharing |
| --- | --- | --- | --- | --- |
| `admin` | everything | yes | yes | yes |
| `member` | everything | yes | yes | no |
| `child` | **only what is shared with it** | no | no | no |

`User` objects carry `role` alongside `is_admin`, which is kept for older
clients and is always exactly `role == "admin"`.

### 14.1 What a child sees

**A child sees a track only if an admin shared it** — the track itself, its
album, or a playlist containing it. Albums and artists are visible exactly when
they contain a visible track, and their counts and durations are of the tracks
the child can see: a child shown "12 tracks" with three listed beneath would be
told something the screen then contradicts.

This is enforced in the SQL of every library query, not in the handlers. A
handler check is one per endpoint, and the endpoint added next year is the one
that forgets it — silently, because a child seeing the whole library looks,
from the child's side, exactly like a child seeing theirs. Down in the store
there is one definition, and every single-track path (stream, favourite,
history, handoff, alternatives) loads through `GetTrack` first, so an unshared
track is a `404` on all of them. Artwork follows the same rule: a cover is not
the music, but fetching any album's art by id would be a way to enumerate a
library the child was deliberately not given.

Anything the child cannot see is **`404`, never `403`**, so ids cannot be used
to learn what exists.

A child's own playlists and favourites keep tracks that are later unshared —
sharing them again brings them back — but do not show them.

A child's `GET /providers` is an empty list, in the same shape as a server with
no providers. The apps build Search and Requests from that list
(`docs/PLUGINS.md`), so a child's app has no Search tab and no client code
knows about children. The search, request, delete and alternatives endpoints
refuse a child with `403` as well; the empty list is what keeps the UI from
offering what would be refused.

### 14.2 Role is read on every request

The access token says *who*; the database says *what they may do*. Every
authenticated request reloads the account, so changing a role takes effect on
the account's very next request — the same access token sees the new library
immediately. Deleting an account signs it out at once rather than when its
token expires. A role change also revokes the account's refresh tokens.

### 14.3 Admin endpoints

All require an admin.

- `GET /admin/users` → `{"accounts": [{…user, "created_at", "has_password", "identities": ["google"], "shares": 3}]}`, admins first.
- `POST /admin/users` `{username, display_name?, password?, role?, email?}` → `201` user.
  Username: 2–40 letters, digits, `.`, `_`, `-`. Role defaults to `member`.
  The password is optional **only** when the account has an email and an OIDC
  provider is configured; an account with neither could never sign in, and
  creating one is always a mistake.
- `PATCH /admin/users/{id}` `{display_name?, role?, email?, password?}` → user.
  A new password signs the account out everywhere.
- `DELETE /admin/users/{id}` → `204`. Not yourself.
- `DELETE /admin/users/{id}/identities/{provider}` → `204`.

**The last admin cannot be demoted or deleted** (`409`). A household server
with no admin has nobody who can create an account or reset a password, and the
only way back is editing the database by hand.

Emails are unique, case-insensitively, among accounts that have one.

### 14.4 Sharing

- `GET /admin/users/{id}/shares` → `{"shares": [{kind, id, title, subtitle, album_id?, art_url?, created_at}]}`
- `POST /admin/users/{id}/shares` `{"kind": "track"|"album"|"playlist", "id": 12}` → `204`. Idempotent.
- `DELETE /admin/users/{id}/shares/{kind}/{id}` → `204`.
- `GET /admin/shares?kind=album&id=12` → `{"user_ids": [4, 7]}`, for a share sheet's checkmarks.

Albums and tracks can only be shared with **children** — an adult already sees
the whole library, so the share would succeed and change nothing, which reads
as a bug. **Playlists** can be shared with anyone. A shared playlist appears in
the recipient's `GET /playlists` with `"shared": true` and is **read-only** for
them: it can be played, not renamed, reordered, added to or deleted. Tracks the
admin adds to it later reach the recipient at once — which is the natural way
to hand a child "car songs".

---

## 15. Signing in with OIDC

Username and password is the default and is always available. An admin can add
any number of OpenID Connect providers — Google, Authentik, Authelia, Keycloak,
Pocket ID, anything with a discovery document — and each appears as a button on
the sign-in screen.

### 15.1 Configuration

```sh
MYTUNES_PUBLIC_URL=https://mytunes.example.com
MYTUNES_OIDC_PROVIDERS=google,pocket-id

MYTUNES_OIDC_GOOGLE_ISSUER=https://accounts.google.com
MYTUNES_OIDC_GOOGLE_CLIENT_ID=…
MYTUNES_OIDC_GOOGLE_CLIENT_SECRET=…
MYTUNES_OIDC_GOOGLE_DISPLAY_NAME=Google        # optional
MYTUNES_OIDC_GOOGLE_SCOPES=openid email profile # optional, this is the default
MYTUNES_OIDC_GOOGLE_AUTO_CREATE=child           # optional: member or child

MYTUNES_OIDC_POCKET_ID_ISSUER=…                 # a dash becomes an underscore
```

Register **`{PUBLIC_URL}/api/v1/auth/oidc/{name}/callback`** as the redirect URI
with each provider, exactly. Provider names are lowercase letters, digits and
dashes, and are stored in linked identities — renaming one orphans every
identity linked through it.

Discovery happens on first use, not at boot: a provider that is down is a
button that fails when tapped, never a server that will not start. A provider
missing its issuer or client id fails the boot loudly instead, because a
half-configured button is worse than a server that says what is missing.

### 15.2 The flow

```
app ──GET /auth/oidc/{p}/start?code_challenge=…&redirect_uri=mytunes://auth/callback──▶ myTunes
myTunes ──302──▶ provider's sign-in page
provider ──302──▶ GET /auth/oidc/{p}/callback?code=…&state=…  (on myTunes)
myTunes: exchange code with the client secret, verify the ID token
myTunes ──302──▶ mytunes://auth/callback?code=<one-time>
app ──POST /auth/oidc/exchange {code, code_verifier}──▶ myTunes ──▶ ordinary session
```

- **myTunes is a confidential client.** The client secret lives on the server;
  the app never sees it or any provider token, so there is nothing in the app
  to extract.
- **Two PKCE legs.** The app's challenge protects the one-time code on its way
  back through a custom URL scheme — any app can register `mytunes://`, so the
  code may be intercepted, but it is useless without the verifier that never
  left the app that started the sign-in. myTunes's own PKCE toward the provider
  protects the provider's code on its way back to the server.
- **The ID token is verified** — signature against the provider's published
  keys, issuer, audience, expiry — and its nonce must be the one this server
  sent, which binds it to this sign-in.
- `state` is single use and stored hashed; a pending sign-in lives 10 minutes.
  The one-time code lives 2 minutes, is stored hashed, and is **spent before
  the verifier is checked**: a wrong verifier burns the code, so whoever is
  guessing gets one try.
- `redirect_uri` must **exactly** match the allowlist (default
  `mytunes://auth/callback`; `MYTUNES_OIDC_APP_REDIRECTS` to change). A prefix
  match is how `mytunes://auth/callback.evil.example` gets through.
- `code_challenge_method` must be `S256`; `plain` would make the challenge the
  verifier.

On failure the app is sent back with `?error=` and a human
`error_description`: `cancelled`, `no_account`, `verification_failed`,
`provider_error` or `server_error`.

### 15.3 Which account an identity signs in as

In order, stopping at the first that applies:

1. **An identity already linked** — by the provider's `sub`, which is stable,
   never by email, which is not. Change your email at Google and you still land
   on your account.
2. **A *verified* email matching an account's email** — link it, then sign in.
   This is the normal first sign-in: the admin creates the kid's account with
   their email, the kid taps "Sign in with Google". **An unverified email is
   never trusted for this**; anyone can type one into a self-hosted provider.
3. **The provider has `AUTO_CREATE`** — create an account with that role.
   Member or child, **never admin**: an identity provider deciding who
   administers this server is a privilege escalation waiting for a
   misconfigured tenant, and the server refuses to boot with it.
4. **Otherwise no account**, and the message says to ask whoever runs the
   server — on an invite-only household server, that is the actual next step.

`GET /auth/methods` (public) → `{"password": true, "oidc": [{"name": "google", "display_name": "Google"}]}`
tells the sign-in screen what to draw. `password` is always `true`: a server
that only allowed OIDC would lock its admin out the first time the provider was
down.

---

## 16. MCP for agents

`/mcp` lets an AI agent — Claude, an editor, anything that speaks the Model
Context Protocol — search, request and organise the library on someone's
behalf. Add `https://<your server>/mcp` as a connector; the agent sends you to
a myTunes sign-in page, and from then on it acts as you.

### 16.1 What an agent can do

Exactly what the account can do in the app, and nothing more. Every tool
reloads the account and goes through the same store calls and shared helpers
as the HTTP API, so the library visibility rule (§14.1) and the role checks
apply unchanged — there is no agent-specific permission system to get wrong.
A child's agent sees only what was shared with the child and cannot search
the catalog, request or delete.

| Tool | |
| --- | --- |
| `library_overview` | Who the agent is acting as, what it may do, library size, catalog sources. |
| `search_library`, `list_albums`, `get_album`, `list_artists` | Browsing. |
| `list_favorites`, `set_favorite` | This account's favourites. |
| `list_playlists`, `get_playlist`, `create_playlist`, `add_to_playlist`, `remove_from_playlist`, `rename_playlist`, `reorder_playlist`, `delete_playlist` | This account's playlists; shared ones are read-only. |
| `search_catalog`, `add_to_wanted`, `list_wanted`, `remove_from_wanted` | Getting new music (§4). `request_music`, `list_requests` and `cancel_request` are the same three tools under their names from before Wanted, kept so existing setups keep working. |
| `recommend_music`, `get_mix` | What to listen to, from the library and this account's listening (§19): albums to rediscover, mixes and radio, and music by artists they play that is not in the library yet. |
| `find_alternatives` | A better copy of a track, swapped in via `add_to_wanted`'s `replaces_track_id`. |
| `delete_track`, `delete_album` | To the trash, recoverable for 30 days — but gone from the library for everyone. Marked destructive, so clients ask before calling. |

Results are compact on purpose: every byte a tool returns is spent from the
agent's context, and stream URLs and file sizes are noise to something
organising playlists. Errors are sentences meant for the agent to act on
("track_ids must be exactly the playlist's current tracks… call get_playlist
for the current list").

The transport is stateless streamable HTTP with JSON responses: no session is
held in the process, so a restart or deploy never drops a connected agent.

### 16.2 Authorization

myTunes is its own OAuth 2.1 authorization server for `/mcp`, which is what
the MCP authorization spec asks of a remote server. A client finds everything
by discovery:

1. `POST /mcp` without a token → `401` with
   `WWW-Authenticate: Bearer resource_metadata=".../.well-known/oauth-protected-resource/mcp"`.
2. Protected-resource metadata (RFC 9728) names this server as the
   authorization server.
3. `/.well-known/oauth-authorization-server` (RFC 8414) lists the endpoints.
4. `POST /oauth/register` — dynamic client registration (RFC 7591).
5. The browser goes to `/oauth/authorize`: the **web login page**, which names
   the agent, says what it will be able to do and where it will return, and
   asks for the username and password.
6. `POST /oauth/token` exchanges the code with PKCE for tokens.

Why username and password rather than the OIDC providers: those are optional,
and a server with none must still be able to connect an agent.

**The login page has no cookie session.** Every authorization asks for the
password. That costs a few keystrokes on the rare occasion someone connects an
agent, and buys a page with no ambient authority for a cross-site request to
borrow. It cannot be framed, runs no scripts, and shares the app sign-in's
rate limit and constant-time password check.

The rest, briefly:

- **Public clients and PKCE (S256) only.** A secret baked into a desktop app is
  not a secret; registration answers `token_endpoint_auth_method: none`.
- **Redirect URIs**: https, loopback http, or an app's own scheme (RFC 8252).
  Loopback matches any port, as RFC 8252 requires for native apps; everything
  else matches exactly. A bad client or redirect is shown as a page, never
  redirected to — that is how an authorization server becomes an open redirect.
- **Codes** are single use, five minutes, hashed, and bound to the client, the
  redirect URI and the PKCE challenge. A wrong verifier burns the code.
- **Tokens are opaque and hashed**, not JWTs, so revoking one is immediate:
  access tokens last an hour, refresh tokens 30 days and rotate on every use.
  They are audience-bound to `/mcp` (RFC 8707 `resource` is checked), and an
  app access token does not open `/mcp`.
- The authorization response carries `iss` (RFC 9207).
- Unused registrations are swept after a day, since registration is
  unauthenticated by design.

### 16.3 Connected agents

Each person sees the agents they connected under Settings › Connected Agents,
with when each was last used, and can disconnect any of them — its tokens stop
working on the next call.

- `GET /api/v1/me/agents` → `{"agents": [{id, name, created_at, last_used_at}]}`
- `DELETE /api/v1/me/agents/{id}` → `204`

Authorizing the same agent again refreshes its entry rather than adding a
second. Deleting an account disconnects all its agents.

`/mcp` and its OAuth endpoints exist only when `MYTUNES_PUBLIC_URL` is set,
because the issuer and the resource are named by it.

---

## 17. Noticing changes

`GET /api/v1/sync` → `{"library": "…", "playlists": "…", "favorites": "…", "requests": "…", "wanted": "…"}`

`wanted` is `requests` under its new name (§4) and always equal to it.

An opaque fingerprint per area, as the caller sees it. Clients poll it — the
apps every 15 seconds and on returning to the foreground — and reload only the
areas whose fingerprint moved. A quiet library costs one tiny request a
quarter-minute; nothing reloads that did not change.

The fingerprints are **derived from the data, not kept as counters**. A
counter has to be bumped by every write that matters, and the write added next
year is the one that forgets — leaving a list that silently stops updating.
Computed from the rows there is nothing to forget: an agent editing a playlist
over MCP, another device favouriting a song, a request finishing on the
poller, an admin sharing an album with a child all move a fingerprint because
they change the data. A child's library fingerprint is of their shared music,
so sharing something with them is a change they are told about.

Compare fingerprints only for equality; their contents mean nothing.

## 18. Music videos

A song can have its music video beside it. The server finds and fetches the
video on request; the apps decide when it is worth playing. That split is the
design: whether a video is worth its data — Wi-Fi or cellular, Low Data Mode,
the person's own setting — is something only the device knows, so the API
offers the video and never chooses for the client.

Videos need the `mytunes-ytdl` sidecar (`MYTUNES_YTDL_URL`), which does the
fetching. With it configured they are on; `MYTUNES_VIDEOS=false` turns them
off and leaves the sidecar serving the `youtube` provider.
`GET /api/v1/providers` says `"videos": true` when this account can ask for
them — never for a child account, which can still watch any video already in
the library on a song it can see.

### 18.1 On a track

Every track object may carry a `video`:

```json
"video": {
  "status": "available",
  "stream_url": "/api/v1/tracks/42/video",
  "width": 1920, "height": 1080, "duration_s": 244, "size": 92540179
}
```

Absent when nobody has asked. Otherwise `status` is one of:

| status | meaning |
|---|---|
| `searching` | looking for the official video |
| `downloading` | found, and being fetched; `progress` is 0.0–1.0 |
| `available` | playable at `stream_url` |
| `not_found` | nothing found was a good enough match; `error` says so |
| `failed` | found, but it could not be fetched; `error` says why |

A client plays a video only when `status` is `available`, and treats every
other status as "this song has no video yet".

The library fingerprint in `GET /sync` (§17) moves whenever a video's status
does, so a video that finishes downloading appears without a reopen.

### 18.2 Endpoints

- `POST /api/v1/library/tracks/{id}/video` — find this song's video. `202`
  with `{"video": …}` when a search started; `200` with the same shape when it
  was already available or under way, which is left alone. Asking again after
  `not_found` or `failed` searches afresh. `403` for a child account, `404`
  when the server has no videos.
- `POST /api/v1/library/albums/{id}/videos` — the same for every song on the
  album. `202` with `{"requested": n, "tracks": m}`.
- `DELETE /api/v1/library/tracks/{id}/video` — remove the video and keep the
  song. The file goes to the trash like a deleted track. `204`.
- `GET|HEAD /api/v1/tracks/{id}/video` — the video itself, on the same terms
  as `/stream`: a Bearer token or `?token=`, and `Range` requests.

### 18.3 What is fetched

One MP4 per video: H.264 video and AAC audio — the pair AVPlayer on every
iPhone and Mac and ExoPlayer on every Android phone decode in hardware — no
taller than `MYTUNES_VIDEO_MAX_HEIGHT` (1080 by default), with its index at the
front of the file so a player starts after the first few hundred kilobytes.
Roughly 60 to 120 MB a song at 1080p; 720 about halves it.

Choosing the upload is conservative, because a wrong video is worse than none:
the title has to name the song and the title or channel the artist; lyric
videos, Art Tracks, live takes, covers, remixes and visualisers are refused;
and the length has to be close to the song's. Among what is left, the artist's
own channel and "official video" win.

Deleting a song deletes its video. Videos are filed under the music root in
`.mytunes-video/`, which the scanner skips — `.mp4` is also an audio container,
and a video in plain sight would be indexed as a second copy of the song.

### 18.4 What the apps do

Modelled on the big streaming services:

- **Settings › Music Videos**: *Wi-Fi only* (the default), *Wi-Fi and
  cellular*, or *Off*. A network the system calls expensive or constrained —
  a phone hotspot, Low Data Mode, Android's Data Saver — counts as cellular.
- When the song playing has a video and the network allows it, Now Playing
  shows the video in place of the artwork, and the video's soundtrack is what
  plays, from the same second. A button switches between video and audio.
- Leaving Wi-Fi mid-video switches back to the audio at the same second. So
  does going to the background: a video nobody is looking at is data spent
  for nothing.
- Offline copies are audio only.

## 19. Home, mixes and recommendations

A home screen in the spirit of the big streaming services, made only from what
the server already knows: this household's library, each account's play history
(`POST /history`, §6), favourites and playlists. There is no outside metadata
service — no genres, no audio analysis, no one else's listening. The one thing
that reaches outside is **suggestions**: music by artists you play that is not in
the library, found through the configured provider's search, ready to add to
Wanted in one tap.

Every list respects the account's visibility (§14): a child's home screen is
made of shared music, and has no suggestions and no Wanted.

**The library is everyone's; your songs are yours.** The library is every song
on the server, whoever added it. An account's own songs are the ones it has
made its own: songs it **liked**, songs in **its playlists**, and songs it
**asked for** (a request of its own that arrived, the song itself or the whole
album asked for). Its plays, picks and skips (§22.4) are listening, not
ownership: they rank what comes up, but playing something on a shared server
doesn't make it yours. Everything "your" on the home screen (top artists,
Forgotten Favourites, suggestions, Because you listen to …) is built from an
account's own songs and listening; the rest of the library is there to
discover (Library Discovery, Fresh Additions, Rediscover's never-played
albums, cold-start mixes). Apps say "the library" for the shared library and
keep "your" for likes, playlists, Wanted and listening.

### 19.1 Cost on a large library

Nothing here scans the library or a person's whole history. The server reads a
fixed window of the newest rows (the last 10,000 plays, the last 2,000
favourites) through indexes, samples the album id range with index probes to
find music never played, and loads the rest by id. The result is cached per
account until that account plays something new, a favourite changes, a scan
adds or removes albums, the day turns over, or 15 minutes pass. "Fans also
like" is a household graph rebuilt at most every six hours from the newest
20,000 plays and playlist entries. Suggestions are provider searches run in the
background, two at a time, and cached per artist for a day; a request never
waits for one.

### 19.2 `GET /api/v1/home`

→ `200`. Every list is present and may be empty; a client hides a row whose list
is empty, and must ignore keys it does not know.

```json
{
  "generated_at": "2026-12-07T18:00:00Z",
  "favorites_count": 128,
  "recently_played": [ Album ],
  "jump_back_in": [ Album ],
  "mixes": [ Mix ],
  "top_artists": [ Artist ],
  "fans_also_like": { "artist": Artist, "items": [ Artist ] },
  "rediscover": [ RecAlbum ],
  "recently_added": [ Album ],
  "suggestions": [ Suggestion ],
  "suggestions_status": "ready",
  "wanted": [ Request ],
  "wanted_open": 3
}
```

| key | what |
|---|---|
| `favorites_count` | for a Liked Songs tile, which opens `GET /library/favorites` |
| `recently_played` | the newest distinct albums played, up to 8 — the tile grid under the greeting |
| `jump_back_in` | the next albums back in history, up to 12 |
| `mixes` | "Made for you" (§19.3) |
| `top_artists` | who this account plays most, recent plays weighted higher, up to 10. Empty until there is history |
| `fans_also_like` | "Because you listen to *artist*": artists that go with one of the top three, rotating daily. `null` when there is not enough to say |
| `rediscover` | the first page of §19.5 |
| `recently_added` | the newest albums in the library, up to 12 |
| `suggestions`, `suggestions_status` | the first page of §19.6 and its status |
| `wanted`, `wanted_open` | open Wanted items (not available, failed or cancelled), newest first, up to 10; and how many are open in all |

The greeting ("Good evening") is the client's: only it knows the person's time
of day.

### 19.3 Mixes

```json
{
  "id": "daily-1",
  "kind": "daily",
  "title": "Daily Mix 1",
  "subtitle": "Radiohead, Portishead, Massive Attack and more",
  "art_urls": ["/api/v1/albums/12/art", "/api/v1/albums/40/art"],
  "track_count": 50
}
```

`art_urls` holds up to four album covers for a collage; draw one if there is
only one. `kind` is one of the values below, and **a client must treat an
unknown kind like `daily`**.

| kind | id | what |
|---|---|---|
| `daily` | `daily-1` … `daily-6` | built around one of your top artists and the artists that go with it; new each day |
| `on_repeat` | `on-repeat` | most played in the last 30 days |
| `forgotten` | `forgotten` | played a lot or favourited, not heard for two months |
| `fresh` | `fresh` | unplayed songs from albums added in the last 30 days |
| `discover` | `discover` | songs in the library never played, leaning to artists you like; new each week |
| `artist_radio` | `artist-<artist id>` | an artist and the artists that go with it; different each time |
| `track_radio` | `track-<track id>` | artist radio that starts with that song |

A mix appears on the home screen only when it has at least 5 songs. Radio is
not on the home screen; the apps offer it on artist pages and track menus.

### 19.4 `GET /api/v1/mixes/{id}`

→ `200` `{"mix": Mix, "tracks": [ Track ]}`, tracks in play order. A daily or
home mix is the one the home screen described, for the whole day. → `404` for an
id that is not a mix for this account (including a home mix that has dropped
below five songs).

### 19.5 `GET /api/v1/recommendations/rediscover?limit=&offset=`

→ `200` `{"items": [ RecAlbum ], "total": n}`. Albums in the library worth coming
back to, best first: ones played a lot but not for a month or more, ones holding
favourites that have not been played lately, and ones never played — by artists
you like first, then from anywhere. A RecAlbum is an Album with one more key:

```json
{ "id": 12, "title": "Mezzanine", "artist": "Massive Attack", …, "reason": "You played this 14 times, last in March 2026" }
```

`reason` is a short line for a person; show it as the subtitle.

### 19.6 `GET /api/v1/recommendations/suggestions?limit=&offset=`

→ `200` `{"items": [ Suggestion ], "total": n, "status": "ready"}`. Music not in
the library, by artists you play. A Suggestion is a search result (§4) with one
more key, `because`: the library artist it was found through. Add one to Wanted
with `POST /wanted {"ref": "…"}`; it then leaves this list.

`status`:

| status | meaning |
|---|---|
| `ready` | every lookup has finished |
| `pending` | lookups are running in the background; ask again in a few seconds (the apps retry once, after about 5 seconds) |
| `unavailable` | nothing will be suggested: a child account, or no provider here can search. Hide the row |

Suggestions need history: with no plays and no favourites the list is empty and
`ready`.

### 19.7 `GET /api/v1/library/artists/{id}/related?limit=`

→ `200` `{"items": [ Artist ], "total": n}`, up to 20, best first. "Fans also
like" for an artist page: artists this household listens to in the same
sittings (plays with no gap over 30 minutes) or files into the same playlists,
normalised so the most played artist in the house is not related to everyone.
Empty for an artist nobody has played alongside anything yet.

### 19.8 What the apps do

- **Home** is the first tab and where the app opens. Library, Search, Wanted and
  Playlists keep their tabs.
- The greeting and the tile grid: Liked Songs first when there are favourites,
  then `recently_played`. A tile plays or opens its album.
- Then, each row hidden when empty: Made for you (mixes), Jump back in, Your top
  artists, Because you listen to …, Rediscover (with *See all* paging
  §19.5), You might like (each with a one-tap **Want** button; hidden when
  `unavailable`), Recently added, and Wanted (open items with their progress,
  linking to the Wanted tab).
- Artist pages get a **Radio** button (`artist-<id>`) and a Fans also like row
  (§19.7). Track menus get **Start radio** (`track-<id>`).


## 20. Finding new music: catalog artist and album pages

Catalogs are music databases the server can look things up in: **MusicBrainz**
(complete discographies, with covers from the Cover Art Archive), **Deezer**
(artist photos, popular songs, albums and singles, related artists) and
**Last.fm** (popular songs and similar artists from listening data, bios; needs
`MYTUNES_LASTFM_API_KEY`). They let a person search for any artist, open their
page, see their songs and albums, and add a song, an album or the whole artist
to Wanted.

Catalogs are plugins (docs/PLUGINS.md, "Catalog plugins"). They are **off until
an admin turns one on** (§20.7), because every artist search goes to that
service. The apps name none of them: they only see the shapes below.

A catalog only describes music. Wanting something from it creates ordinary
Wanted items (§4) through the configured providers, so progress, cancelling and
completion work as they do for anything else.

Every route here is for signed-in users who are not child accounts: a child gets
`403 forbidden` (and an empty list from §20.1). With no catalog on, the
browsing routes answer `404 not_found`. A catalog that is slow or down answers
`503 provider_unavailable` with a message to show.

### 20.1 `GET /api/v1/catalogs`

```json
{ "catalogs": [ { "name": "musicbrainz", "display_name": "MusicBrainz" } ],
  "can_want": true }
```

The catalogs that are on, first the one artist search uses. An empty list means
the app shows none of §20 (no Artists results in Search, no Discography button).
`can_want` is false when no provider can download, or for a child: show pages
without Want buttons.

### 20.2 Shapes

**Refs** are opaque strings (`catalog:<name>:<kind>:<id>`), passed back as they
are in a `ref` query parameter (URL-encode it).

**Artist**
```json
{ "ref": "catalog:deezer:artist:399", "name": "Radiohead",
  "disambiguation": "", "image_url": "https://…", "mbid": "",
  "fans": 4137896,
  "library_artist_id": 12,
  "wanted": null }
```
`image_url` may be empty. `library_artist_id` is set when the library has this
artist (offer "Open in the library"). `wanted` is `{"id","status"}` when the
artist is on the user's Wanted list.

**Album**
```json
{ "ref": "catalog:musicbrainz:album:b139…", "title": "OK Computer",
  "artist": "Radiohead", "artist_ref": "catalog:…", "year": 1997,
  "type": "album", "art_url": "https://…", "track_count": 12, "mbid": "b139…",
  "library_album_id": null,
  "wanted": { "id": 41, "status": "downloading" } }
```
`type` is one of `album`, `ep`, `single`, `compilation`, `live`. `art_url` may
be empty or may not load (some albums have no cover): show a placeholder.
`library_album_id` set → the library has it (open it, don't offer Want).

**Track**
```json
{ "title": "Airbag", "artist": "Radiohead", "album": "OK Computer",
  "album_ref": "catalog:…", "art_url": "https://…", "duration_s": 284,
  "disc": 1, "position": 1,
  "library_track_id": null, "library_album_id": null, "wanted": null }
```
`library_track_id` set → play that track instead of offering Want.

`wanted` on an album or a track is set only by a Wanted entry of the same kind:
wanting the album *Kid A* doesn't mark its title song as wanted, and wanting a
song doesn't mark an album of the same name.

### 20.3 `GET /api/v1/catalog/search?q=&limit=`

→ `{"artists": [ Artist ]}`, best match first (default 12, at most 30). Search
shows these after the library's own results, as **Artists**.

### 20.4 `GET /api/v1/catalog/artist?ref=`

```json
{ "artist": Artist, "bio": "…",
  "top_tracks": [ Track ], "albums": [ Album ], "related": [ Artist ],
  "can_want": true }
```

`albums` is the discography, newest first; group it by `type` (Albums, Singles
and EPs, then Live and compilations). `top_tracks` (popular songs), `related`
(fans also like) and `bio` may be empty. When the catalog that owns the artist
lacks a photo, popular songs, related artists or a bio, the server fills them in
from the other catalogs that are on, so these lists can carry refs from more
than one catalog. Every ref still works.

The first visit to an artist can take a few seconds (MusicBrainz allows one
request a second). After that the page is cached for a day, and searches for an
hour.

### 20.5 `GET /api/v1/catalog/album?ref=`

```json
{ "album": Album, "tracks": [ Track ], "can_want": true }
```

### 20.6 `GET /api/v1/catalog/lookup?artist=<name>`

→ `{"artist": Artist}` for the catalog artist with exactly this name, or `404`.
The library's artist page uses it for a **Discography** button that opens §20.4.

### 20.7 `POST /api/v1/catalog/want`

A song:
```json
{ "track": Track }
```
Send the track object as the page gave it. The server reads `title`, `artist`
and `album` and ignores the rest.

An album or an artist:
```json
{ "ref": "catalog:…:album:…" }
```

Every song in a §21 mix that the library doesn't have ("Want all"):
```json
{ "mix": "similar-12" }
```

→ `201` when anything was added, otherwise `200`:
```json
{ "added": [ Request ],
  "skipped": [ { "title": "15 Step", "reason": "in_library" } ],
  "message": "Added 9 songs from Hail to the Thief to Wanted. 1 already in the library." }
```

Show `message` as it is (in a toast or banner), then reload the page so `wanted`
states update. `reason` is one of `in_library`, `already_wanted`, `not_found` or
`failed`.

How the server picks what to download:
- **A song** is searched for with a provider that downloads single songs (one
  whose kinds include `video`). Studio uploads by the artist win over live
  versions, covers and karaoke.
- **An album** goes to a provider that downloads whole albums (kinds include
  `album`, e.g. Lidarr). It is matched by MusicBrainz id when both sides have
  one, otherwise by artist and title. With no such provider, or none that has
  the album, the album's songs are wanted one by one.
- **An artist** goes to a provider that follows whole artists (kinds include
  `artist`, e.g. Lidarr). Otherwise their popular songs are wanted.
- Songs the library has and things already wanted are skipped, not duplicated.

This can take a while: up to about 30 seconds for a whole album wanted song by
song. Show progress on the button.

### 20.8 Turning catalogs on: `GET` and `PUT /api/v1/admin/catalogs`

Admin only.

```json
{ "catalogs": [
  { "name": "musicbrainz", "display_name": "MusicBrainz",
    "description": "Complete discographies … Artist names you search for are sent to musicbrainz.org.",
    "enabled": true },
  { "name": "lastfm", "display_name": "Last.fm", "description": "…",
    "enabled": false,
    "setup": "set MYTUNES_LASTFM_API_KEY on the server (a free key from last.fm/api)" } ] }
```

The enabled catalogs come first, in order. `setup` means the catalog can't be
turned on yet: show it with the switch disabled and the text beneath.

`PUT` with `{"enabled": ["deezer", "musicbrainz"]}` replaces the enabled list
and returns the same shape. Order matters: the first catalog serves artist
search, and the others fill gaps in its pages. `[]` turns every catalog off.
The choice is stored on the server and outlasts restarts. Until an admin makes
one, the server uses `MYTUNES_CATALOGS` (comma-separated; empty by default).

The apps put this in **Settings → Find New Music** (admins only): one switch
per catalog, with its description, in the order returned. Turning a switch on
adds the catalog to the end of the list.

### 20.9 What the apps do

- **Search:** after the library results, an **Artists** row from §20.3 (when
  §20.1 lists a catalog), then the provider's results as before. Tapping an
  artist opens their page.
- **Catalog artist page:**
  - a header with the photo, name and fans, plus **Want** for the whole
    artist (`ref`), or **In library** when `library_artist_id` is set
  - **Popular**: top tracks, each with Want, In library (plays it) or a
    Wanted status
  - **Albums**, **Singles and EPs**, and **Live and compilations**: tiles
    that open §20.5
  - **Fans also like**: related artists that open their own pages
  - the bio, if there is one
- **Catalog album page:** cover, title, artist (opens their page), year, a
  **Want album** button (or Open in library), and the songs, each with its own
  Want.
- **Library artist page:** a **Discography** button (when §20.1 lists a catalog)
  that looks up §20.6 and opens the catalog page.
- **Child accounts** see none of it.


## 21. Music like what you play

With a catalog on (§20), the home screen recommends music **like** what each
person plays: similar artists, their popular songs, and a mix of them. Each row
mixes two sources:

- **The catalogs**: similar artists and popular songs, from the catalogs that
  know them (Deezer, Last.fm).
- **The library**: artists this household plays in the same sittings as yours
  (the graph of §19.7), and their songs.

Songs and artists the library has play or open in the library; the rest can be
wanted. Nothing here is offered to a child account, and none of it appears
while no catalog is on.

Lookups go to the catalogs in the background, one artist at a time, and are
cached per artist for a day and shared by the household. A request never waits
for one, so the first home screen after a new favourite artist says `pending`.

### 21.1 On `GET /api/v1/home`

Three more keys, alongside §19.2's. An app from before §21 ignores them.

```json
{
  "similar": [
    { "because": Artist,
      "artists": [ CatalogArtist ],
      "mix": Mix }
  ],
  "similar_songs": [ CatalogTrack ],
  "similar_status": "ready"
}
```

| key | what |
|---|---|
| `similar` | one row for each of the person's top three artists (`top_artists`, in order), skipping any with nothing found. `because` is the library artist (§19.2's Artist, with `art_url`). |
| `similar[].artists` | up to 16 artists like `because`, from the catalogs and the library in turns, each once. The §20.2 Artist shape. One from the library has `library_artist_id` and may have an empty `ref`. |
| `similar[].mix` | "Similar to *artist*", a §19.3 Mix of kind `similar` and id `similar-<artist id>`; `null` while it would have fewer than 5 songs. Open it with §21.2, **not** `GET /mixes/{id}`. |
| `similar_songs` | "Songs you might like": up to 20 popular songs by the similar artists, taking turns between the rows. The §20.2 Track shape. |
| `similar_status` | as `suggestions_status` (§19.6): `ready`, `pending` (ask again in about 5 seconds; the first lookups for a new artist can take half a minute) or `unavailable` (a child, or no catalog on: hide the rows). |

Every list is present and may be empty.

### 21.2 `GET /api/v1/discover/mixes/{id}`

→ `200`:
```json
{ "mix": Mix, "tracks": [ CatalogTrack ], "status": "ready", "can_want": true }
```

`tracks` are in play order: each similar artist's most popular song in turn,
then each one's second, and so on, with songs the library has by the
household's artists worked in. A track with `library_track_id` plays; the rest
offer Want (§20.7 with `track`), and **Want all** sends §20.7 with `mix`, which
wants up to 40 of the songs the library doesn't have and skips the ones already
wanted. `can_want` is false when no provider can download.

`mix` is `null`, with `status` `pending`, while the lookups behind it are
still running; `tracks` may then hold only the library's songs, and the apps
wait for `ready` rather than show them. → `404` for an id that isn't a `similar-` mix of an artist this
account can see, or once the lookups have finished with fewer than 5 songs.
→ `403` for a child.

### 21.3 What the apps do

On Home, after Made for you, each row hidden when empty:

- **Artists like *because*** for each `similar` row: artist circles. One with
  `library_artist_id` opens the library artist page; otherwise the §20.4
  catalog page by `ref`. The row's mix, when there is one, leads the row or
  sits in Made for you.
- **Songs you might like**: `similar_songs`, each with Play (`library_track_id`)
  or Want, and the wanted status once wanted.
- **A `similar` mix page**: the mix's cover collage, title and subtitle, Play
  (the library's songs, in order), **Want all**, and the songs, each with Play
  or Want. After a Want, show the server's message and reload the page.

## 22. Radio, skips and picks

Radio is started on a song or an artist and keeps the queue **10 songs
ahead** for as long as it plays: by the artist it started on, artists the
household plays with them, and artists the music catalogs say are like them.
Library songs fill the queue at once. When a catalog is on (§20) and a
provider can download, the station also **wants** a few recommended songs the
library doesn't have, in the background, about one for every two songs it
hands out and at most two at a time. Each joins the queue on the next ask
after it has downloaded. They are ordinary Wanted requests (§4), owned by the
listener, and stay in the library. A child's station never downloads.

Songs are picked with the listener's habits in mind (§22.4): favourites,
songs played a lot and songs they choose themselves come up more; each recent
skip halves a song's chances. The same weighting applies to Daily Mixes and
the artist and song radio mixes of §19.

Stations live in the server's memory. One not asked for 12 hours is
forgotten, and so are all of them when the server restarts; an account keeps
at most 8.

### 22.1 `POST /api/v1/radio`

```json
{ "track_id": 12 }
```

or `{ "artist_id": 3 }`. → `201`:

```json
{
  "station": {
    "id": "9f2c41d0a7b3e8c5d1",
    "title": "15 Step Radio",
    "subtitle": "Radiohead, Aphex Twin and more",
    "art_urls": ["/api/v1/albums/1/art"],
    "seed_track_id": 12,
    "seed_artist_id": 3,
    "downloads": true,
    "downloading": 0
  },
  "tracks": [ Track ]
}
```

`tracks` are the 10 songs to queue **after** the seed, which is not among
them: started on the song that's playing, the app appends them; started from a
list, it plays the seed and then them. Started on an artist,
`seed_track_id` is `null` and the app plays `tracks` from the first.
A station never queues a song it has played or queued lately, nor another
copy of one (the same title by the same first-credited artist, whatever the
brackets or featured artists say). `downloads` says whether the station adds
songs that aren't in the library;
`downloading` is how many it is getting now. → `404` for a song or artist this
account can't see, `400` with neither.

### 22.2 `POST /api/v1/radio/{id}/next`

```json
{ "ahead": 7 }
```

`ahead` is how many songs the app still has queued after the one playing. →
`200` with the same shape: `tracks` to append, enough to bring it back to 10.
Songs that have just finished downloading come first, even when the queue is
already full. Ask when a new song starts, and every minute or so while
`downloading` is above 0. → `404` once the station is gone (stopped,
forgotten, or the server restarted): start a new one on the song that's
playing, with that song as `track_id`.

### 22.3 `DELETE /api/v1/radio/{id}`

→ `204`. Downloads already started carry on and land in the library. Playing
something else (an album, a playlist, a mix) also ends the radio in the app;
it should send this.

### 22.4 `POST /api/v1/signals`

```json
{ "track_id": 12, "kind": "skip", "ms_played": 8200, "at": "2026-12-09T18:00:00Z" }
```

`kind` is:

- `skip`: the listener pressed Next, or tapped another song to play, before
  hearing half of this one. A song that ends on its own, one they go back to
  with Previous, and one they leave by playing a whole album, playlist or mix
  are not skips.
- `pick`: the listener chose this song themselves: tapped it in a list, a
  search result or Up Next. A song the queue, a mix or the radio moved on to
  is not a pick; neither is pressing Play on a whole album or playlist.

`ms_played` and `at` are optional (`at` defaults to now). → `202`, fire and
forget like §6 history. → `400` for another `kind`, `404` for a song this
account can't see. Skips and picks from the last 90 days count.

### 22.5 What the apps do

- **Start radio** on a song (its menu, and Now Playing) and on an artist (the
  artist page's Radio button) starts a station: §22.1, then play as described
  there. It replaces the queue.
- While a station plays, ask §22.2 each time a new song starts and once a
  minute while `downloading` > 0, and append what comes back. The station
  goes in Up Next's heading, not among its songs: "From *title*", "Finding
  new songs…" while `downloading` > 0, and Stop radio. Its songs are the
  queue.
- Stop the station (§22.3) when the listener plays anything else, clears the
  queue, or stops radio from Up Next. On a `404` from §22.2, start again from
  the current song.
- Send §22.4 skips and picks for every song, radio or not.
