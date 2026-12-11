# myTunes

**Your music, on your server, in native apps.**

myTunes is a self-hosted music server with native iPhone, Mac and Android apps,
and a web player built into the server. Point it
at a folder of music and it becomes a library you can stream anywhere: albums,
artists, playlists, favourites — and requests for the music the library doesn't have yet,
which the server fetches through whichever sources its admin has set up.

It runs as a small Docker container on anything from a Raspberry Pi to a NAS,
keeps everything in one SQLite file, and never phones home.

---

## Features

- **The whole library** — browse by album and artist, search, and play with a
  queue, lock-screen controls, AirPlay, and offline favourites on
  the iPhone.
- **Playlists and favourites** that follow you between devices.
- **A home screen made from your listening and the shared library** — recently
  played, daily mixes, On Repeat, Forgotten Favourites, Library Discovery,
  artist and song radio, "fans also like", albums to rediscover, and recently
  added: all worked out on the server from your favourites, playlists and
  listening, with no outside service.
- **Wanted** — search for music that isn't in the library, or pick from "You
  might like" (more by the artists you play), and tap Want. The server hands it
  to pluggable acquisition providers configured by the admin, and the app shows
  each one until it lands. Find better copies of a track the library already
  has and replace it in place.
- **Handoff between devices** — see what's playing on your other device right in
  the play bar and move playback here (or there) at the exact same spot.
- **Volume equalisation** — tracks are measured once on the server and played at
  a consistent loudness, never boosted past clipping.
- **Family accounts** — the admin creates accounts for the household. Kid
  accounts see only the albums, tracks and playlists shared with them.
- **Sign in your way** — username and password by default, plus any OpenID
  Connect providers the admin adds (Google, Pocket ID, Authentik, …).
- **An MCP endpoint for AI agents** — connect Claude or any MCP client to
  `https://<your server>/mcp`, sign in, and ask it to organise playlists, tidy
  the library or request an album.
- **Live updates** — lists refresh by themselves when something changes on
  another device.
- **A home page and a web player** — the server's own address is a page to
  download the apps from, with setup steps, and `/app/` is a web player for
  any browser.

## Screenshots

The screenshots use the apps' demo mode, so every artist and album in them is invented.

<p>
  <img src="docs/screenshots/iphone/1-library.jpg" width="19%" alt="Library on iPhone">
  <img src="docs/screenshots/iphone/2-album.jpg" width="19%" alt="An album on iPhone">
  <img src="docs/screenshots/iphone/3-now-playing.jpg" width="19%" alt="Now Playing on iPhone">
  <img src="docs/screenshots/iphone/4-search.jpg" width="19%" alt="Search on iPhone">
  <img src="docs/screenshots/iphone/5-requests.jpg" width="19%" alt="Wanted on iPhone">
</p>

<p>
  <img src="docs/screenshots/mac/1-library.jpg" width="49%" alt="Library on the Mac">
  <img src="docs/screenshots/mac/2-album.jpg" width="49%" alt="An album on the Mac">
</p>

## Get the apps

| | |
|---|---|
| iPhone | App Store — coming soon |
| Mac | App Store — coming soon, or a notarized `.dmg` from [GitHub Releases](https://github.com/arlintdev/mytunes/releases) |
| Android | A signed `.apk` from [GitHub Releases](https://github.com/arlintdev/mytunes/releases), to sideload. See [android/README.md](android/README.md). |
| Web | Built into the server: open `http://<your server>/app/` in any browser. |

The iPhone and Mac apps need iOS 26 / macOS 26 or later, and have a demo mode
so you can look around before you have a server. The Android app needs
Android 10 or later. All of them need a myTunes server to sign in to.

## Run the server

You need Docker with Compose, and a folder of music.

```sh
git clone https://github.com/arlintdev/mytunes.git
cd mytunes/server
cp .env.example .env
```

Edit `.env`:

- `MYTUNES_JWT_SECRET` — generate one with `openssl rand -hex 32`
- `MUSIC_PATH` — the folder your music lives in
- `MYTUNES_ADMIN_PASSWORD` — the first admin's password (user `admin`)

Then start it:

```sh
docker compose -f compose.example.yaml up -d
```

Open `http://<your server's address>:8080` in a browser: it's a page to
download the apps from, with this server's address and setup steps, and a link
to the web player. Enter that address in the app and sign in as `admin`. The
server scans your music folder on start.

That's the minimum. [**docs/SELF_HOSTING.md**](docs/SELF_HOSTING.md) covers the
rest: HTTPS and a reverse proxy (needed to use the apps away from home),
sign-in providers, request providers, volume equalisation, the MCP endpoint,
backups and upgrades.

### Images

| Image | |
|---|---|
| `ghcr.io/arlintdev/mytunes` | The server: a static Go binary on a `scratch` image, non-root, read-only. |
| `ghcr.io/arlintdev/mytunes-ytdl` | Optional companion services (an acquisition provider and the loudness analyser). See [server/README.md](server/README.md). |

Both are published for `linux/amd64` and `linux/arm64`. `latest` is the newest
release, `X.Y.Z` pins one, and `edge` follows `main`.

## Building from source

**Server** — Go 1.27, no cgo:

```sh
cd server
go test ./...
go build ./cmd/mytunes
```

**Apps** — Xcode 27 or later. Open `ios/myTunes.xcodeproj` and run the
`myTunes` (iPhone) or `myTunes-Mac` scheme. Change the development team and
bundle identifier to your own to sign for a device. See
[ios/README.md](ios/README.md).

**Android** — JDK 21 and the Android SDK 37: `cd android && ./gradlew
assembleDebug`. See [android/README.md](android/README.md).

## Project layout

```
server/        the myTunes server (Go), its Dockerfiles and compose files
ios/           the iPhone and Mac apps (SwiftUI), sharing one core
android/       the Android app (Kotlin, Jetpack Compose, Media3)
docs/
  API.md         the HTTP API — the contract between server and apps
  PLUGINS.md     how acquisition providers plug in
  SELF_HOSTING.md
release/       scripts for App Store, TestFlight, Mac and Android release builds
```

## Contributing and security

Issues and pull requests are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md).
Please report security problems privately, as described in
[SECURITY.md](SECURITY.md). The apps' privacy policy is
[PRIVACY.md](PRIVACY.md).

## License

Copyright (C) 2026 Austin Arlint

myTunes is free software: you can redistribute it and/or modify it under the
terms of the GNU General Public License as published by the Free Software
Foundation, version 3. It is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY
or FITNESS FOR A PARTICULAR PURPOSE. See [LICENSE](LICENSE) for the full text.
