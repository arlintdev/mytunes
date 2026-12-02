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
    manual/               no-op implementation (see below)
    fake/                 scriptable in-memory implementation, for tests
  reconcile/              poller reconciling open requests against providers
  store/                  SQLite persistence (pure Go, no cgo)
  testaudio/              builds real container bytes for tests
```

### Why there is a `manual` provider

It acquires nothing. A request made through it sits at `pending` until the
scanner finds matching audio — which is genuinely useful (drop files in by hand
or over rsync and the request completes), but its real job is to be a *second*
implementation. One implementation behind an interface proves nothing; the
interface is just a Lidarr-shaped hole. `manual` is about eighty lines, mentions
no HTTP, and passes the same conformance suite as the others. If it could not be
written cleanly, the abstraction would be wrong.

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
| `MYTUNES_PROVIDER` | `lidarr` | `lidarr`, `manual`, or `fake` (development only — see below). |
| `MYTUNES_LIDARR_URL` | — | Required when provider is `lidarr`. Also accepts the unprefixed `LIDARR_URL`. |
| `MYTUNES_LIDARR_API_KEY` | — | Likewise; also `LIDARR_API_KEY`. |
| `MYTUNES_LIDARR_ROOT_FOLDER` | Lidarr's first | Where Lidarr files new artists. |
| `MYTUNES_LIDARR_QUALITY_PROFILE_ID` | `1` | Used when adding an artist. |
| `MYTUNES_LIDARR_METADATA_PROFILE_ID` | `1` | Likewise. |
| `MYTUNES_SCAN_INTERVAL` | `1h` | Go duration. Must be positive. |
| `MYTUNES_SCAN_ON_START` | `true` | Scan once at startup. |
| `MYTUNES_POLL_INTERVAL` | `30s` | How often open requests are reconciled. |
| `MYTUNES_ADMIN_USER` | — | See [bootstrap](#first-run-and-the-admin-bootstrap). |
| `MYTUNES_ADMIN_PASSWORD` | — | Min 8 chars. |
| `MYTUNES_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |

Generate the secrets with:

```sh
openssl rand -hex 32
```

### First run and the admin bootstrap

If the users table is empty at startup and `MYTUNES_ADMIN_USER` and
`MYTUNES_ADMIN_PASSWORD` are both set, that account is created as an
administrator and the fact is logged at `warn`. Once you have logged in, remove
both variables — leaving a password in the environment serves no further
purpose. If no users exist and the variables are absent, the server starts and
logs a warning that nobody can log in.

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

```sh
cp .env.example .env   # then fill in the secrets
docker compose up -d --build
docker compose logs -f mytunes
```

The compose file is a **fragment** meant to be merged into the existing media
stack, so that myTunes and Lidarr share a bridge network and myTunes can reach
Lidarr by container name. It joins an `external` network called `media`; drop
that line to let compose create one.

The music volume is mounted read-only: myTunes only ever reads audio. The data
volume must persist — losing it loses accounts, playlists and play history. The
library itself is disposable, since the next scan rebuilds it from disk.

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
  implementation, plus the Lidarr adapter against a stub Lidarr API.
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
one case in the `switch` in `config.Load` that validates `MYTUNES_PROVIDER`.

**3. Add it to the conformance suite.** In
`internal/provider/provider_test.go`, add an entry to the `impls` table in
`TestProviderConformance`. It then gets checked for ref hygiene, state
validity, the progress rule, and that it rejects foreign and malformed refs.

Nothing else changes. No migration, no HTTP handler, no API change, and no iOS
change — which is the promise §1 of the contract makes to the app.
