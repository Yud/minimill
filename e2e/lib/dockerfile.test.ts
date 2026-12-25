// The e2e image holds the browsers of one Playwright version. With another
// version in package.json, no browser starts.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8')

test('the Docker image has the browsers of the installed Playwright', () => {
  const image = read('../Dockerfile').match(/mcr\.microsoft\.com\/playwright:v([\d.]+)-/)?.[1]
  const installed = JSON.parse(read('../package.json')).devDependencies['@playwright/test']
  assert.equal(image, installed)
})
