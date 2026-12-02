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

## 4. Search and requests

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
{ "providers": [ { "name": "youtube", "display_name": "YouTube",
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
