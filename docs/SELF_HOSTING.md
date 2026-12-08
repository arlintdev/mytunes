# Self-hosting myTunes

This walks through running the myTunes server with Docker Compose, from a first
start on your home network to HTTPS, sign-in providers, requests, backups and
upgrades. Every setting is also listed in the Configuration table in
[server/README.md](../server/README.md).

## 1. Prerequisites

- A Linux machine (or a NAS, or a Mac with Docker Desktop) that can stay on.
  `amd64` and `arm64` are both supported, so a Raspberry Pi 4 or 5 is fine.
- Docker with the Compose plugin (`docker compose version` should work).
- A folder of music. myTunes reads FLAC, MP3, AAC/ALAC (`.m4a`) and Opus, and
  uses the files' tags; the layout of folders doesn't matter.
- The uid and gid that own that folder: run `id` as that user.

## 2. Configure

```sh
git clone https://github.com/arlintdev/mytunes.git
cd mytunes/server
cp .env.example .env
chmod 600 .env
```

Edit `.env`. The ones that matter on day one:

| Setting | |
|---|---|
| `MYTUNES_JWT_SECRET` | `openssl rand -hex 32`. Required. |
| `MUSIC_PATH` | The music folder on the host. |
| `MYTUNES_UID`, `MYTUNES_GID` | The owner of that folder, from `id`. |
| `MYTUNES_ADMIN_USER`, `MYTUNES_ADMIN_PASSWORD` | The first administrator. Password at least 8 characters. |
| `MYTUNES_PORT` | The host port, `8080` by default. |

You don't need to download anything else: `compose.example.yaml` uses the
published images from GitHub Container Registry. (`docker-compose.yaml` in the
same folder builds from source instead.)

## 3. Start it

```sh
docker compose -f compose.example.yaml up -d
docker compose -f compose.example.yaml logs -f mytunes
```

To skip the `-f` every time, `cp compose.example.yaml compose.yaml`.

The server scans the music folder on start; a large library takes a few
minutes the first time. Check it's healthy:

```sh
curl http://localhost:8080/healthz
```

## 4. Sign in, then hand the admin account to the app

Open `http://<the machine's LAN address>:8080` in a browser (for example
`192.168.1.10:8080`). That page is the server's home page: download links for
the Mac and Android apps, this server's address, and setup steps — the page to
send the rest of the household to. The web player is at `/app/` on the same
address.

Install the app, enter that address as the server, and sign in with the admin
account.

While `MYTUNES_ADMIN_PASSWORD` is set it is **authoritative**: every restart
resets the account to that password. That's useful for recovering a lost
password, but once you're in, blank both admin lines in `.env` and restart so
the app is in charge:

```sh
docker compose -f compose.example.yaml up -d
```

Create the rest of the household in the app under **Settings → Family**. Kid
accounts see only what you share with them (long-press an album, track or
playlist → **Share with…**).

## 5. HTTPS and a reverse proxy

On your home network the apps accept plain `http://`. **Anywhere else they
require HTTPS** — iOS and macOS refuse unencrypted connections to public
addresses. Put a reverse proxy with a certificate in front of port 8080.

With [Caddy](https://caddyserver.com), which gets the certificate for you, the
whole configuration is:

```
music.example.com {
    reverse_proxy localhost:8080
}
```

Point `music.example.com`'s DNS at your public IP, forward ports 80 and 443 to
the machine running Caddy, and sign in to `https://music.example.com` in the
app. Any other proxy (nginx, Traefik, a Cloudflare Tunnel, Tailscale Serve)
works the same way; nothing special is needed for streaming.

Then tell myTunes its own public address in `.env`:

```
MYTUNES_PUBLIC_URL=https://music.example.com
```

That's required for the two features below that send you to a web page and
back: sign-in providers and the MCP endpoint.

## 6. Sign-in providers (optional)

Username and password always work. To add "Continue with Google" (or any OpenID
Connect provider — Pocket ID, Authentik, Keycloak, Authelia…):

```sh
cp mytunes-oidc.env.example mytunes-oidc.env
chmod 600 mytunes-oidc.env
```

For each provider, create an OAuth client of type *web application* and
register this redirect URI exactly:

```
https://music.example.com/api/v1/auth/oidc/<name>/callback
```

where `<name>` is the provider's name in `MYTUNES_OIDC_PROVIDERS`. Fill in the
issuer, client id and secret in `mytunes-oidc.env` and restart. The file's
comments show every option.

A person signing in with a provider is matched to an existing account by a
**verified** email address — set the email on their account in
**Settings → Family**. To let anyone the provider vouches for in, set
`MYTUNES_OIDC_<NAME>_AUTO_CREATE` to `member` or `child`; nobody is ever made an
admin this way.

## 7. Wanted (optional)

Getting music that is not in the library yet — the apps call it **Wanted**, and
older versions called it Requests — is handled by **providers**. With the
default, `manual`, the app lets people add music to Wanted and it waits until an admin adds the files to the
music folder — the scanner notices and marks it done.

Two built-in providers fetch music automatically:

- **`lidarr`** — hands album requests to an existing
  [Lidarr](https://lidarr.audio) instance. Set `MYTUNES_LIDARR_URL` and
  `MYTUNES_LIDARR_API_KEY`. Lidarr must write into the same music folder
  myTunes reads, and the two containers must be able to reach each other (use
  the host's address, or put them on a shared Docker network).
- **`youtube`** — finds individual songs and saves the audio with the
  `mytunes-ytdl` sidecar (yt-dlp and ffmpeg). Enable it with:

  ```
  COMPOSE_PROFILES=ytdl
  MYTUNES_PROVIDER=youtube
  MYTUNES_YTDL_TOKEN=<openssl rand -hex 32>
  ```

  The sidecar has no published port and should never be exposed; it is the
  only container that writes to the music folder.

List several, e.g. `MYTUNES_PROVIDER=youtube,lidarr`: the first is used for new
searches, and the others keep working for what they already requested. In the
apps, providers are shown by what they find — "Songs", "Albums" — and you can
rename them with `MYTUNES_PROVIDER_<NAME>_DISPLAY_NAME`. Make sure you're
allowed to download what you request where you live. Writing your own provider
is covered in [PLUGINS.md](PLUGINS.md).

### Artist pages for music you don't have yet

In **Settings → Find New Music**, an admin can turn on MusicBrainz, Deezer
and Last.fm. Search then shows artists, each with a page of their popular
songs, albums and singles, and anyone can want a song, an album or the whole
artist from there. Wanting still goes through the providers above. Artist
names people search for are sent to the services you turn on. Last.fm needs a
free API key in `MYTUNES_LASTFM_API_KEY`. See
[PLUGINS.md](PLUGINS.md#catalog-plugins).

## 8. Volume equalisation (optional)

A background analyser measures each track's loudness once, and the apps play
everything at a consistent level. In `.env`:

```
COMPOSE_PROFILES=loudness          # or ytdl,loudness
MYTUNES_WORKER_KEY=<openssl rand -hex 32>
```

and restart. It works through the library slowly, two files at a time, on a
read-only mount. Turn it on per device in the app under **Settings → Playback**.

## 9. AI agents over MCP (optional)

With `MYTUNES_PUBLIC_URL` set, the server offers a Model Context Protocol
endpoint at `https://music.example.com/mcp`. Add it as a custom connector in
Claude (or any MCP client that supports OAuth); you'll be sent to a myTunes
sign-in page, and the agent then acts as you — searching the library, managing
playlists, making requests. Kid accounts are limited exactly as they are in the
app. See and disconnect agents under **Settings → Connected Agents**.

## 10. Backups

Everything that isn't music — accounts, playlists, favourites, history,
requests — is in one SQLite database, `mytunes.db`, on the `mytunes-data`
volume. The music folder itself you back up however you already do.

The database runs in WAL mode, so recent changes may live in `mytunes.db-wal`
beside it. **Never copy `mytunes.db` on its own while the server runs.** Either
take a consistent online copy with SQLite's backup command:

```sh
mkdir -p backups
docker run --rm --volumes-from mytunes -v "$PWD/backups:/backup" alpine \
  sh -c 'apk add --no-cache sqlite >/dev/null &&
         sqlite3 /var/lib/mytunes/mytunes.db ".backup /backup/mytunes-$(date +%F).db"'
```

or stop the server and copy all three files (`mytunes.db`, `mytunes.db-wal`,
`mytunes.db-shm`) together.

To restore, stop the server, put the backup in the volume as `mytunes.db`
(removing any `-wal` and `-shm` files there), and start it.

## 11. Upgrading

```sh
docker compose -f compose.example.yaml pull
docker compose -f compose.example.yaml up -d
```

Database changes are applied automatically on start. Take a backup first if
you're jumping several versions. To pin a version rather than follow `latest`,
set `MYTUNES_VERSION=1.0.0` in `.env`.

## Troubleshooting

- **The app can't connect from outside the house** — it needs `https://`; see
  step 5.
- **Deleting a track fails** — the container needs write access to the album
  folder. Check `MYTUNES_UID`/`MYTUNES_GID` match the music folder's owner.
- **No music appears** — check `MUSIC_PATH`, then
  `docker compose -f compose.example.yaml logs mytunes` for the scan summary.
- **Locked out** — set `MYTUNES_ADMIN_USER` and `MYTUNES_ADMIN_PASSWORD` again
  and restart; the account's password is reset and its sessions are signed out.
