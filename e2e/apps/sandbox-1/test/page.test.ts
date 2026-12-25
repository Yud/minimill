import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

test('the page has the main button', () => {
  const html = readFileSync(new URL('../index.html', import.meta.url), 'utf8')
  assert.match(html, /class="main-button"/)
})

test('the main button has a background colour', () => {
  const css = readFileSync(new URL('../style.css', import.meta.url), 'utf8')
  assert.match(css, /\.main-button\s*\{[^}]*background:/)
})
