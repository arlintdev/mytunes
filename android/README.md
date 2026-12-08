# myTunes for Android

A native Android client for a myTunes server: Kotlin, Jetpack Compose and
Media3. It opens on Home (mixes made from your listening, artist and song radio, and
recommendations), and covers the library (albums, artists, songs, favourites),
album and artist pages, playback in the background with lock-screen and
notification controls, search across the library and, when the server has a
provider that can search, for new music to add to Wanted, playlists, handoff between your devices, and Settings with Family accounts
(create accounts, share albums, songs and playlists with children), Connected
Agents and the server's status. Volume equalisation, when turned on in
Settings, applies the server's per-track gain.

Settings can also keep your favourites on the phone for listening with no
connection (downloaded in the background; unfavouriting a song frees its
space), and lock the app behind your fingerprint, face or screen lock, at
launch and after five minutes away.

It talks to the server only through the HTTP API in [docs/API.md](../docs/API.md).

## Install

Download `myTunes-<version>.apk` from
[GitHub Releases](https://github.com/arlintdev/mytunes/releases) and open it
on your phone. Android asks once to allow installs from your browser or file
manager. Needs Android 10 or later.

On Android 17 and later, the app asks to connect to devices on your local
network the first time you sign in. Allow it if your server is at home: without
it Android blocks connections to LAN addresses.

Every release APK is signed with the same key, so a newer APK installs over the
old one and keeps you signed in. The certificate's SHA-256 is

```
D7:A7:9F:C9:AF:64:A1:15:D6:84:5B:41:44:E7:E2:4D:94:D0:2B:86:2E:83:67:43:D1:23:5C:C0:E9:D2:4D:78
```

## Build

JDK 21 and the Android SDK (platform 37, build tools 37):

```sh
cd android
./gradlew assembleDebug        # app/build/outputs/apk/debug/app-debug.apk
./gradlew installDebug         # onto a connected device or emulator
```

From an emulator, the server on your computer is at `10.0.2.2:<port>`.

A signed release build reads its key from a properties file outside the
repository (`storeFile`, `storePassword`, `keyAlias`, `keyPassword`):

```sh
./gradlew assembleRelease -Pmytunes.signing=/path/to/signing.properties
```

`release/android-apk.sh` does that with the project's release key, verifies the
signature and writes `build/myTunes-<version>.apk` with its checksum.

## Layout

```
app/src/main/java/dev/notdone/mytunes/
  data/       API client, wire models, stored session
  playback/   the Media3 session service and the UI's controller for it
  ui/         Compose screens
```
