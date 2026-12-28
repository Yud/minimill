// `make preview` must never run in your real home (node --test, from make ci).
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { homedir, tmpdir } from 'node:os'
import { join } from 'node:path'
import { withPreview } from '../preview.ts'
import { checkFolder } from './preview.ts'

const repo = new URL('../../', import.meta.url).pathname

test('checkFolder refuses your real home and ~/.minimill', () => {
  assert.throws(() => checkFolder(homedir()), /your real home/)
  assert.throws(() => checkFolder(homedir() + '/'), /your real home/)
  assert.throws(() => checkFolder(join(homedir(), '.minimill', 'preview')), /inside your real ~\/\.minimill/)
})

test('checkFolder takes a fresh folder, not one with files', () => {
  const dir = mkdtempSync(join(tmpdir(), 'preview-test-'))
  try {
    checkFolder(dir)
    checkFolder(join(dir, 'new'))
    writeFileSync(join(dir, 'x'), '')
    assert.throws(() => checkFolder(dir), /isn't empty/)
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})

test('withPreview preserves files added after its initial folder check', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'preview-test-'))
  try {
    const preview = withPreview(dir, async () => assert.fail('started in a nonempty folder'))
    // The preview yields while importing the seed loader.
    const keep = join(dir, 'keep')
    writeFileSync(keep, '')
    await assert.rejects(preview, /isn't empty/)
    assert.equal(existsSync(keep), true)
    assert.equal(existsSync(join(dir, '.preview')), false)
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})

// The real command, run with HOME set to an empty temp folder so that it
// is "your real home" here: make preview must refuse it before building
// or writing anything.
test('make preview refuses a real home', () => {
  const home = mkdtempSync(join(tmpdir(), 'preview-home-'))
  try {
    const r = spawnSync('make', ['--no-print-directory', 'preview', `DIR=${home}`], {
      cwd: repo,
      env: { ...process.env, HOME: home },
      encoding: 'utf8',
      timeout: 30_000,
    })
    assert.notEqual(r.status, 0)
    assert.match(r.stderr, /is your real home/)
    assert.doesNotMatch(r.stdout, /go build/)
    assert.equal(existsSync(join(home, '.preview')), false)
    assert.equal(existsSync(join(home, '.minimill')), false)
  } finally {
    rmSync(home, { recursive: true, force: true })
  }
})

test('preview-stop refuses a folder that isn\'t a preview', () => {
  const dir = mkdtempSync(join(tmpdir(), 'preview-test-'))
  try {
    mkdirSync(join(dir, 'keep'))
    const r = spawnSync('node', ['e2e/preview.ts', 'stop', dir], { cwd: repo, encoding: 'utf8', timeout: 30_000 })
    assert.notEqual(r.status, 0)
    assert.match(r.stderr, /isn't a preview's folder/)
    assert.equal(existsSync(join(dir, 'keep')), true)
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})
