# mytunes-ytdl — the YouTube download sidecar

A small HTTP service over `yt-dlp` and `ffmpeg`. myTunes' `youtube` provider
(`server/internal/provider/youtube`) is a plain client of it.

## Why it is a separate container

yt-dlp needs Python, ffmpeg and a JavaScript runtime — YouTube gates playback
behind a player challenge that has to be *executed*. The myTunes image is `FROM
scratch`: a 20 MB static binary, non-root, read-only rootfs, `cap_drop: ALL`.
Adding that toolchain to it would trade the entire hardening posture for one
provider.

So the tools live here, and the split buys three things:

- **myTunes keeps its read-only music mount.** This service holds the only
  read-write mount of the library. It is also the only thing that can write
  there, which is a much smaller blast radius than "the API server can write to
  your music".
- **The Go provider has no binary dependencies and no `exec`.** Adding a
  provider stays "one new package plus one registry line".
- **yt-dlp can be updated on its own cadence.** YouTube breaks it every few
  months; rebuilding a 300 MB sidecar is unrelated to shipping the API server.

It is reachable only on the internal bridge network, with `traefik.enable=false`
— it must never be internet-reachable.

## API

All JSON. `Authorization: Bearer $YTDL_TOKEN` on everything except `/healthz`
(the container health check has no secret to offer), when a token is set.

| | |
|---|---|
| `GET /healthz` | `{ status, yt_dlp, ffmpeg, node, music_root, jobs }`. `status` is `ok` only when both yt-dlp and ffmpeg answer. |
| `GET /search?q=&limit=&kind=` | `{ results: [ { id, title, channel, duration, url, upload_date, track, artist, album } ] }`. `kind` is `songs` (the default) or `videos`, which searches for music videos instead. See [Search](#search-is-two-routes-not-one) — about a second in the good case. |
| `GET /videos/:id` | One video's metadata. `404` for an unavailable, private or removed video. |
| `POST /jobs` | `{ video_id, dir, filename, tags: { artist, album, title } }` → `201 { id, state }`. `dir` is one to three `/`-separated components relative to the music root; `filename` has no extension (the chosen audio format decides it). |
| `POST /jobs` (video) | `{ kind: "video", video_id, max_height? }` → `201 { id, state }`. See [Music videos](#music-videos). |
| `GET /jobs/:id` | `{ id, state, progress, detail, error, path }`, plus `video: { width, height, duration }` for a finished video job. |
| `DELETE /jobs/:id` | `204`. Kills the download and removes the partial files. |

Job states: `queued` → `downloading` (with `progress` 0.0–1.0) → `importing` →
`done` (`path` is set, relative to the music root), or `failed` (`error` is
yt-dlp's own first `ERROR:` line, e.g. "Video unavailable") or `cancelled`.

Jobs are in memory. A restart forgets them, and the provider treats an unknown
job as "not found" — the myTunes poller then leaves the request alone and the
library scanner still completes it if the audio reached the disk.

## Search is two routes, not one

The fast route is the proven one: `yt-dlp --flat-playlist --dump-json
ytsearchN:<query>`. One call, about a second, no per-video fetches, and it
carries the channel and duration.

It is also not dependable, in two distinct ways, both observed on 2026-12-01
from this host on three yt-dlp versions:

1. **It returns nothing at all.** `[youtube:search] Playlist <query>:
   Downloading 0 items` — the query reaches YouTube, YouTube answers with an
   empty result set, exit code 0. It did this for every query for several
   minutes and then started working again.
2. **It returns results with no `channel`.** The same query a minute apart
   gives entries with the channel set and entries without. A result with no
   channel is nearly useless to a music library: it becomes "Unknown Artist",
   and myTunes cannot tell the track is one it already has.

So:

- **Nothing at all** → fall back to YouTube Music's songs search
  (`https://music.youtube.com/search?q=…#songs`), which kept working
  throughout and which, for a *music* service, returns better hits anyway:
  studio recordings rather than lyric videos and live covers. Its flat entries
  carry only an id and a title, so each is resolved for the rest.
- **Missing channels** → resolve just those entries.

Resolving is `yt-dlp --skip-download --dump-single-json` per video, a couple of
seconds each, run `SEARCH_RESOLVE_CONCURRENCY` at a time and capped at
`MAX_SEARCH_RESOLVE` hits. A search needing it takes about four seconds instead
of one. That is the price of search working at all, and the fast path takes
over again by itself.

A resolved video also carries YouTube Music's own `track`, `artist` and `album`
fields when it has them, which beat anything recoverable from a video title.

## What a download actually does

1. `yt-dlp --no-warnings --js-runtimes node --no-playlist -f bestaudio/best -x
   --audio-format best` into a work directory inside the music root.

   `--js-runtimes node` is the single most important flag here. Without a JS
   runtime, downloads fail in ways that look like network errors.

   `-x --audio-format best` is a **remux, not a re-encode**: YouTube's Opus
   stays Opus, in an `.opus` (Ogg) container the myTunes scanner reads. The only
   case that transcodes is a container myTunes cannot scan at all, and the log
   says so when it happens.
2. `ffmpeg -c copy` to write the tags (`artist`, `album_artist`, `album`,
   `title`, and the video URL in `comment`), dropping YouTube's own metadata.
   The tags are load-bearing: the scanner reads them, and an open request
   completes when an album matching *(artist, title)* appears.
3. Rename into `<music root>/<dir>/<filename>.<ext>`. The work directory is
   `<music root>/.mytunes-ytdl/<job>/`, so this is a rename on the same
   filesystem rather than a copy — and the leading dot keeps a half-downloaded
   file invisible to the scanner, which skips dot-directories.
4. The video thumbnail is written beside the audio as `cover.jpg` (the scanner
   picks up sidecar covers), unless one is already there.

Nothing is ever overwritten. A name already taken gets ` [<video id>]`
appended; if that is taken too the job fails rather than touching the existing
file.

## Music videos

A `video` job fetches a song's music video for myTunes to play beside the
song (docs/API.md §18). myTunes chooses which upload; this service only fetches
it and makes it streamable:

1. yt-dlp picks the best stream no taller than `max_height` (itself capped by
   `VIDEO_MAX_HEIGHT`), preferring H.264 video with AAC audio, which every
   phone decodes in hardware.
2. ffmpeg writes it as MP4, copying each stream that is already H.264 (no
   taller than the cap) or AAC and re-encoding only one that is not (libx264,
   AAC). Either way the index goes at the front of the file (`+faststart`), so
   a player starts on the first few hundred kilobytes and seeks with Range
   requests.
3. The file is filed as `<music root>/.mytunes-video/<video id>.mp4`. The
   leading dot keeps the scanner from indexing it as a song; the fixed name
   means a second request for the same upload finds it already there.

The finished job reports `path` (relative to the music root) and `video:
{ width, height, duration }`.

## Path safety

Everything written is checked twice: once by the Go provider
(`SanitizeComponent`, table-driven tests including `../`, newlines, control
characters, very long names and unicode) and again here in `safety.mjs`. That
is not redundancy for its own sake — this process is the one with a writable
mount of real user data, and a trust boundary where only one side validates is
not a boundary.

A component is refused if it is empty, `.`, `..`, starts with a dot, has edge
whitespace, ends with a dot, is over 200 bytes, or contains a path separator,
a control character or `:*?"<>|`. The resolved absolute path is then checked to
be inside the music root regardless.

## Configuration

| variable | default | notes |
|---|---|---|
| `PORT` | `8098` | Internal only. |
| `MUSIC_ROOT` | `/music` | Mounted read-write. Must exist at startup. |
| `YTDL_TOKEN` | — | When set, required as a bearer token. Must match myTunes' `MYTUNES_YTDL_TOKEN`. |
| `MAX_CONCURRENT` | `2` | Simultaneous downloads; the rest queue. |
| `MAX_SEARCH_RESOLVE` | `10` | Most search hits that may be resolved individually (see above). |
| `SEARCH_RESOLVE_CONCURRENCY` | `4` | How many of those at a time. Each is its own Python process. |
| `SEARCH_TIMEOUT_MS` | `60000` | Caps one search or metadata fetch. |
| `DOWNLOAD_TIMEOUT_MS` | `1800000` | Caps one download. |
| `JOB_TTL_MS` | `3600000` | How long a finished job is remembered. |
| `VIDEO_MAX_HEIGHT` | `1080` | Tallest music video fetched, whatever a job asks for. |

## Development

```sh
node --test          # the path-safety tests; no network, no filesystem
node --check server.mjs

MUSIC_ROOT=/tmp/mytunes-music PORT=8098 node server.mjs
curl -s 'localhost:8098/healthz' | jq
curl -s 'localhost:8098/search?q=radiohead+nude&limit=3' | jq
```

There are no npm dependencies: the service is two files on Node's standard
library.
