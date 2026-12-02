// The checks this sidecar makes on anything it is asked to write.
//
// The Go provider sanitises titles into path components before it ever calls
// here, and this file checks them again. That is not belt-and-braces for its
// own sake: this process holds the only read-write mount of the user's real
// music library, and a trust boundary where only one side validates is not a
// boundary. A video title can contain `/`, `..`, newlines, NULs and control
// characters, and all of it arrives as JSON over HTTP.
//
// Kept separate from server.mjs so it can be tested on its own: `node --test`.

import path from 'node:path'

export class BadRequest extends Error {}

/** YouTube ids are exactly 11 characters of base64url. */
export const isVideoID = (s) => typeof s === 'string' && /^[A-Za-z0-9_-]{11}$/.test(s)

export const videoURL = (id) => `https://www.youtube.com/watch?v=${id}`

const UNSAFE_COMPONENT = /[/\\:*?"<>|\u0000-\u001f\u007f]/

/**
 * Why `name` is not usable as one path component, or null when it is.
 *
 * A leading dot matters as much as a traversal here: the myTunes scanner skips
 * dot-directories, so a download filed under one would land on disk and never
 * be seen.
 */
export function badComponent(name) {
  if (typeof name !== 'string' || name.length === 0) return 'empty'
  if (Buffer.byteLength(name) > 200) return 'too long'
  if (name === '.' || name === '..') return 'traversal'
  if (name.startsWith('.')) return 'starts with a dot'
  if (name !== name.trim()) return 'has edge whitespace'
  if (name.endsWith('.')) return 'ends with a dot'
  if (UNSAFE_COMPONENT.test(name)) return 'has an unsafe character'
  return null
}

/**
 * Resolve `dir` (one to three `/`-separated components) and `filename` against
 * musicRoot, throwing BadRequest for anything that could land outside it.
 */
export function resolveTarget(musicRoot, dir, filename) {
  if (typeof dir !== 'string' || dir === '') throw new BadRequest('dir is required')
  const components = dir.split('/')
  if (components.length > 3) {
    throw new BadRequest(`dir must have one to three components, got ${components.length}`)
  }
  for (const c of components) {
    const why = badComponent(c)
    if (why) throw new BadRequest(`dir component ${JSON.stringify(c)} is ${why}`)
  }
  const why = badComponent(filename)
  if (why) throw new BadRequest(`filename ${JSON.stringify(filename)} is ${why}`)

  const root = path.resolve(musicRoot)
  const absDir = path.resolve(root, ...components)
  // The last line of defence: whatever the components were, the result has to
  // be inside the music root.
  if (absDir !== root && !absDir.startsWith(root + path.sep)) {
    throw new BadRequest('that path would escape the music root')
  }
  return { absDir, absPath: path.join(absDir, filename) }
}

/**
 * yt-dlp's first "ERROR:" line, which is the only part of its output worth
 * showing a user: "Video unavailable", "Private video", "Sign in to confirm
 * your age". An exit code tells them nothing.
 */
export function firstError(stderr) {
  const text = String(stderr ?? '')
  const line = text.split('\n').find((l) => l.trim().startsWith('ERROR')) ?? text.trim().split('\n').pop()
  return (line ?? '').replace(/^ERROR:\s*/, '').trim()
}

// inFlight finds a job already downloading this video to this place.
//
// A second request for the same video and destination while the first is
// still running gets the first job back rather than a second download. Two
// downloads of one video into one folder is how the library ended up with
// "Song.m4a" and "Song [id].m4a" side by side: both finished, and place() —
// correctly refusing to overwrite — filed the second under its id. myTunes no
// longer submits a request twice, but this is the layer that makes the next
// such bug, in whatever client, cost nothing.
export function inFlight(jobsMap, spec) {
  for (const job of jobsMap.values()) {
    if (job.cancelled) continue
    if (job.state === 'done' || job.state === 'failed' || job.state === 'cancelled') continue
    if (job.spec.video_id === spec.video_id && job.spec.dir === spec.dir &&
        job.spec.filename === spec.filename) {
      return job
    }
  }
  return null
}
