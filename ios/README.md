# myTunes (iOS)

A native SwiftUI client for a myTunes server: browse and play your library,
search the server's provider and request what you don't have yet, and watch
those requests land.

Built against [`docs/API.md`](../docs/API.md) — the contract shared with the Go
backend in `server/`.

---

## Requirements

| | |
|---|---|
| Xcode | 27.2 (iOS 27.2 SDK) |
| Swift | 6.4 toolchain, Swift 6 language mode |
| Deployment target | iOS 26.0 |
| Dependencies | none — URLSession and AVFoundation only |
| Bundle ID | `dev.notdone.mytunes` |
| Signing | Automatic, `DEVELOPMENT_TEAM = MYQV9JBDG2` |

Simulator builds need no signing at all.

## Building

```sh
cd ios
xcodebuild -scheme myTunes \
  -destination 'platform=iOS Simulator,name=iPhone 17 Pro' \
  build
```

Or just open `ios/myTunes.xcodeproj` and press ⌘R.

The project file is generated from the files on disk by
`scripts/generate_project.py`. After adding or deleting a source file, run:

```sh
cd ios && python3 scripts/generate_project.py
```

The generated `myTunes.xcodeproj` is committed, so a clean checkout builds
without running anything first.

`scripts/make-appicon.swift` regenerates the app icon
(`swift scripts/make-appicon.swift myTunes/Assets.xcassets/AppIcon.appiconset/AppIcon-1024.png`).

## Pointing it at a server

There is no hardcoded host. On first launch the sign-in screen asks for one:

- `music.example.com` — bare hostnames get `https://`
- `box.local:8080`, `localhost:8080`, `192.168.1.5:8080` — obvious local
  addresses get `http://`
- `https://music.example.com/api/v1` — a trailing `/api/v1` is trimmed, so
  pasting the base URL from the docs works

The URL is normalised, and only persisted (in `UserDefaults`) once the
credentials are known good. **Access and refresh tokens go to the iOS
Keychain**, keyed by server URL, never to `UserDefaults`. Signing out revokes
the refresh token server-side and clears the Keychain entry.

The access token is refreshed transparently: any request that comes back `401`
triggers one `POST /auth/refresh` and is retried exactly once. Concurrent
401s are coalesced into a single refresh.

Media URLs can't carry an `Authorization` header, so they use the `?token=`
from `POST /stream-token`. That token is cached and re-fetched when a media
request fails with an auth error, after which the failed item is retried once.

## Demo mode

Demo mode swaps `APIClient` for `MockAPIClient` behind the same `MyTunesAPI`
protocol. Same views, same view models, no network: a sample library of ten
albums, three playlists, favourites, a provider search catalogue, and a spread
of requests covering every status. New requests you make in demo mode walk
themselves through `searching → downloading → importing → available` so the
Requests screen is actually alive.

Playback works too — `DemoAudioFactory` synthesises a real WAV per track at
exactly the duration the metadata claims, so scrubbing, next/previous, the lock
screen and Now Playing all behave as they will against the real backend.

Four ways in:

| | |
|---|---|
| **Tap "Explore demo mode"** on the sign-in screen | easiest |
| Launch argument | `-UseMockAPI` or `--mock` |
| Environment variable | `MYTUNES_MOCK=1` |
| Compile flag | `MOCK_API` in `SWIFT_ACTIVE_COMPILATION_CONDITIONS` |

From the command line:

```sh
xcrun simctl launch --console booted dev.notdone.mytunes -UseMockAPI
```

SwiftUI previews use the mock automatically, since an `AppModel` built with no
stored server URL falls back to it.

## Layout

```
ios/
  myTunes.xcodeproj/            generated; see scripts/generate_project.py
  myTunes/
    myTunesApp.swift            @main
    Support/Info.plist          UIBackgroundModes: audio, dark appearance
    Assets.xcassets/            app icon, accent colour, launch background
    Core/
      Models.swift              every object in API.md, as Codable types
      APIError.swift            the error envelope + client-side failures
      MyTunesAPI.swift          the protocol both clients implement
      APIClient.swift           real HTTP: tokens, refresh, stream tokens
      MockAPIClient.swift       in-memory sample data
      DemoAudio.swift           synthesised WAVs for demo playback
      KeychainStore.swift       token storage
      ServerSettings.swift      server URL normalisation and persistence
      AppModel.swift            session state, dependency wiring
    Player/
      PlayerEngine.swift        AVPlayer, queue, audio session, Now Playing,
                                remote commands, interruptions, route changes
    ViewModels/                 one @Observable model per screen
    Views/                      SwiftUI, dark-first
```

Nothing above `MyTunesAPI` knows about HTTP; nothing outside `PlayerEngine`
touches AVFoundation.

## Playback

- `AVPlayer` with an app-owned queue: next, previous (restarts the track when
  more than 3s in), play-at-index, play-next, append, reorder and remove.
- Shuffle (preserving the original order so it can be undone) and repeat
  off/all/one.
- `AVAudioSession` category `.playback`, policy `.longFormAudio`, activated
  lazily off the main thread so launching the app doesn't duck other audio.
- `audio` background mode, so playback survives the screen locking.
- `MPNowPlayingInfoCenter` with title, artist, album, duration, elapsed time
  and artwork (a generated cover when the server has none, so the lock screen
  is never blank).
- `MPRemoteCommandCenter` for play, pause, toggle, next, previous, scrub,
  shuffle and repeat.
- Interruptions (calls, Siri) pause and resume on `.shouldResume`; pulling
  headphones out (`.oldDeviceUnavailable`) pauses rather than blasting the
  speaker; media-services resets rebuild the session.
- Scrubbing seeks with zero tolerance, which depends on the server's HTTP
  range support.
- Plays over 10 seconds are reported to `POST /history`, fire and forget.

## Accessibility

System fonts throughout, so Dynamic Type works. Every control has an
`accessibilityLabel`; the scrubber has an `accessibilityValue`; download
progress is announced as a percentage; artwork is hidden from VoiceOver and the
surrounding row carries the description.

## Known gaps (v2)

- No offline downloads or on-device cache; everything streams.
- No gapless playback or next-item prebuffering (single `AVPlayer`, items
  swapped on track change).
- No CarPlay scene, no widgets, no Live Activity for in-flight requests.
- Admin-only request views (`?all=true`, `?user_id=`) are not surfaced.
- Library paging is a single 200-item fetch per collection rather than
  incremental paging.
- Plays are reported one at a time rather than batched.
