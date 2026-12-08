# myTunes — backend

A personal music service. Users search for music, request it, and the backend
arranges acquisition through a pluggable provider, watches it land on disk,
scans it into a library, and serves it back for playback — organised per user,
with logins.

The HTTP API is specified in [`../docs/API.md`](../docs/API.md), which is the
shared contract with the iOS app. **That document is authoritative**: if the
code and the contract disagree, the code is wrong.

---

## The two ideas worth knowing

**Acquisition is pluggable, and the plug is small.** How audio arrives is
entirely behind the `Provider` interface in `internal/provider`. Nothing outside
`internal/provider/lidarr` knows Lidarr exists — not the HTTP layer, not the
database schema, not any API response. The only provider-shaped value that
reaches a client is the `ref`, an opaque namespaced string
(`provider:<name>:<kind>:<id>`) that clients store and hand back verbatim and
must never parse. Adding a provider is a new package plus one line in a
registry; see [Adding a provider](#adding-a-provider).

**The library does not depend on the provider.** Audio that exists on disk is
playable even if the provider is down, the request record is gone, or Lidarr has
been uninstalled. The scanner is the only thing that decides what is playable,
and it reads the filesystem, not the provider. It also *reconciles*: when audio
matching an open request appears, the request becomes `available` whether or not
the provider ever reported success. A request therefore has two independent
routes to completion — the poller asking the provider, and the scanner noticing
the files — and neither is required for the other to work.

---

## Layout

```
cmd/mytunes/              entry point: wiring, admin bootstrap, graceful shutdown
internal/
  apierr/                 the §7 error envelope and its code→status mapping
  artwork/                cover art: extraction, resizing, on-disk cache
  audio/                  duration and bitrate from flac/mp3/m4a/opus containers
  auth/                   bcrypt, JWT access tokens, refresh rotation,
                          login rate limit, HMAC stream tokens
  config/                 environment configuration; fails loudly, never
                          defaults the JWT secret
  httpapi/                every endpoint in the contract, plus middleware
  library/                the reconciling filesystem scanner
  model/                  domain types; the JSON tags here are the wire format
  provider/               the Provider interface and the ref-routing registry
    lidarr/               Lidarr v1 implementation
    youtube/              YouTube implementation: an HTTP client to the
                          mytunes-ytdl sidecar, with the title-cleaning and
                          path-sanitising rules
      ytdltest/           a fake sidecar, so provider tests need no network
    manual/               no-op implementation (see below)
    fake/                 scriptable in-memory implementation, for tests
  recommend/              the home screen, mixes, "fans also like" and
                          suggestions, from the library and play history
  reconcile/              poller reconciling open requests against providers
  store/                  SQLite persistence (pure Go, no cgo)
  testaudio/              builds real container bytes for tests
  web/                    the home page at / (app downloads and setup) and
                          the web player at /app/: plain HTML, CSS and JS
                          modules compiled in with go:embed, no build step
ytdl/                     the mytunes-ytdl sidecar: a small Node service over
                          yt-dlp and ffmpeg, its own container, not Go
```

### Why there is a `manual` provider

It acquires nothing. A request made through it sits at `pending` until the
scanner finds matching audio — which is genuinely useful (drop files in by hand
or over rsync and the request completes), but its real job is to be a *second*
implementation. One implementation behind an interface proves nothing; the
interface is just a Lidarr-shaped hole. `manual` is about eighty lines, mentions
no HTTP, and passes the same conformance suite as the others. If it could not be
written cleanly, the abstraction would be wrong.

### The YouTube provider, and why it has a sidecar

`youtube` is the second real provider, and it exists because the first one's
coverage ran out: usenet indexers advertise music categories and return almost
nothing for it, Soulseek needs you to share before anyone will send you
anything, and between them a lot of perfectly ordinary music was unobtainable.
YouTube has essentially all of it.

yt-dlp needs Python, ffmpeg and a JavaScript runtime — YouTube gates playback
behind a player challenge that has to be *executed*. The myTunes image is `FROM
scratch`: a 20 MB static binary, non-root, read-only rootfs, `cap_drop: ALL`.
Adding that toolchain to it would trade the whole hardening posture for one
provider.

So the tools live in a sidecar, `mytunes-ytdl` ([`ytdl/`](ytdl/)), and
`internal/provider/youtube` is a plain HTTP client of it — **no `exec`, no
binary dependencies**, which is what keeps "a provider is one new package plus
one registry line" true. The split also means:

- The sidecar holds the only mount that *writes media*, so the thing that can
  add to your music is a 400-line service with no API surface of its own, not
  the server the internet talks to. myTunes creates nothing in the music tree
  and modifies nothing in it; the one write it makes is moving a file a user
  explicitly deleted out of the library (see
  [Deleting](#deleting-from-the-library)).
- The sidecar has no Traefik route and no published port. It is reachable by
  container name on the internal bridge only.
- yt-dlp can be updated on its own cadence (YouTube breaks it every few
  months) without rebuilding the API server.

Three things about the provider are worth knowing:

**A video is filed as a single-track album.** `Artist/Title/Title.opus`, tagged
`artist`/`album`/`title`, with the thumbnail as `cover.jpg`. Not a bucket album
called "YouTube", and not the real album name even when YouTube Music supplies
one — the library is keyed on *(artist, album)* and an open request records
*(artist, title)*, so anything else would stop the scanner ever reconciling the
request. That reconcile path is the one the `manual` provider already relies on;
nothing new was added for YouTube.

**The audio is not transcoded.** YouTube serves Opus; `yt-dlp -x --audio-format
best` remuxes it into an `.opus` container with `ffmpeg -c copy`, which the
scanner already reads. The only case that re-encodes is a container myTunes
cannot scan at all, and the sidecar logs when that happens.

**Titles are cleaned and paths are sanitised.** "RADIOHEAD - Nude (Official
Music Video) [HD]" becomes `Radiohead/Nude/Nude.opus`; "(feat. …)", "(Live
…)" and "(Remix)" are kept, because they say which recording it is. A video
title can also contain `/`, `..`, newlines, control characters and 400
characters of unicode, and it ends up as a path on the filesystem that holds
your actual music — so sanitising is table-driven tested against all of that,
in `internal/provider/youtube/names_test.go`, and checked again inside the
sidecar.

To turn it on:

```sh
# .env
MYTUNES_PROVIDER=youtube,lidarr
MYTUNES_YTDL_URL=http://mytunes-ytdl:8098
MYTUNES_YTDL_TOKEN=$(openssl rand -hex 32)   # also the sidecar's YTDL_TOKEN
```

```sh
docker build -t mytunes-ytdl:latest ./ytdl
docker compose up -d --no-deps mytunes-ytdl mytunes
curl -s localhost:8080/healthz | jq .providers
```

The sidecar's API, its configuration and what a download actually does are in
[`ytdl/README.md`](ytdl/README.md).

### No cgo

The SQLite driver is `modernc.org/sqlite`, which is pure Go, **not**
`mattn/go-sqlite3`. The whole binary builds with `CGO_ENABLED=0`, so it is
static, cross-compiles without a toolchain, and runs in a `FROM scratch` image.
The Dockerfile asserts this: if the built binary turns out to be dynamically
linked, the build fails there rather than at runtime.

---

## Configuration

Every setting is an environment variable. Required ones have no default and the
server refuses to start without them — in particular there is **no fallback JWT
secret**, because booting with a well-known signing key would silently let
anyone mint access tokens.

An explicitly empty value is treated as absent, so
`MYTUNES_LISTEN_ADDR=${LISTEN_ADDR}` in a compose file with `LISTEN_ADDR` unset
falls back to the default instead of binding port 80.

| variable | default | notes |
|---|---|---|
| `MYTUNES_JWT_SECRET` | — | **Required.** Min 16 chars. Signs access tokens. |
| `MYTUNES_STREAM_SECRET` | derived from the JWT secret | Signs media tokens. A distinct key means a leaked media URL can never be replayed against the JSON API. |
| `MYTUNES_LISTEN_ADDR` | `:8080` | |
| `MYTUNES_MUSIC_ROOT` | `/mnt/media/music` | Read-only. Must exist at startup. |
| `MYTUNES_DATA_DIR` | `/var/lib/mytunes` | Database and artwork cache. Must persist. |
| `MYTUNES_PROVIDER` | `lidarr` | Comma-separated list of `lidarr`, `youtube`, `manual` and `fake` (development only — see below). The **first** is active: it serves new searches and requests. Every one listed is registered, so refs minted by any of them keep routing and `/healthz` reports each separately. `youtube,lidarr` is a sensible pair. |
| `MYTUNES_LIDARR_URL` | — | Required when provider is `lidarr`. Also accepts the unprefixed `LIDARR_URL`. |
| `MYTUNES_LIDARR_API_KEY` | — | Likewise; also `LIDARR_API_KEY`. |
| `MYTUNES_LIDARR_ROOT_FOLDER` | Lidarr's first | Where Lidarr files new artists. |
| `MYTUNES_LIDARR_QUALITY_PROFILE_ID` | `1` | Used when adding an artist. |
| `MYTUNES_LIDARR_METADATA_PROFILE_ID` | `1` | Likewise. |
| `MYTUNES_YTDL_URL` | — | Required when `youtube` is in the list: the `mytunes-ytdl` sidecar, e.g. `http://mytunes-ytdl:8098`. |
| `MYTUNES_YTDL_TOKEN` | — | Bearer token for the sidecar. Must match the sidecar's own `YTDL_TOKEN`. Optional, but the sidecar can write to the music library, so set it. |
| `MYTUNES_ACCESS_TOKEN_TTL` | `1h` | Access token lifetime, reported as `expires_in`. Shorter means more refreshes; see docs/API.md 10.11. |
| `MYTUNES_REFRESH_GRACE` | `10s` | How long after rotation a refresh token's immediate predecessor may still be presented without being treated as a replay. `0` disables it. Protects a client whose concurrent refreshes race; genuine reuse still revokes every session. |
| `MYTUNES_SCAN_INTERVAL` | `1h` | Go duration. Must be positive. Also the tick that sweeps expired deletions. |
| `MYTUNES_SCAN_ON_START` | `true` | Scan once at startup. |
| `MYTUNES_SCAN_DEBOUNCE` | `2s` | How long a scan triggered by a finished download waits for further completions, so a batch costs one scan. |
| `MYTUNES_POLL_INTERVAL` | `30s` | How often open requests are reconciled, and so how quickly a finished download is noticed. |
| `MYTUNES_TRASH_DIR` | `<data dir>/trash` | Where a deleted track's audio is moved. **Must be outside `MYTUNES_MUSIC_ROOT`** — the server refuses to boot otherwise, because the scanner would re-index deleted files. |
| `MYTUNES_TRASH_RETENTION` | `720h` | How long a deleted file is kept before the scan tick removes it. Must be positive: a zero retention is unlink wearing a disguise. |
| `MYTUNES_ADMIN_USER` | — | See [bootstrap](#first-run-and-the-admin-bootstrap). |
| `MYTUNES_ADMIN_PASSWORD` | — | Min 8 chars. |
| `MYTUNES_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |
| `MYTUNES_PROVIDER_<NAME>_DISPLAY_NAME` | per provider | What the apps call a provider. The built-ins describe what they find, not where it comes from: `youtube` is "Songs", `lidarr` is "Albums". |
| `MYTUNES_PUBLIC_URL` | — | The server's public HTTPS address. Required for OIDC sign-in and for the MCP endpoint (`/mcp`), whose routes are not registered without it. |
| `MYTUNES_OIDC_PROVIDERS` | — | Comma-separated sign-in providers, each configured with `MYTUNES_OIDC_<NAME>_*`. See `mytunes-oidc.env.example` and docs/API.md §15. |
| `MYTUNES_OIDC_APP_REDIRECTS` | `mytunes://auth/callback` | Redirect URIs the apps may finish OIDC sign-in at. |
| `MYTUNES_WORKER_KEY` | — | Shared key for the loudness analyser. Its endpoints are not registered while this is empty. |
| `MYTUNES_LOUDNESS_TARGET_LUFS` | `-14` | The loudness tracks are normalised towards. Applied on read, so a change needs no re-analysis. |
| `MYTUNES_VIDEOS` | `true` | Music videos (docs/API.md §18). On only when `MYTUNES_YTDL_URL` is set too: the sidecar finds and fetches them. A video is fetched only when someone asks for it, never for the whole library. |
| `MYTUNES_VIDEO_MAX_HEIGHT` | `1080` | Tallest video fetched, 144–2160. A 1080p music video is roughly 60–120 MB. The sidecar's own `VIDEO_MAX_HEIGHT` caps it as well. |
| `MYTUNES_CATALOGS` | — | Catalogs turned on until an admin chooses in Settings → Find New Music: a comma-separated list of `musicbrainz`, `deezer` and `lastfm`, the first answering artist searches. Off by default, because artist searches are sent to each one. See docs/PLUGINS.md, "Catalog plugins". |
| `MYTUNES_LASTFM_API_KEY` | — | A free key from last.fm/api, needed only for the `lastfm` catalog. |

Generate the secrets with:

```sh
openssl rand -hex 32
```

### The admin account and the environment

`MYTUNES_ADMIN_USER` and `MYTUNES_ADMIN_PASSWORD` are **declarative, not
create-once**. Every boot reconciles the account against them:

| State at startup | What happens |
| --- | --- |
| The account does not exist | It is created as an administrator, logged at `warn`. |
| It exists, password matches | Nothing. No write, no log, existing sessions keep working. |
| It exists, password differs | The password is reset and **every refresh token for that account is revoked**, logged at `warn`. |
| The variables are unset | The account is left completely alone. With no users at all, a warning says nobody can log in. |

This is how you recover or rotate the password: edit the variable, restart the
container. There is no need to delete the database, and nothing else in it is
touched — playlists, favourites and play history all survive.

```sh
# Change the password and restart. The new one takes effect immediately.
sed -i 's/^MYTUNES_ADMIN_PASSWORD=.*/MYTUNES_ADMIN_PASSWORD=new-password-here/' .env
docker compose up -d --no-deps --force-recreate mytunes
```

Because a reset revokes refresh tokens, every signed-in client has to log in
again — which is the point when the reason for the change is a leaked password.

**The trade-off:** while `MYTUNES_ADMIN_PASSWORD` is set it is authoritative, so
a password changed by any other means is reverted on the next restart. Unset
the variable to hand control back to the application. The minimum length is 8
characters; a shorter one fails the boot loudly rather than silently leaving
the old password in place.

---

## Running it

### Locally

```sh
# A throwaway library and data directory.
mkdir -p /tmp/mytunes-music /tmp/mytunes-data

MYTUNES_JWT_SECRET="$(openssl rand -hex 32)" \
MYTUNES_MUSIC_ROOT=/tmp/mytunes-music \
MYTUNES_DATA_DIR=/tmp/mytunes-data \
MYTUNES_PROVIDER=manual \
MYTUNES_ADMIN_USER=austin \
MYTUNES_ADMIN_PASSWORD=change-me-please \
go run ./cmd/mytunes
```

`MYTUNES_PROVIDER=manual` runs with no acquisition backend. Use
`MYTUNES_PROVIDER=fake` instead if you want *search* to work too: it serves a
small built-in catalogue so the whole flow — search, request, scan, play — can
be exercised before a real Lidarr exists. It invents its results and downloads
nothing, it is only selectable by name, and startup logs a warning so it cannot
be mistaken for a real provider.

To run against something, generate a fixture library first:

```sh
go run ./internal/testaudio/cmd/genfixtures /tmp/mytunes-music
```

That writes a handful of albums whose container headers are genuine — the
scanner reads real tags and durations out of them — with silence where the
encoded audio would be.

Then:

```sh
curl -s localhost:8080/healthz | jq

TOKEN=$(curl -s localhost:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"austin","password":"change-me-please"}' | jq -r .access_token)

curl -s localhost:8080/api/v1/library/albums -H "Authorization: Bearer $TOKEN" | jq
```

Audio and artwork need a stream token rather than a header, because `AVPlayer`
will not reliably set one:

```sh
STREAM=$(curl -s -X POST localhost:8080/api/v1/stream-token \
  -H "Authorization: Bearer $TOKEN" | jq -r .token)

curl -s -D- -o /dev/null -r 0-1023 \
  "localhost:8080/api/v1/tracks/1/stream?token=$STREAM"
```

### In Docker

The quickest route is the published images and the standalone
[`compose.example.yaml`](compose.example.yaml), walked through step by step in
[docs/SELF_HOSTING.md](../docs/SELF_HOSTING.md):

```sh
cp .env.example .env   # then fill in the secrets
docker compose -f compose.example.yaml up -d
docker compose -f compose.example.yaml logs -f mytunes
```

To build from source instead, use `docker-compose.yaml`:

```sh
docker compose up -d --build
```

That compose file is a **fragment** meant to be merged into an existing compose
stack (one that already runs Lidarr, say), so that myTunes and Lidarr share a bridge network and myTunes can reach
Lidarr by container name. It joins an `external` network called `media`; drop
that line to let compose create one.

The compose fragment defines three services: `mytunes`, the `mytunes-ytdl`
sidecar and the `mytunes-loudness` analyser (behind the `loudness` profile). Bring one up on its own with
`docker compose up -d --no-deps mytunes`; a bare `up -d` in a merged stack
would recreate every other service in it.

The sidecar's mount of the music directory is read-write because that is where
downloads land, and it remains the only service that *writes media*. myTunes'
own mount is read-write for exactly one operation — moving a deleted file out
of the library — and nothing else; make it `:ro` to forbid deleting, and
everything but the two delete endpoints works unchanged.

`user:` matters for the same reason. Deleting unlinks a file from the album
directory holding it, which needs write permission on that directory, and
album directories are created by whichever provider wrote the audio, owned by
it and usually mode 755. So myTunes runs as the uid that owns the music tree
(`MYTUNES_UID`/`MYTUNES_GID`, default `1000`) rather than the 65532 baked into
the image. If the data volume was created under another uid, chown it once:

```sh
docker run --rm -v <project>_mytunes-data:/d alpine chown -R 1000:1000 /d
```

The data volume must persist — losing it loses accounts, playlists and play
history. The library itself is disposable, since the next scan rebuilds it from
disk. The trash directory lives on the data volume by default; if that volume
is small, point `MYTUNES_TRASH_DIR` at a directory beside the music tree —
never inside it.

---

## Deleting from the library

`DELETE /api/v1/library/tracks/{id}` and `DELETE /api/v1/library/albums/{id}`,
both `204`. The contract is `docs/API.md` §10.14; the short version:

**Delete moves audio out of the music root, it does not unlink it.** The
gesture that triggers it is a swipe on a phone, so it has to be recoverable.
Each delete writes one batch under `MYTUNES_TRASH_DIR`:

```
<trash dir>/20261202T174500Z-3f9c1a/
    manifest.json          when, by whom, which rows, every original path
    files/<path relative to the music root>
```

Restore one by copying it back; the next scan re-indexes it:

```sh
cp -a "<trash dir>/20261202T174500Z-3f9c1a/files/." /mnt/media/music/
curl -fsS -XPOST -H "Authorization: Bearer $TOKEN"   http://localhost:8097/api/v1/admin/scan?wait=true
```

Batches past `MYTUNES_TRASH_RETENTION` are removed at the end of a full library
scan, so the retention needs no timer of its own.

Removing a track also removes its playlist entries, favourites and history
across every user, then the album if it has no tracks left, then the artist if
they have no albums left, and resolves any request that pointed at the album to
`cancelled`. A path that does not resolve to a regular file inside the music
root is refused and logged, and nothing is touched.

A deleted track stays deleted because its file is no longer in the music root
at all — there is nothing for a scan to find. Nothing is marked as deleted and
nothing needs to be.

---

## Development

```sh
go build ./...
go vet ./...
gofmt -l .        # must print nothing
go test ./...
```

```sh
# Confirm it really cross-compiles for the deployment target without cgo.
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...
```

### What the tests cover

Tests use real bytes and real files rather than mocks wherever it is
affordable. `internal/testaudio` builds structurally valid FLAC, MP3, MP4 and
Ogg Opus files in memory — genuine STREAMINFO blocks, ID3v2 tags, MPEG frame
headers, `mvhd` boxes, Ogg pages — so the scanner and the container parsers are
exercised as they will be in production. The scanner tests build a fixture tree
on disk and scan it.

The areas worth knowing about:

- **Auth**: refresh-token rotation including replay detection, the §2 login rate
  limit, and that a wrong password costs the same whether or not the account
  exists (so usernames cannot be enumerated).
- **Range requests**: table-driven over suffix, open-ended, single-byte,
  multi-range and past-EOF ranges, asserting the exact `Content-Range` and the
  returned bytes. This is where streaming bugs hide.
- **The provider interface**: one conformance suite run against every
  implementation, plus the Lidarr adapter against a stub Lidarr API and the
  YouTube provider against a stub sidecar (`provider/youtube/ytdltest`). No
  provider test touches the network: a test that depends on a YouTube video
  still existing is not a test.
- **Title cleaning and path sanitising**: table-driven over hostile input —
  `../`, absolute paths, embedded newlines and NULs, zero-width and bidi
  runes, 500-character names, CJK — asserting the invariants (never empty,
  never a separator, never a leading dot, never over the byte cap) for every
  case, not just the ones with an expected value.
- **Reconciliation**: that a request completes when the audio appears even
  though the provider has forgotten it, and that a provider cannot drag an
  already-available request backwards.
- **Playlist ordering**: insertion at a position, dense renumbering after a
  removal, and rejection of a reorder that is not a permutation of the current
  membership.

---

## Adding a provider

The abstraction is the point, so this should be genuinely small. Say you want
Soulseek:

**1. Write the package.** Create `internal/provider/soulseek/` implementing
`provider.Provider` (defined in `internal/provider/provider.go`):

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

The rules:

- Mint refs with `provider.MakeRef(Name, kind, id)`. Nothing outside your
  package may interpret a ref; nothing inside it should assume anyone else will.
- Nothing provider-specific may escape through `Result` or `Status`. If you find
  yourself wanting to add a field to `provider.Result` for your backend
  specifically, that is the signal to stop and reconsider.
- Return `provider.ErrUnsupported` for anything you cannot do (the API turns it
  into `provider_unavailable`, not a 500), `provider.ErrUnavailable` for a
  transient outage, and `provider.ErrNotFound` for an unknown ref or handle.
- Report progress only in the `downloading` state; the store enforces this
  anyway, because the contract promises it to clients.
- Leave `InLibrary`, `Requested`, `RequestID` and `AlbumID` on `Result` alone.
  The API layer fills those in — a provider has no idea what is in the library.

**2. Register it.** One line in `buildRegistry` in `cmd/mytunes/main.go`, and
one case in the `switch` in `config.Load` that validates `MYTUNES_PROVIDER`
(which is a list, so a new provider can be added alongside the existing ones
rather than replacing one).

**3. Add it to the conformance suite.** In
`internal/provider/provider_test.go`, add an entry to the `impls` table in
`TestProviderConformance`. It then gets checked for ref hygiene, state
validity, the progress rule, and that it rejects foreign and malformed refs.

Nothing else changes. No migration, no HTTP handler, no API change, and no iOS
change — which is the promise §1 of the contract makes to the app.
