import { test } from 'node:test'
import assert from 'node:assert/strict'
import { next } from '../counter.js'

test('a press adds one', () => {
  assert.equal(next(0), 1)
  assert.equal(next(41), 42)
})

test('a step can be larger', () => {
  assert.equal(next(1, 5), 6)
})
