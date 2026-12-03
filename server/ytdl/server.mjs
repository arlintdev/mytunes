// mytunes-ytdl: the YouTube download sidecar for myTunes.
//
// Why this service exists at all. yt-dlp needs Python, ffmpeg and a JavaScript
// runtime (YouTube gates playback behind a player challenge that has to be
// executed). The myTunes image is FROM scratch: a 20 MB static binary, non-root,
// read-only rootfs, every capability dropped. Adding that toolchain to it would
// trade the entire hardening posture for one provider. So the tools live here
// instead, in a container that:
//
//   - listens only on the internal bridge network, with traefik.enable=false,
//   - holds the only read-write mount of the music library (myTunes keeps its
//     read-only one),
//   - and speaks a small HTTP API that the Go provider is a plain client of.
//
// The API, all JSON:
//
//   GET    /healthz          { status, yt_dlp, ffmpeg, node, jobs }
//   GET    /search?q=&limit=&kind=songs|videos
//                            { results: [ { id, title, channel, duration, url } ] }
//   GET    /videos/:id       { id, title, channel, duration, url, upload_date }
//   POST   /jobs             { video_id, dir, filename, tags: { artist, album, title } }
//                            -> 201 { id, state }
//   POST   /jobs             { kind: "video", video_id, max_height? }
//                            -> 201 { id, state }; a music video, filed as
//                            .mytunes-video/<video_id>.mp4 (fast-start H.264/AAC)
//   GET    /jobs/:id         { id, state, progress, detail, error, path, video? }
//   DELETE /jobs/:id         -> 204, kills the download and removes partials
//
// Jobs live in memory. A restart forgets them, which the provider handles: an
// unknown job is "not found", the poller leaves the request alone, and the
// library scanner still completes it if the audio made it to disk.
//
// Audio is produced as AAC in an MP4 container (.m4a), and that choice is
// forced by the client, not by the indexer.
//
// YouTube usually offers Opus, and keeping it would avoid re-encoding. But
// Opus arrives in an Ogg container, and Apple's AVFoundation has no Ogg
// support whatsoever — iOS 17+ can decode Opus, only ever inside CAF or MP4.
// An .opus file therefore indexes perfectly, shows up in the library with
// correct metadata, and then silently fails to play on an iPhone. "The
// scanner reads it" is not the same question as "the player decodes it".
//
// YouTube serves an AAC stream alongside Opus for almost every video, so
// asking for m4a first is a remux (ffmpeg -c copy) with no generation loss.
// The fallbacks below only re-encode when no AAC stream exists at all.

import { createServer } from 'node:http'
import { spawn } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import fs from 'node:fs/promises'
import path from 'node:path'

import { BadRequest, firstError, inFlight, isVideoID, resolveTarget, videoURL } from './safety.mjs'

const PORT = Number(process.env.PORT ?? 8098)
const MUSIC_ROOT = path.resolve(process.env.MUSIC_ROOT ?? '/music')
const TOKEN = (process.env.YTDL_TOKEN ?? '').trim()
const MAX_CONCURRENT = Number(process.env.MAX_CONCURRENT ?? 2)
const SEARCH_TIMEOUT_MS = Number(process.env.SEARCH_TIMEOUT_MS ?? 60_000)
const DOWNLOAD_TIMEOUT_MS = Number(process.env.DOWNLOAD_TIMEOUT_MS ?? 30 * 60_000)
// Finished jobs are forgotten after this long. The provider stops polling once
// a request is terminal, so nothing needs them after that.
const JOB_TTL_MS = Number(process.env.JOB_TTL_MS ?? 60 * 60_000)
// The YouTube Music search fallback has to resolve each hit separately for its
// channel and duration, so it is capped — both for latency and because each
// resolve is its own Python process.
const MAX_SEARCH_RESOLVE = Number(process.env.MAX_SEARCH_RESOLVE ?? 10)
const SEARCH_RESOLVE_CONCURRENCY = Number(process.env.SEARCH_RESOLVE_CONCURRENCY ?? 4)
// The tallest music video kept, in lines. 1080 is a sharp picture on any phone
// or laptop at a size a library can afford — about 60 to 120 MB a song; 720
// roughly halves that. A job may ask for less, never for more.
const VIDEO_MAX_HEIGHT = clampHeight(Number(process.env.VIDEO_MAX_HEIGHT ?? 1080), 1080)
// Partial downloads land here, inside the music root so the final move is a
// rename on the same filesystem rather than a copy. The leading dot keeps the
// directory invisible to the myTunes scanner, which skips dot-directories — a
// half-downloaded file must never be indexed as a track.
const WORK_DIR = path.join(MUSIC_ROOT, '.mytunes-ytdl')
// Music videos, one file per YouTube video, named by its id. Hidden for the
// same reason: .mp4 is also an audio container the scanner reads, and a video
// in plain sight would be indexed as a second copy of the song. myTunes finds
// a video by the path this service reports, never by scanning for it. Named by
// id rather than by song, so nothing in a song's folder or title has to be a
// safe file name, and a song asked for twice reuses the file.
const VIDEO_DIR = path.join(MUSIC_ROOT, '.mytunes-video')

// yt-dlp needs a JS runtime to solve YouTube's player challenges; this image
// ships Node, so point it there rather than letting it hunt for Deno. Without
// this flag downloads fail in ways that look like network errors.
const YTDLP_BASE = ['--no-warnings', '--js-runtimes', 'node']

const log = (...args) => console.log(new Date().toISOString(), ...args)
const logErr = (...args) => console.error(new Date().toISOString(), ...args)

// --- running yt-dlp ---------------------------------------------------------

/**
 * Run a command to completion and return stdout.
 *
 * On failure the rejection carries yt-dlp's own first ERROR line ("Video
 * unavailable", "Private video", "Sign in to confirm your age") rather than an
 * exit code, because that string is what eventually reaches a user looking at
 * a failed request in the app.
 */
function run(cmd, args, { timeoutMs = SEARCH_TIMEOUT_MS, onLine } = {}) {
  return new Promise((resolve, reject) => {
    const proc = spawn(cmd, args, { stdio: ['ignore', 'pipe', 'pipe'] })
    let out = ''
    let err = ''
    let timedOut = false

    proc.stdout.setEncoding('utf8')
    proc.stderr.setEncoding('utf8')
    proc.stdout.on('data', (d) => {
      out += d
      if (onLine) for (const line of String(d).split('\n')) onLine(line)
    })
    proc.stderr.on('data', (d) => {
      err += d
      if (onLine) for (const line of String(d).split('\n')) onLine(line)
    })

    const timer = setTimeout(() => {
      timedOut = true
      proc.kill('SIGKILL')
    }, timeoutMs)

    proc.on('error', (e) => {
      clearTimeout(timer)
      reject(new Error(`${cmd}: ${e.message}`))
    })
    proc.on('close', (code) => {
      clearTimeout(timer)
      if (timedOut) return reject(new Error(`${cmd} timed out after ${Math.round(timeoutMs / 1000)}s`))
      if (code === 0) return resolve(out)
      reject(new Error(firstError(err) || `${cmd} exited with ${code}`))
    })
  })
}

function toVideo(meta) {
  return {
    id: meta.id ?? '',
    title: meta.title ?? '',
    channel: meta.channel ?? meta.uploader ?? meta.playlist_uploader ?? '',
    duration: typeof meta.duration === 'number' ? Math.round(meta.duration) : null,
    url: meta.webpage_url ?? videoURL(meta.id),
    upload_date: meta.upload_date ?? '',
    // YouTube Music uploads carry real music metadata — the track name and
    // artist as the label filed them, not as an uploader typed them into a
    // video title. Passed through for the provider to prefer when it is there;
    // a flat search result has none of it.
    artist: meta.artist ?? '',
    track: meta.track ?? '',
    album: meta.album ?? '',
  }
}

/**
 * Top-N search results.
 *
 * Two routes, because YouTube's own search endpoint cannot be relied on. The
 * fast one is `ytsearchN:` with flat extraction — one call, about a second, and
 * it carries the channel and duration. It is also intermittent: on 2026-12-01
 * it answered "Downloading 0 items" for every query for a stretch of several
 * minutes, on three yt-dlp versions, from this host, and then started working
 * again. The query reaches YouTube and YouTube answers with nothing.
 *
 * So when it comes back empty we fall back to YouTube Music's "songs" search,
 * which kept working throughout, and which for a *music* service returns
 * better hits anyway: studio recordings rather than lyric videos and live
 * clips.
 *
 * The fallback costs more. Its flat entries carry only an id and a title, so
 * the top few are resolved in parallel for the channel, duration and track
 * metadata — about four seconds in all, against one. That is the price of
 * search working at all, and the fast path takes over again by itself the day
 * YouTube's search endpoint starts answering.
 */
async function search(query, limit, kind = 'songs') {
  const direct = await ytsearch(query, limit)
  if (direct.length > 0) return withChannels(direct)

  log(`[search] ytsearch returned nothing for ${JSON.stringify(query)}; trying YouTube Music ${kind}`)
  const ids = await musicSearchIDs(query, Math.min(limit, MAX_SEARCH_RESOLVE), kind)
  if (ids.length === 0) return []

  const resolved = await resolveMany(ids)
  return resolved.filter((v) => v && isVideoID(v.id))
}

/**
 * Fill in the channel for flat results that came back without one.
 *
 * YouTube's search response is not consistent about it: the same query a minute
 * apart returns entries with `channel` set and entries without. A result with
 * no channel is nearly useless to a music library — it becomes "Unknown
 * Artist", and myTunes cannot tell that the track is one it already has — so
 * those entries are resolved individually. In the common case none are missing
 * and this costs nothing.
 */
async function withChannels(results) {
  const missing = results.filter((v) => !v.channel).slice(0, MAX_SEARCH_RESOLVE)
  if (missing.length === 0) return results

  log(`[search] ${missing.length} of ${results.length} results came back with no channel; resolving those`)
  const fixed = await resolveMany(missing.map((v) => v.id))
  const byID = new Map(fixed.filter(Boolean).map((v) => [v.id, v]))
  return results.map((v) => byID.get(v.id) ?? v)
}

/** Resolve ids in parallel, a few at a time; a failure becomes null. */
function resolveMany(ids) {
  return mapLimit(ids, SEARCH_RESOLVE_CONCURRENCY, (id) =>
    resolve(id).catch((err) => {
      logErr(`[search] resolving ${id} failed: ${err.message ?? err}`)
      return null
    }),
  )
}

/** YouTube's own search: one flat call carrying id, title, channel, duration. */
async function ytsearch(query, limit) {
  const out = await run('yt-dlp', [
    ...YTDLP_BASE,
    '--flat-playlist',
    '--dump-json',
    `ytsearch${limit}:${query}`,
  ])
  return out
    .split('\n')
    .filter((l) => l.trim().startsWith('{'))
    .map((l) => toVideo(JSON.parse(l)))
    .filter((v) => isVideoID(v.id))
}

/**
 * YouTube Music's search, which returns ids and titles only. The fragment
 * selects the tab: `#songs` for studio recordings (a download's source), or
 * `#videos` for music videos, which is the tab a "songs" search would never
 * return — its hits are Art Tracks, a still picture over the audio.
 */
async function musicSearchIDs(query, limit, kind = 'songs') {
  const tab = kind === 'videos' ? 'videos' : 'songs'
  const url = `https://music.youtube.com/search?q=${encodeURIComponent(query)}#${tab}`
  const out = await run('yt-dlp', [
    ...YTDLP_BASE,
    '--flat-playlist',
    '--playlist-end',
    String(limit),
    '--print',
    '%(id)s',
    url,
  ])
  return out
    .split('\n')
    .map((l) => l.trim())
    .filter((id) => isVideoID(id))
    .slice(0, limit)
}

/** Run fn over items, at most `limit` at a time, keeping input order. */
async function mapLimit(items, limit, fn) {
  const out = new Array(items.length)
  let next = 0
  const workers = Array.from({ length: Math.min(limit, items.length) }, async () => {
    while (true) {
      const i = next++
      if (i >= items.length) return
      out[i] = await fn(items[i])
    }
  })
  await Promise.all(workers)
  return out
}

/** Full metadata for one video, which is what a download is named from. */
async function resolve(id) {
  const out = await run('yt-dlp', [
    ...YTDLP_BASE,
    '--no-playlist',
    '--skip-download',
    '--dump-single-json',
    videoURL(id),
  ])
  const meta = JSON.parse(out)
  if (meta._type === 'playlist') throw new Error('that id is a playlist, not a video')
  return toVideo(meta)
}

// --- jobs -------------------------------------------------------------------

/** @type {Map<string, Job>} */
const jobs = new Map()
const queue = []
let active = 0

class Job {
  constructor(spec) {
    this.id = randomUUID()
    this.spec = spec
    this.state = 'queued'
    this.progress = null
    this.detail = 'queued'
    this.error = ''
    this.path = ''
    // For a music video: { width, height, duration } once it is filed.
    this.video = null
    this.proc = null
    this.cancelled = false
    this.finishedAt = 0
    this.workDir = path.join(WORK_DIR, this.id)
  }

  view() {
    return {
      id: this.id,
      state: this.state,
      progress: this.progress,
      detail: this.detail,
      error: this.error,
      path: this.path,
      ...(this.video ? { video: this.video } : {}),
    }
  }

  set(state, detail, extra = {}) {
    this.state = state
    this.detail = detail
    Object.assign(this, extra)
    if (state === 'done' || state === 'failed' || state === 'cancelled') {
      this.finishedAt = Date.now()
      // Progress is meaningful only while downloading; the myTunes contract
      // promises clients it is null in every other state.
      this.progress = null
    }
  }
}

function enqueue(spec) {
  const existing = inFlight(jobs, spec)
  if (existing) return { job: existing, reused: true }
  const job = new Job(spec)
  jobs.set(job.id, job)
  queue.push(job)
  pump()
  return { job, reused: false }
}

function pump() {
  while (active < MAX_CONCURRENT && queue.length > 0) {
    const job = queue.shift()
    if (job.cancelled) continue
    active++
    ;(job.spec.kind === 'video' ? runVideoJob(job) : runJob(job))
      .catch((err) => {
        logErr(`[job ${job.id}] unexpected failure:`, err)
        job.set('failed', 'the download failed', { error: String(err.message ?? err) })
      })
      .finally(() => {
        active--
        pump()
      })
  }
}

async function runJob(job) {
  const { video_id: id, dir, filename, tags } = job.spec
  const { absDir } = resolveTarget(MUSIC_ROOT, dir, filename)

  await fs.mkdir(job.workDir, { recursive: true })
  try {
    job.set('downloading', 'starting the download', { progress: 0 })
    const downloaded = await download(job, id)
    if (job.cancelled) return

    job.set('importing', 'tagging and filing the audio')
    const tagged = await tag(job, downloaded, tags, id)
    if (job.cancelled) return

    const finalPath = await place(job, absDir, filename, tagged)
    await thumbnail(job, absDir)

    job.set('done', 'in the library', { path: path.relative(MUSIC_ROOT, finalPath) })
    log(`[job ${job.id}] done: ${path.relative(MUSIC_ROOT, finalPath)}`)
  } catch (err) {
    if (job.cancelled) return
    const msg = String(err?.message ?? err)
    logErr(`[job ${job.id}] failed: ${msg}`)
    job.set('failed', 'the download failed', { error: msg })
  } finally {
    await fs.rm(job.workDir, { recursive: true, force: true }).catch(() => {})
  }
}

const PROGRESS_LINE = /\[download\]\s+([\d.]+)%\s+of\s+([^\s]+)/
const SIZE_ONLY = /\[download\]\s+([\d.]+)%/

/** Download the best audio stream, reporting progress as it goes. */
function download(job, id) {
  return ytdlp(job, [
    ...YTDLP_BASE,
    '--no-playlist',
    '--newline', // one progress line each, rather than carriage returns
    '--progress',
    '--no-mtime', // keep the file's mtime as "now", not the upload date
    '--retries',
    '3',
    '--socket-timeout',
    '30',
    // Prefer a native AAC stream so the step below is a remux rather than a
    // re-encode. The fallbacks descend from "already m4a", to "any AAC
    // codec", to "anything" — only the last can require transcoding.
    '-f',
    'bestaudio[ext=m4a]/bestaudio[acodec^=mp4a]/bestaudio/best',
    // Always land on AAC-in-MP4. ffmpeg copies the stream when it is already
    // AAC and re-encodes only when it is not, so the common path costs
    // nothing and the output always plays on iOS.
    '-x',
    '--audio-format',
    'm4a',
    '--audio-quality',
    '0',
    // A cover image for the album, written as cover.jpg below. The scanner
    // picks up sidecar covers, so the library gets artwork for free.
    '--write-thumbnail',
    '--convert-thumbnails',
    'jpg',
    '-o',
    path.join(job.workDir, 'audio.%(ext)s'),
    // The thumbnail gets its own name. Without this it is written as
    // audio.jpg, which collides with the audio output template and leaves
    // two files called audio.* in the work directory.
    '-o',
    `thumbnail:${path.join(job.workDir, 'cover.%(ext)s')}`,
    videoURL(id),
  ], async (entries) => {
    // By extension, not just by name: yt-dlp also writes a thumbnail, and
    // depending on whether it converted one it may name it after the audio
    // output template. Handing a JPEG to the tagging step fails in a way
    // that looks like an ffmpeg bug ("-map 0:a matches no streams").
    const audio = entries.find(
      (e) => e.startsWith('audio.') && AUDIO_EXTS.has(path.extname(e).toLowerCase()),
    )
    if (!audio) throw new Error(`yt-dlp produced no audio file (got: ${entries.join(', ')})`)
    return path.join(job.workDir, audio)
  })
}

/**
 * Run yt-dlp for a job, turning its progress lines into job state, and hand
 * the work directory's listing to `pick` for the file it produced.
 */
function ytdlp(job, args, pick) {
  return new Promise((resolve, reject) => {
    const proc = spawn('yt-dlp', args, { stdio: ['ignore', 'pipe', 'pipe'] })
    job.proc = proc
    let err = ''
    let timedOut = false

    const handleLine = (line) => {
      const m = PROGRESS_LINE.exec(line) ?? SIZE_ONLY.exec(line)
      if (m) {
        const pct = Math.max(0, Math.min(100, Number(m[1])))
        const of = m[2] ? ` of ${m[2]}` : ''
        job.set('downloading', `${pct.toFixed(0)}%${of}`, { progress: pct / 100 })
        return
      }
      if (/^\[ExtractAudio\]/.test(line) || /^\[Merger\]/.test(line)) {
        job.set('importing', job.spec.kind === 'video' ? 'joining the picture and sound' : 'extracting the audio stream')
      }
    }

    proc.stdout.setEncoding('utf8')
    proc.stderr.setEncoding('utf8')
    let stdoutRest = ''
    proc.stdout.on('data', (d) => {
      const lines = (stdoutRest + d).split('\n')
      stdoutRest = lines.pop() ?? ''
      for (const l of lines) handleLine(l)
    })
    proc.stderr.on('data', (d) => {
      err += d
      for (const l of String(d).split('\n')) if (l.trim()) logErr(`[job ${job.id}] yt-dlp: ${l.trim()}`)
    })

    const timer = setTimeout(() => {
      timedOut = true
      proc.kill('SIGKILL')
    }, DOWNLOAD_TIMEOUT_MS)

    proc.on('error', (e) => {
      clearTimeout(timer)
      job.proc = null
      reject(new Error(`yt-dlp: ${e.message}`))
    })
    proc.on('close', async (code, signal) => {
      clearTimeout(timer)
      job.proc = null
      if (job.cancelled) return resolve(null)
      if (timedOut) return reject(new Error('the download timed out'))
      if (code !== 0) {
        return reject(new Error(firstError(err) || `yt-dlp exited with ${code ?? signal}`))
      }
      try {
        resolve(await pick(await fs.readdir(job.workDir)))
      } catch (e) {
        reject(e)
      }
    })
  })
}

// Containers the myTunes scanner reads (internal/audio). Anything else has to
// be transcoded, which is the only case where we spend CPU on re-encoding.
const SCANNABLE = new Set(['.opus', '.m4a', '.mp3', '.flac', '.ogg', '.oga'])

// Everything yt-dlp might plausibly hand back as the audio file, including the
// containers that need remuxing. Anything outside this is not audio at all.
const AUDIO_EXTS = new Set([
  ...SCANNABLE,
  '.webm',
  '.weba',
  '.mp4',
  '.m4b',
  '.aac',
  '.wav',
  '.mka',
  '.mkv',
])

/**
 * Write the tags myTunes needs and leave the audio stream untouched.
 *
 * The tags are not decoration: the library scanner reads artist, album and
 * title out of the file, and an open request completes when an album matching
 * (artist, title) appears. An untagged file would be indexed under its path
 * and the request would never reconcile.
 */
async function tag(job, audioPath, tags, id) {
  let ext = path.extname(audioPath).toLowerCase()
  let codecArgs = ['-c', 'copy']

  if (!SCANNABLE.has(ext)) {
    // Concrete reason to transcode, and the only one: myTunes cannot scan this
    // container, so a file left as it is would not be playable at all. Opus at
    // 160k is transparent for a YouTube-sourced stream.
    logErr(`[job ${job.id}] ${ext || 'unknown container'} is not scannable; transcoding to opus`)
    ext = '.opus'
    codecArgs = ['-c:a', 'libopus', '-b:a', '160k']
    job.set('importing', 'converting to a format the library can read')
  }

  const out = path.join(job.workDir, `tagged${ext}`)
  await run(
    'ffmpeg',
    [
      '-hide_banner',
      '-loglevel',
      'error',
      '-nostdin',
      '-i',
      audioPath,
      '-map',
      '0:a',
      '-map_metadata',
      '-1', // drop whatever YouTube put in there; ours is better
      ...codecArgs,
      '-metadata',
      `artist=${tags.artist}`,
      '-metadata',
      `album_artist=${tags.artist}`,
      '-metadata',
      `album=${tags.album}`,
      '-metadata',
      `title=${tags.title}`,
      '-metadata',
      `comment=https://youtu.be/${id}`,
      out,
    ],
    { timeoutMs: DOWNLOAD_TIMEOUT_MS },
  )
  return out
}

/**
 * Move the finished file into the library.
 *
 * Never overwrites: the music root holds real user data, and a download must
 * only ever add to it. A name already taken gets the video id appended, which
 * is both unique and traceable.
 */
async function place(job, absDir, filename, taggedPath) {
  await fs.mkdir(absDir, { recursive: true })
  const ext = path.extname(taggedPath)

  let target = path.join(absDir, filename + ext)
  if (await exists(target)) {
    // The same video already filed here — requested again after it arrived.
    // Every file this sidecar writes carries its YouTube link in the comment
    // tag, so that is checked rather than guessed from the name: a different
    // video with the same title (a live version, a replacement) is a
    // different song and still gets its own [id] file.
    if (await sameVideo(target, job.spec.video_id)) {
      await fs.rm(taggedPath, { force: true })
      log(`[job ${job.id}] already in the library as ${path.relative(MUSIC_ROOT, target)}; not filed twice`)
      return target
    }
    target = path.join(absDir, `${filename} [${job.spec.video_id}]${ext}`)
  }
  if (await exists(target)) {
    throw new Error(`${path.relative(MUSIC_ROOT, target)} already exists`)
  }

  await fs.rename(taggedPath, target)
  // yt-dlp and ffmpeg run as this container's user; the file has to be
  // readable by the myTunes process, which runs as a different uid.
  await fs.chmod(target, 0o644).catch(() => {})
  return target
}

/**
 * Put the video thumbnail beside the audio as cover.<ext>, so the myTunes
 * scanner picks it up as the album's artwork (it looks for sidecar covers).
 *
 * The file is found by extension rather than by name: yt-dlp names a converted
 * thumbnail after the audio output template, not the thumbnail one, and which
 * of the two it uses depends on whether a conversion happened at all.
 */
async function thumbnail(job, absDir) {
  const entries = await fs.readdir(job.workDir).catch(() => [])
  const found = ['.jpg', '.jpeg', '.png']
    .flatMap((ext) => entries.filter((e) => e.toLowerCase().endsWith(ext)))
    .at(0)
  if (!found) return

  const dest = path.join(absDir, 'cover' + path.extname(found).toLowerCase())
  // Never replace artwork that is already there.
  if (await exists(dest)) return
  await fs.rename(path.join(job.workDir, found), dest).catch(() => {})
  await fs.chmod(dest, 0o644).catch(() => {})
}

// sameVideo reports whether an existing file is this video, by the YouTube
// link tag() wrote into its comment. Anything it cannot read is "not the
// same", which errs towards keeping both — a duplicate is visible and
// removable, a lost song is not.
async function sameVideo(file, videoID) {
  try {
    const out = await run('ffprobe', [
      '-v', 'error', '-show_entries', 'format_tags=comment',
      '-of', 'default=noprint_wrappers=1:nokey=1', file,
    ], { timeoutMs: 15_000 })
    return out.trim() === `https://youtu.be/${videoID}`
  } catch {
    return false
  }
}

async function exists(p) {
  try {
    await fs.stat(p)
    return true
  } catch {
    return false
  }
}

/** Kill a job and drop its partial files. */
async function cancel(job) {
  job.cancelled = true
  if (job.proc && job.proc.exitCode === null) {
    job.proc.kill('SIGKILL')
  }
  job.set('cancelled', 'cancelled')
  await fs.rm(job.workDir, { recursive: true, force: true }).catch(() => {})
  log(`[job ${job.id}] cancelled`)
}

// --- music videos -----------------------------------------------------------
//
// A music video is filed as <music root>/.mytunes-video/<video id>.mp4, one
// MP4 that every client can play as it streams:
//
//   - H.264 video and AAC audio, because that pair is the one AVPlayer on
//     every iPhone and Mac and ExoPlayer on every Android phone decode in
//     hardware. YouTube offers it for almost every video up to 1080p, so the
//     common case is a remux; VP9 and AV1 are transcoded only when there is
//     nothing else.
//   - The index ("moov") at the front of the file (`+faststart`), so a player
//     can start after the first few hundred kilobytes rather than reading to
//     the end of a 100 MB file to find out where anything is.
//   - No taller than VIDEO_MAX_HEIGHT.

function clampHeight(h, fallback) {
  if (!Number.isFinite(h) || h <= 0) return fallback
  return Math.max(144, Math.min(2160, Math.trunc(h)))
}

async function runVideoJob(job) {
  const { video_id: id } = job.spec
  const height = Math.min(job.spec.max_height ?? VIDEO_MAX_HEIGHT, VIDEO_MAX_HEIGHT)

  await fs.mkdir(job.workDir, { recursive: true })
  try {
    job.set('downloading', 'starting the download', { progress: 0 })
    const downloaded = await downloadVideo(job, id, height)
    if (job.cancelled) return

    job.set('importing', 'preparing the video for streaming')
    const ready = await streamable(job, downloaded, height)
    if (job.cancelled) return

    const finalPath = await placeVideo(id, ready)
    const probed = await probeVideo(finalPath)
    job.set('done', 'in the library', { path: path.relative(MUSIC_ROOT, finalPath), video: probed })
    log(`[job ${job.id}] video done: ${path.relative(MUSIC_ROOT, finalPath)} (${probed.width}x${probed.height})`)
  } catch (err) {
    if (job.cancelled) return
    const msg = String(err?.message ?? err)
    logErr(`[job ${job.id}] video failed: ${msg}`)
    job.set('failed', 'the download failed', { error: msg })
  } finally {
    await fs.rm(job.workDir, { recursive: true, force: true }).catch(() => {})
  }
}

function downloadVideo(job, id, height) {
  const h = `[height<=${height}]`
  return ytdlp(job, [
    ...YTDLP_BASE,
    '--no-playlist',
    '--newline',
    '--progress',
    '--no-mtime',
    '--retries',
    '3',
    '--socket-timeout',
    '30',
    // H.264 + AAC first, so the step after is a remux. Then any MP4, then
    // anything at all, which streamable() transcodes.
    '-f',
    [
      `bv*${h}[vcodec^=avc1]+ba[acodec^=mp4a]`,
      `b${h}[vcodec^=avc1][acodec^=mp4a]`,
      `bv*${h}+ba`,
      `b${h}`,
      'b',
    ].join('/'),
    '--merge-output-format',
    'mp4',
    '-o',
    path.join(job.workDir, 'video.%(ext)s'),
    videoURL(id),
  ], async (entries) => {
    const found = entries.find((e) => e.startsWith('video.') && !e.endsWith('.part') && !e.includes('.f'))
      ?? entries.find((e) => e.startsWith('video.') && !e.endsWith('.part'))
    if (!found) throw new Error(`yt-dlp produced no video file (got: ${entries.join(', ')})`)
    return path.join(job.workDir, found)
  })
}

/** The codecs and size of a file's first video and audio streams. */
async function probeStreams(file) {
  const out = await run('ffprobe', [
    '-v', 'error',
    '-show_entries', 'stream=codec_type,codec_name,width,height:format=duration',
    '-of', 'json',
    file,
  ])
  const meta = JSON.parse(out)
  const streams = meta.streams ?? []
  const v = streams.find((x) => x.codec_type === 'video')
  const a = streams.find((x) => x.codec_type === 'audio')
  return {
    video: v?.codec_name ?? '',
    audio: a?.codec_name ?? '',
    width: v?.width ?? 0,
    height: v?.height ?? 0,
    duration: Math.round(Number(meta.format?.duration ?? 0)),
  }
}

async function probeVideo(file) {
  const p = await probeStreams(file)
  return { width: p.width, height: p.height, duration: p.duration }
}

/**
 * Turn whatever yt-dlp produced into a fast-start H.264/AAC MP4 — copying the
 * streams that are already right and re-encoding only the ones that are not.
 */
async function streamable(job, file, height) {
  const p = await probeStreams(file)
  if (!p.video) throw new Error('that upload has no picture')
  const copyVideo = p.video === 'h264' && p.height <= height
  const copyAudio = p.audio === 'aac'
  if (!copyVideo) {
    logErr(`[job ${job.id}] ${p.video} ${p.width}x${p.height} is not streamable everywhere; transcoding to H.264`)
    job.set('importing', 'converting the video so every device can play it')
  }
  const out = path.join(job.workDir, 'ready.mp4')
  await run('ffmpeg', [
    '-hide_banner', '-loglevel', 'error', '-nostdin',
    '-i', file,
    '-map', '0:v:0', '-map', '0:a:0?',
    '-map_metadata', '-1',
    ...(copyVideo
      ? ['-c:v', 'copy']
      : ['-c:v', 'libx264', '-preset', 'veryfast', '-crf', '21', '-pix_fmt', 'yuv420p',
          '-vf', `scale=-2:'min(${height},ih)'`]),
    ...(copyAudio ? ['-c:a', 'copy'] : ['-c:a', 'aac', '-b:a', '192k']),
    '-movflags', '+faststart',
    '-metadata', `comment=https://youtu.be/${job.spec.video_id}`,
    out,
  ], { timeoutMs: DOWNLOAD_TIMEOUT_MS })
  return out
}

/**
 * File a finished video. Unlike a song, a video replaces a file of the same
 * name: the name is the video's id, so it can only be the same video, and the
 * new copy is the one just prepared to this service's current rules.
 */
async function placeVideo(id, ready) {
  await fs.mkdir(VIDEO_DIR, { recursive: true })
  await fs.chmod(VIDEO_DIR, 0o755).catch(() => {})
  const target = path.join(VIDEO_DIR, `${id}.mp4`)
  await fs.rename(ready, target)
  await fs.chmod(target, 0o644).catch(() => {})
  return target
}

// --- health -----------------------------------------------------------------

let toolCache = { at: 0, yt_dlp: '', ffmpeg: '' }

async function tools() {
  if (Date.now() - toolCache.at < 60_000 && toolCache.yt_dlp) return toolCache
  const [yt, ff] = await Promise.all([
    run('yt-dlp', ['--version'], { timeoutMs: 15_000 }).catch(() => ''),
    run('ffmpeg', ['-version'], { timeoutMs: 15_000 }).catch(() => ''),
  ])
  toolCache = {
    at: Date.now(),
    yt_dlp: yt.trim().split('\n')[0] ?? '',
    ffmpeg: (ff.match(/ffmpeg version (\S+)/) ?? [])[1] ?? '',
  }
  return toolCache
}

// --- HTTP -------------------------------------------------------------------

function send(res, status, body) {
  const buf = Buffer.from(JSON.stringify(body))
  res.writeHead(status, { 'Content-Type': 'application/json', 'Content-Length': buf.length })
  res.end(buf)
}

const fail = (res, status, message) => send(res, status, { error: message })

async function readJSON(req) {
  const chunks = []
  let size = 0
  for await (const chunk of req) {
    size += chunk.length
    if (size > 64 * 1024) throw new BadRequest('request body is too large')
    chunks.push(chunk)
  }
  if (size === 0) throw new BadRequest('a JSON body is required')
  try {
    return JSON.parse(Buffer.concat(chunks).toString('utf8'))
  } catch {
    throw new BadRequest('malformed JSON body')
  }
}

async function route(req, res, url) {
  const { pathname } = url

  if (req.method === 'GET' && pathname === '/healthz') {
    const t = await tools()
    const ok = t.yt_dlp !== '' && t.ffmpeg !== ''
    return send(res, 200, {
      status: ok ? 'ok' : 'degraded',
      yt_dlp: t.yt_dlp,
      ffmpeg: t.ffmpeg,
      node: process.version,
      music_root: MUSIC_ROOT,
      jobs: { active, queued: queue.length, known: jobs.size },
    })
  }

  if (req.method === 'GET' && pathname === '/search') {
    const q = (url.searchParams.get('q') ?? '').trim()
    if (!q) return fail(res, 400, 'q is required')
    let limit = Number(url.searchParams.get('limit') ?? 25)
    if (!Number.isFinite(limit) || limit <= 0) limit = 25
    limit = Math.min(Math.trunc(limit), 50)
    const kind = url.searchParams.get('kind') === 'videos' ? 'videos' : 'songs'
    try {
      return send(res, 200, { results: await search(q, limit, kind) })
    } catch (err) {
      return fail(res, 502, String(err.message ?? err))
    }
  }

  if (req.method === 'GET' && pathname.startsWith('/videos/')) {
    const id = decodeURIComponent(pathname.slice('/videos/'.length))
    if (!isVideoID(id)) return fail(res, 404, 'not a youtube video id')
    try {
      return send(res, 200, await resolve(id))
    } catch (err) {
      const msg = String(err.message ?? err)
      // "Video unavailable", "Private video", "This video has been removed" —
      // all of them mean the same thing to a caller.
      const gone = /unavailable|private|removed|does not exist|not a youtube|playlist/i.test(msg)
      return fail(res, gone ? 404 : 502, msg)
    }
  }

  if (req.method === 'POST' && pathname === '/jobs') {
    const body = await readJSON(req)
    if (!isVideoID(body.video_id)) return fail(res, 400, 'video_id must be a youtube video id')
    if (body.kind === 'video') return createVideoJob(res, body)
    const tags = body.tags ?? {}
    for (const k of ['artist', 'album', 'title']) {
      if (typeof tags[k] !== 'string' || tags[k].trim() === '') {
        return fail(res, 400, `tags.${k} is required`)
      }
      if (tags[k].length > 500) return fail(res, 400, `tags.${k} is too long`)
    }
    // Throws BadRequest for anything that would land outside the music root.
    resolveTarget(MUSIC_ROOT, body.dir, body.filename)

    const { job, reused } = enqueue({
      video_id: body.video_id,
      dir: body.dir,
      filename: body.filename,
      tags: { artist: tags.artist, album: tags.album, title: tags.title },
    })
    if (reused) {
      // 200, not 201: nothing was created. The caller polls the same job.
      log(`[job ${job.id}] reused for a repeat of ${body.video_id} -> ${body.dir}/${body.filename}`)
      return send(res, 200, { id: job.id, state: job.state })
    }
    log(`[job ${job.id}] queued ${body.video_id} -> ${body.dir}/${body.filename}`)
    return send(res, 201, { id: job.id, state: job.state })
  }

  if (pathname.startsWith('/jobs/')) {
    const id = decodeURIComponent(pathname.slice('/jobs/'.length))
    const job = jobs.get(id)
    if (!job) return fail(res, 404, 'no such job')
    if (req.method === 'GET') return send(res, 200, job.view())
    if (req.method === 'DELETE') {
      await cancel(job)
      res.writeHead(204)
      return res.end()
    }
  }

  return fail(res, 404, 'no such endpoint')
}

/**
 * POST /jobs with kind "video": { kind, video_id, max_height? }. The video
 * lands at .mytunes-video/<video id>.mp4 under the music root, and the job's
 * `path` says so once it is done.
 */
function createVideoJob(res, body) {
  let maxHeight = VIDEO_MAX_HEIGHT
  if (body.max_height !== undefined) {
    if (typeof body.max_height !== 'number') return fail(res, 400, 'max_height must be a number')
    maxHeight = clampHeight(body.max_height, VIDEO_MAX_HEIGHT)
  }
  const { job, reused } = enqueue({
    kind: 'video',
    video_id: body.video_id,
    max_height: maxHeight,
  })
  if (reused) return send(res, 200, { id: job.id, state: job.state })
  log(`[job ${job.id}] queued music video ${body.video_id}`)
  return send(res, 201, { id: job.id, state: job.state })
}

const server = createServer((req, res) => {
  const url = new URL(req.url ?? '/', `http://${req.headers.host ?? 'localhost'}`)

  // The sidecar can write to the music library, so on a shared bridge network
  // a token is worth requiring. /healthz stays open for the container health
  // check, which has no secret to offer.
  if (TOKEN && url.pathname !== '/healthz') {
    if (req.headers.authorization !== `Bearer ${TOKEN}`) {
      return fail(res, 401, 'a bearer token is required')
    }
  }

  route(req, res, url).catch((err) => {
    if (err instanceof BadRequest) return fail(res, 400, err.message)
    logErr('request failed:', err)
    fail(res, 500, 'internal error')
  })
})

// --- startup ----------------------------------------------------------------

/** Drop any work directories left behind by a previous process. */
async function cleanWorkDir() {
  await fs.mkdir(WORK_DIR, { recursive: true })
  for (const entry of await fs.readdir(WORK_DIR).catch(() => [])) {
    await fs.rm(path.join(WORK_DIR, entry), { recursive: true, force: true }).catch(() => {})
  }
}

setInterval(() => {
  const cutoff = Date.now() - JOB_TTL_MS
  for (const [id, job] of jobs) {
    if (job.finishedAt && job.finishedAt < cutoff) jobs.delete(id)
  }
}, 60_000).unref()

async function main() {
  // Fail loudly at startup rather than on the first download: a read-only or
  // missing music mount is a misconfiguration, not a per-request error.
  try {
    await fs.access(MUSIC_ROOT)
  } catch {
    throw new Error(`music root ${MUSIC_ROOT} is not accessible`)
  }
  await cleanWorkDir()

  const t = await tools()
  log(`mytunes-ytdl starting: node ${process.version}, yt-dlp ${t.yt_dlp || 'MISSING'}, ` +
    `ffmpeg ${t.ffmpeg || 'MISSING'}, music root ${MUSIC_ROOT}, ` +
    `token ${TOKEN ? 'required' : 'NOT required'}`)

  server.listen(PORT, '0.0.0.0')
  await once(server, 'listening')
  log(`listening on :${PORT}`)
}

for (const sig of ['SIGINT', 'SIGTERM']) {
  process.on(sig, () => {
    log(`${sig} received; stopping`)
    for (const job of jobs.values()) {
      if (job.proc && job.proc.exitCode === null) job.proc.kill('SIGKILL')
    }
    server.close(() => process.exit(0))
    setTimeout(() => process.exit(0), 5_000).unref()
  })
}

main().catch((err) => {
  logErr('mytunes-ytdl failed to start:', err.message ?? err)
  process.exit(1)
})
