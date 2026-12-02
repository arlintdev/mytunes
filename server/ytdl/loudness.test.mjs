// Tests for the loudness analyser.
//
// The measurement tests run real ffmpeg against real files, generated here
// with known loudness. That is deliberate: the thing most likely to break is
// the parsing of ffmpeg's summary output, and a test with a canned string
// would keep passing after an ffmpeg upgrade changed the format — which is
// exactly the failure worth catching, because the analyser would then report
// nothing and every track would quietly lose its gain.
//
// They skip rather than fail when ffmpeg is absent, so the suite still runs on
// a machine without it.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import fs from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import { after, before, describe, it } from 'node:test'

process.env.MUSIC_ROOT ??= '/music'
process.env.SERVER_MUSIC_ROOT ??= '/music'
process.env.WORKER_KEY ??= 'test'

const { measure, localPath } = await import('./loudness.mjs')

const hasFFmpeg = spawnSync('ffmpeg', ['-version'], { stdio: 'ignore' }).status === 0

describe('localPath', () => {
  it('maps a path under the server music root', () => {
    assert.equal(localPath('/music/Artist/Album/01.m4a'), '/music/Artist/Album/01.m4a')
  })

  it('refuses a traversal instead of normalising it', () => {
    // Normalising would keep it inside the root but point at a different file,
    // and a gain attached to the wrong track is worse than no gain.
    assert.equal(localPath('/music/../etc/passwd'), null)
    assert.equal(localPath('/music/a/../../../etc/passwd'), null)
    assert.equal(localPath('/music/a/../b.m4a'), null)
  })

  it('refuses empty and non-string input', () => {
    assert.equal(localPath(''), null)
    assert.equal(localPath(null), null)
    assert.equal(localPath(undefined), null)
    assert.equal(localPath(42), null)
  })
})

describe('measure', { skip: hasFFmpeg ? false : 'ffmpeg is not installed' }, () => {
  let dir

  before(async () => {
    dir = await fs.mkdtemp(path.join(os.tmpdir(), 'mytunes-loudness-'))
    const make = (name, filters) => {
      const args = [
        '-y', '-hide_banner', '-loglevel', 'error',
        '-f', 'lavfi', '-i', 'sine=frequency=440:duration=5',
      ]
      if (filters) args.push('-filter:a', filters)
      args.push('-c:a', 'aac', path.join(dir, name))
      const r = spawnSync('ffmpeg', args, { stdio: 'ignore' })
      assert.equal(r.status, 0, `generating ${name}`)
    }
    make('reference.m4a', null)
    make('quiet.m4a', 'volume=-20dB')
  })

  after(async () => {
    if (dir) await fs.rm(dir, { recursive: true, force: true })
  })

  it('reports integrated loudness and true peak', async () => {
    const m = await measure(path.join(dir, 'reference.m4a'))
    assert.equal(m.ok, true, m.reason)
    assert.ok(Number.isFinite(m.lufs), 'lufs is a number')
    assert.ok(Number.isFinite(m.peakDBTP), 'peak is a number')
    // A 440 Hz sine at full scale sits around -22 LUFS. The window is wide
    // because the exact figure depends on the AAC encoder, and the point is
    // that a real measurement came back rather than a parse artefact.
    assert.ok(m.lufs > -30 && m.lufs < -15, `lufs ${m.lufs} is in the expected range`)
    assert.ok(m.peakDBTP < 1, `peak ${m.peakDBTP} is at or below full scale`)
  })

  it('measures a 20 dB attenuation as 20 dB quieter', async () => {
    // The relationship is what matters: an absolute figure could be wrong in
    // the same direction for both files and still pass, whereas the difference
    // only holds if the numbers are really being read off the audio.
    const loud = await measure(path.join(dir, 'reference.m4a'))
    const quiet = await measure(path.join(dir, 'quiet.m4a'))
    assert.equal(loud.ok, true)
    assert.equal(quiet.ok, true)
    const delta = loud.lufs - quiet.lufs
    assert.ok(Math.abs(delta - 20) < 1, `delta ${delta} should be about 20 LU`)
  })

  it('fails rather than throwing on a missing file', async () => {
    const m = await measure(path.join(dir, 'does-not-exist.m4a'))
    assert.equal(m.ok, false)
    assert.ok(m.reason, 'a reason is given')
  })

  it('fails on a file that is not audio', async () => {
    const junk = path.join(dir, 'junk.m4a')
    await fs.writeFile(junk, 'this is not an audio file')
    const m = await measure(junk)
    assert.equal(m.ok, false)
  })
})
