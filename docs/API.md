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

JWT bearer tokens. `Authorization: Bearer <access_token>` on every endpoint
except `/auth/login` and `/healthz`.

- **Access token**: 15 minutes, HS256.
- **Refresh token**: 30 days, opaque random 32 bytes, stored hashed server-side,
  rotated on every use.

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
  "expires_in": 900,
  "user": { "id": 1, "username": "austin", "display_name": "Austin", "is_admin": true }
}
```
→ `401` on bad credentials. Rate limit: 5 failures per username per minute, then
`429`. Timing must not reveal whether a username exists.

### `POST /auth/refresh`
```json
{ "refresh_token": "a1b2..." }
```
→ same shape as login. The presented refresh token is invalidated.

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

### `GET /search?q=<query>&type=<artist|album|all>&limit=<n>`
Proxies to the active provider. `limit` defaults to 25, max 100.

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
cannot cheaply resolve it.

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
route them. A provider that cannot search still satisfies the interface by
returning `ErrUnsupported`, which the API surfaces as `provider_unavailable`.

Lidarr is the only implementation in v1. A poller reconciles open requests
against provider status on an interval, and the library scanner marks a request
`available` once matching audio appears on disk — so a request still completes
even if the provider loses track of it.
