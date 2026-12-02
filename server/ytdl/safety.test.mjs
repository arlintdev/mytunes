// Tests for the sidecar's own path checks: `node --test` in this directory.
//
// Nothing here touches the network or the filesystem. These are the checks that
// stand between a hostile video title and the user's real music library, so
// they are tested against hostile input directly rather than only through the
// Go provider that normally sanitises first.

import assert from 'node:assert/strict'
import test from 'node:test'

import { badComponent, firstError, isVideoID, resolveTarget, BadRequest } from './safety.mjs'

const ROOT = '/music'

test('isVideoID accepts only youtube ids', () => {
  const cases = [
    ['dQw4w9WgXcQ', true],
    ['_-aBcDeF123', true],
    ['', false],
    ['short', false],
    ['tooooooolongid', false],
    ['has space12', false],
    ['../../etcxx', false],
    ['dQw4w9WgXc/', false],
    [null, false],
    [undefined, false],
    [12345678901, false],
  ]
  for (const [input, want] of cases) {
    assert.equal(isVideoID(input), want, `isVideoID(${JSON.stringify(input)})`)
  }
})

test('badComponent rejects anything unusable as one path component', () => {
  const cases = [
    ['Radiohead', null],
    ['Björk', null],
    ['坂本龍一', null],
    ['Song (Live)', null],
    ['', 'empty'],
    ['.', 'traversal'],
    ['..', 'traversal'],
    ['.hidden', 'starts with a dot'],
    ['..hidden', 'starts with a dot'],
    ['Song.', 'ends with a dot'],
    [' Song', 'has edge whitespace'],
    ['Song ', 'has edge whitespace'],
    ['a/b', 'has an unsafe character'],
    ['a\\b', 'has an unsafe character'],
    ['a:b', 'has an unsafe character'],
    ['a\nb', 'has an unsafe character'],
    ['a\tb', 'has an unsafe character'],
    ['a\u0000b', 'has an unsafe character'],
    ['a\u007fb', 'has an unsafe character'],
    ['x'.repeat(201), 'too long'],
    // 200 bytes is the cap, and it is bytes: a CJK component hits it in 67
    // characters, not 200.
    ['龍'.repeat(100), 'too long'],
    [null, 'empty'],
    [42, 'empty'],
  ]
  for (const [input, want] of cases) {
    assert.equal(badComponent(input), want, `badComponent(${JSON.stringify(input)})`)
  }
})

test('resolveTarget keeps everything inside the music root', () => {
  const ok = resolveTarget(ROOT, 'Radiohead/Nude', 'Nude')
  assert.equal(ok.absDir, '/music/Radiohead/Nude')
  assert.equal(ok.absPath, '/music/Radiohead/Nude/Nude')

  assert.equal(resolveTarget(ROOT, 'Radiohead', 'Nude').absDir, '/music/Radiohead')
})

test('resolveTarget refuses to write outside the music root', () => {
  const hostile = [
    ['..', 'Nude'],
    ['../etc', 'passwd'],
    ['Radiohead/../../etc', 'passwd'],
    ['/etc', 'passwd'],
    ['Radiohead/./Nude', 'Nude'],
    ['', 'Nude'],
    ['Radiohead/Nude', '../../../etc/passwd'],
    ['Radiohead/Nude', '/etc/passwd'],
    ['Radiohead/Nude', '..'],
    ['Radiohead/Nude', ''],
    ['Radiohead/Nude', '.hidden'],
    ['.hidden/Nude', 'Nude'],
    ['Radiohead/Nude/Deeper/Still', 'Nude'],
    ['Radiohead\u0000/Nude', 'Nude'],
    ['Radiohead/Nude', 'Nude\u0000.opus'],
    ['Radiohead/Nude', 'Nude\n.opus'],
  ]
  for (const [dir, filename] of hostile) {
    assert.throws(
      () => resolveTarget(ROOT, dir, filename),
      BadRequest,
      `resolveTarget(${JSON.stringify(dir)}, ${JSON.stringify(filename)}) should be refused`,
    )
  }
})

test("firstError picks yt-dlp's own message", () => {
  assert.equal(
    firstError('[youtube] Extracting URL\nERROR: [youtube] abc: Video unavailable\n'),
    '[youtube] abc: Video unavailable',
  )
  assert.equal(
    firstError("ERROR: Private video. Sign in if you've been granted access"),
    "Private video. Sign in if you've been granted access",
  )
  // No ERROR line: the last line of output is better than nothing.
  assert.equal(firstError('something went sideways\n'), 'something went sideways')
  assert.equal(firstError(''), '')
  assert.equal(firstError(undefined), '')
})
