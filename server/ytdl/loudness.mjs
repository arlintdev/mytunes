// mytunes-loudness: the volume equalisation analyser.
//
// Why this is a separate process and not part of myTunes. Measuring EBU R128
// integrated loudness means decoding every sample of every file, and the
// myTunes image is FROM scratch — a static Go binary with no ffmpeg, no Python
// and no shell. Adding a decoder to it so it could compute a number that never
// changes would trade the whole hardening posture for a batch job.
//
// Why it is a separate process and not part of the ytdl sidecar, whose image it
// shares. They have opposite jobs and opposite mounts: ytdl *writes* the
// library and holds the only read-write mount of it, while this reads the
// library and mounts it read-only. Running the analyser inside the downloader
// would mean the measuring half could overwrite what it measured. One image,
// two services, two mounts — the image carries ffmpeg either way, so sharing
// it costs nothing and building a second ~500 MB image would.
//
// It is also not a provider. It acquires nothing, it appears in no search, and
// it has no entry in /api/v1/providers. It is a worker: it asks myTunes what
// has not been measured, measures it, and posts the numbers back.
//
//   GET  /api/v1/loudness/pending?limit=  -> { pending: [ { track_id, path, mtime } ], … }
//   POST /api/v1/loudness                 <- { results: [ { path, mtime, lufs, peak_dbtp } ] }
//
// Both authenticate with X-Worker-Key. It never holds a user's token, never
// sees an account, and the only thing it can do with its credential is report
// loudness figures.
//
// Nothing here is on a request path. If this service is stopped, deleted or
// never deployed, every track simply has no `gain_db` and the app plays files
// at their own level — which is what it did before volume equalisation
// existed. That is the intended failure mode: a measurement is an enhancement
// to playback, never a precondition for it.

import { spawn } from 'node:child_process'
import fs from 'node:fs/promises'
import path from 'node:path'

const MYTUNES_URL = (process.env.MYTUNES_URL || 'http://mytunes:8080').replace(/\/+$/, '')
const WORKER_KEY = process.env.WORKER_KEY || ''
const MUSIC_ROOT = process.env.MUSIC_ROOT || '/music'

// The music root as *myTunes* sees it. Paths arrive from the server as server
// paths, and the two containers usually mount the library at the same place —
// but they need not, so a mismatch is a config value rather than a crash.
const SERVER_MUSIC_ROOT = (process.env.SERVER_MUSIC_ROOT || MUSIC_ROOT).replace(/\/+$/, '')

const BATCH = clampInt(process.env.BATCH, 25, 1, 500)
const CONCURRENCY = clampInt(process.env.CONCURRENCY, 2, 1, 8)
// How long to wait after finding nothing to do. The analyser is not latency
// sensitive: a track that is a minute old and unmeasured plays at its own
// volume, which is the pre-existing behaviour and not a fault.
const IDLE_MS = clampInt(process.env.IDLE_SECONDS, 60, 5, 3600) * 1000
// After a batch that filled, go straight round again: a freshly imported album
// should be measured while the user is still looking at it.
const BUSY_MS = clampInt(process.env.BUSY_MS, 500, 0, 60_000)
// ffmpeg decodes faster than real time by a wide margin, but a damaged file can
// make it spin. Ten minutes is far past any legitimate track.
const FFMPEG_TIMEOUT_MS = clampInt(process.env.FFMPEG_TIMEOUT_SECONDS, 600, 30, 7200) * 1000

function clampInt(raw, def, lo, hi) {
  const n = Number.parseInt(raw ?? '', 10)
  if (!Number.isFinite(n)) return def
  return Math.min(hi, Math.max(lo, n))
}

const log = (level, msg, fields = {}) => {
  const parts = Object.entries(fields).map(([k, v]) => `${k}=${JSON.stringify(v)}`)
  console.log(`${new Date().toISOString()} ${level} ${msg}${parts.length ? ' ' + parts.join(' ') : ''}`)
}

// --- measurement -----------------------------------------------------------

// ebur128 rather than loudnorm. Both report integrated loudness; loudnorm
// resamples to 192 kHz internally to do it, which is several times slower for
// a number that comes out the same. `peak=true` adds the true-peak figure,
// which is not optional here: the gain cannot be clamped against clipping
// without it, and a quiet master that still peaks near full scale is common
// enough that guessing would clip real tracks.
const SUMMARY_RE = /Summary:/
const I_RE = /\bI:\s*(-?\d+(?:\.\d+)?)\s*LUFS/
const TRUE_PEAK_RE = /True peak:[\s\S]*?Peak:\s*(-?\d+(?:\.\d+)?)\s*dBFS/

export async function measure(file) {
  const args = [
    '-nostdin', '-hide_banner', '-nostats',
    // Decode one audio stream only. A file with cover art attached also has a
    // video stream, and feeding that to the filter is wasted work.
    '-i', file,
    '-map', '0:a:0',
    '-af', 'ebur128=peak=true',
    '-f', 'null', '-',
  ]

  const proc = spawn('ffmpeg', args, { stdio: ['ignore', 'ignore', 'pipe'] })

  let stderr = ''
  // ffmpeg writes the summary to stderr. Cap what is retained: a file that
  // provokes a warning per frame would otherwise grow this without bound, and
  // the summary is at the end.
  proc.stderr.on('data', (chunk) => {
    stderr += chunk
    if (stderr.length > 256 * 1024) stderr = stderr.slice(-128 * 1024)
  })

  const timer = setTimeout(() => proc.kill('SIGKILL'), FFMPEG_TIMEOUT_MS)
  const code = await new Promise((resolve) => {
    proc.on('error', () => resolve(-1))
    proc.on('close', (c) => resolve(c ?? -1))
  })
  clearTimeout(timer)

  if (code !== 0) {
    return { ok: false, reason: `ffmpeg exited ${code}` }
  }
  // The summary block is what matters; anything matching earlier in the log is
  // per-interval output, not the integrated figure.
  const idx = stderr.search(SUMMARY_RE)
  const summary = idx >= 0 ? stderr.slice(idx) : stderr

  const i = summary.match(I_RE)
  if (!i) return { ok: false, reason: 'no integrated loudness in ffmpeg output' }

  const peak = summary.match(TRUE_PEAK_RE)
  const lufs = Number.parseFloat(i[1])
  // A missing true peak is survivable: the server treats 0 dBTP as "no
  // headroom", which costs a little gain on the loudest tracks and errs
  // towards not clipping. That is the safe direction to be wrong in.
  const peakDBTP = peak ? Number.parseFloat(peak[1]) : 0

  if (!Number.isFinite(lufs)) return { ok: false, reason: 'unparseable loudness' }
  return { ok: true, lufs, peakDBTP: Number.isFinite(peakDBTP) ? peakDBTP : 0 }
}

// --- the library path ------------------------------------------------------

// Translate a server path to a local one, refusing anything that escapes the
// music root.
//
// The paths come from myTunes, which is trusted — but it reads them from a
// database that a provider's filenames reached, and this process is the one
// holding the file handle. A traversal check costs one call and removes the
// question.
export function localPath(serverPath) {
  if (!serverPath || typeof serverPath !== 'string') return null
  let rel = serverPath
  if (SERVER_MUSIC_ROOT && serverPath.startsWith(SERVER_MUSIC_ROOT)) {
    rel = serverPath.slice(SERVER_MUSIC_ROOT.length)
  }
  // Refuse a path containing a `..` segment rather than normalising it away.
  // Normalising would keep the result inside the root — `/music/../etc/passwd`
  // becomes `/music/etc/passwd` — but quietly measuring a *different* file
  // from the one asked about is worse than measuring none: it would attach a
  // real-looking gain to the wrong track. A library path never legitimately
  // contains `..`, so this can only be a bug or an attempt.
  if (rel.split(/[\\/]+/).includes('..')) return null

  const resolved = path.resolve(MUSIC_ROOT, '.' + path.posix.resolve('/', rel))
  const root = path.resolve(MUSIC_ROOT)
  if (resolved !== root && !resolved.startsWith(root + path.sep)) return null
  return resolved
}

// --- the myTunes client ----------------------------------------------------

async function api(method, pathname, body) {
  const res = await fetch(MYTUNES_URL + pathname, {
    method,
    headers: {
      'X-Worker-Key': WORKER_KEY,
      ...(body ? { 'Content-Type': 'application/json' } : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
    signal: AbortSignal.timeout(30_000),
  })
  const text = await res.text()
  if (!res.ok) {
    throw new Error(`${method} ${pathname} -> ${res.status} ${text.slice(0, 200)}`)
  }
  return text ? JSON.parse(text) : {}
}

// --- the loop --------------------------------------------------------------

async function runBatch() {
  const { pending = [], analysed = 0, total = 0 } = await api('GET', `/api/v1/loudness/pending?limit=${BATCH}`)
  if (pending.length === 0) {
    return { done: 0, full: false, analysed, total }
  }
  log('INFO', 'analysing', { files: pending.length, analysed, total })

  const results = []
  const queue = [...pending]

  // A fixed pool rather than one task per file. The library lives on a
  // spinning USB disk on the deployment host and these are sequential reads of
  // whole files; past a couple in flight the disk is the bottleneck and the
  // only thing more parallelism adds is contention with whatever is streaming.
  const workers = Array.from({ length: Math.min(CONCURRENCY, queue.length) }, async () => {
    for (;;) {
      const job = queue.shift()
      if (!job) return
      const file = localPath(job.path)
      if (!file) {
        log('WARN', 'refusing a path outside the music root', { path: job.path })
        continue
      }
      try {
        await fs.access(file)
      } catch {
        // The file went away between the scan and now. Leaving it unmeasured
        // is correct: the next library scan will drop the track.
        continue
      }
      const m = await measure(file)
      if (!m.ok) {
        log('WARN', 'could not measure a file', { path: job.path, reason: m.reason })
        continue
      }
      results.push({ path: job.path, mtime: job.mtime, lufs: m.lufs, peak_dbtp: m.peakDBTP })
    }
  })
  await Promise.all(workers)

  if (results.length > 0) {
    const out = await api('POST', '/api/v1/loudness', { results })
    log('INFO', 'reported measurements', { stored: out.stored, rejected: out.rejected })
  }
  return { done: results.length, full: pending.length >= BATCH, analysed, total }
}

async function main() {
  if (!WORKER_KEY) {
    log('ERROR', 'WORKER_KEY is required; the analyser cannot authenticate without one')
    process.exit(1)
  }
  log('INFO', 'analyser starting', {
    mytunes: MYTUNES_URL, music_root: MUSIC_ROOT, batch: BATCH, concurrency: CONCURRENCY,
  })

  let stopping = false
  for (const sig of ['SIGTERM', 'SIGINT']) {
    process.on(sig, () => {
      log('INFO', 'shutting down', { signal: sig })
      stopping = true
    })
  }

  // Backoff on failure, so a myTunes that is restarting or a key that is wrong
  // produces a slowing trickle of log lines rather than a tight loop.
  let backoff = 0
  while (!stopping) {
    let wait = IDLE_MS
    try {
      const { full } = await runBatch()
      backoff = 0
      wait = full ? BUSY_MS : IDLE_MS
    } catch (err) {
      backoff = Math.min(backoff === 0 ? 5_000 : backoff * 2, 5 * 60_000)
      wait = backoff
      log('ERROR', 'batch failed', { err: String(err && err.message ? err.message : err), retry_in_ms: wait })
    }
    if (stopping) break
    await new Promise((r) => setTimeout(r, wait))
  }
  process.exit(0)
}

// Only when run as the service. Importing this module — which the tests do, to
// exercise the ffmpeg parsing against real files — must not start the loop.
if (process.argv[1] && path.basename(process.argv[1]) === 'loudness.mjs') {
  main().catch((err) => {
    log('ERROR', 'analyser failed', { err: String(err) })
    process.exit(1)
  })
}
