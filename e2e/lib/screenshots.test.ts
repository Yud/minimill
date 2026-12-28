import assert from 'node:assert/strict'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { parseList, writeResults, writeUnique, type Result } from './screenshots.ts'

const entry = { title: 'Import', path: '/workflows?project=sandbox-1', steps: [] }
const button = { role: 'button', name: 'Import' }
const label = { label: 'Save as' }

test('accepts all four actions and both kinds of target', () => {
  const valid = { ...entry, steps: [
    { action: 'click', target: button },
    { action: 'wait', target: { role: 'dialog', name: 'Import workflow' } },
    { action: 'fill', target: label, value: '' },
    { action: 'select', target: { role: 'combobox', name: 'Source' }, value: 'Built-in' },
  ] }
  assert.deepEqual(parseList(JSON.stringify([entry, valid])), [entry, valid])
})

test('validates every screenshot before running any', () => {
  for (const path of ['https://localhost/?project=x', '//localhost/?project=x',
    '/\\remote.test/?project=x', '/workflows', '/?project=', '/?project=x&token=y']) {
    assert.throws(() => parseList(JSON.stringify([entry, { ...entry, path }])), /Screenshot 2: path/)
  }
  assert.throws(() => parseList('{'), /valid JSON/)
  assert.throws(() => parseList('[]'), /non-empty array/)
})

test('rejects unknown actions, selectors, malformed targets and values', () => {
  for (const step of [
    { action: 'evaluate', target: button },
    { action: 'click', target: { selector: 'button' } },
    { action: 'click', target: { ...button, label: 'Import' } },
    { action: 'click', target: { ...button, role: 'fake' } },
    { action: 'wait', target: button, ms: 500 },
    { action: 'fill', target: label },
    { action: 'select', target: label, value: 1 },
  ]) {
    assert.throws(() => parseList(JSON.stringify([{ ...entry, steps: [step] }])), /Screenshot 1: step 1/)
  }
})

test('writes results for successes and failures and preserves previous files', () => {
  const dir = mkdtempSync(join(tmpdir(), 'screenshot-results-'))
  try {
    const first = writeUnique(dir, '../Import!', 'png', 'first')
    const second = writeUnique(dir, 'Import', 'png', 'second')
    assert.equal(first, 'import.png')
    assert.equal(second, 'import-2.png')
    assert.equal(readFileSync(join(dir, first), 'utf8'), 'first')
    const results: Result[] = [
      { title: 'Import', status: 'passed', file: second },
      { title: 'Missing button', status: 'failed', error: 'Could not click button', controls: ['button "Import"'] },
    ]
    const report = writeResults(dir, results)
    assert.equal(report, 'results.json')
    assert.equal(writeResults(dir, []), 'results-2.json')
    assert.deepEqual(JSON.parse(readFileSync(join(dir, report), 'utf8')), results)
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})
