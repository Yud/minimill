// The leak check must find a planted token, in each form it can take.
import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { deflateRawSync } from 'node:zlib'
import { findLeaks } from './leakcheck.ts'

const token = 'fake-token-0123456789abcdefghij'
const b64 = (s: string) => Buffer.from(s).toString('base64')

function scan(content: string | Buffer, tokens = [token]) {
  const dir = mkdtempSync(join(tmpdir(), 'leakcheck-'))
  try {
    mkdirSync(join(dir, 'sub'))
    writeFileSync(join(dir, 'sub', 'file.txt'), content)
    return findLeaks(dir, tokens).length
  } finally {
    rmSync(dir, { recursive: true })
  }
}

test('finds a plain token', () => assert.equal(scan(`before ${token} after`), 1))
test('finds a Basic header value, with the token at any offset', () => {
  for (const user of ['u', 'us', 'user', 'x-access-token']) {
    assert.equal(scan(`Authorization: Basic ${b64(`${user}:${token}`)}`), 1, user)
  }
})
test('finds a token inside base64 of a longer text', () => {
  for (const pad of ['', 'a', 'ab']) assert.equal(scan(b64(`${pad}${token}tail`)), 1, pad)
})
test('passes when the output holds only placeholders', () => {
  assert.equal(scan(`e2e-placeholder-github-token ${b64('x:e2e-placeholder-github-token')}`), 0)
})
test('ignores an empty token', () => assert.equal(scan('anything', ['']), 0))

/** A zip with one compressed file, its sizes only in the list at the end, as Playwright writes them. */
function zip(content: string | Buffer) {
  const data = deflateRawSync(content)
  const name = Buffer.from('a.txt')
  const local = Buffer.alloc(30)
  local.writeUInt32LE(0x04034b50, 0)
  local.writeUInt16LE(8, 8)
  local.writeUInt16LE(name.length, 26)
  const entry = Buffer.alloc(46)
  entry.writeUInt32LE(0x02014b50, 0)
  entry.writeUInt16LE(8, 10)
  entry.writeUInt32LE(data.length, 20)
  entry.writeUInt16LE(name.length, 28)
  const end = Buffer.alloc(22)
  end.writeUInt32LE(0x06054b50, 0)
  end.writeUInt16LE(1, 10)
  end.writeUInt32LE(local.length + name.length + data.length, 16)
  return Buffer.concat([local, name, data, entry, name, end])
}

test('finds a token inside a zip, and a zip in a zip', () => {
  assert.equal(zip(token).includes(token), false)
  assert.equal(scan(zip(`before ${token} after`)), 1)
  assert.equal(scan(zip(zip(token))), 1)
  assert.equal(scan(zip('e2e-placeholder-github-token')), 0)
})
test("finds a token inside the HTML report's zip", () => {
  const html = (z: Buffer) => `<template>data:application/zip;base64,${z.toString('base64')}</template>`
  assert.equal(scan(html(zip(token))), 1)
  assert.equal(scan(html(zip('nothing'))), 0)
})
test('fails on a zip it cannot read', () => {
  assert.throws(() => scan(zip(token).subarray(0, 40)), /can't read the zip/)
})
