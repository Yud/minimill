import { describe, expect, it } from 'vitest'
import type { Setup } from './api'
import { shouldShowSetup } from './setup'

const notReady: Setup = { runtimes: [{ name: 'claude-code', error: "isn't installed" }], runtime: 'claude-code', projects: 0, ready: false }
const ready: Setup = { runtimes: [{ name: 'claude-code' }], runtime: 'claude-code', projects: 1, ready: true }

describe('first-run setup', () => {
  it('shows until Minimill is ready', () => {
    expect(shouldShowSetup(notReady, '/', false)).toBe(true)
    expect(shouldShowSetup(notReady, '/runs/x', false)).toBe(true)
    expect(shouldShowSetup(ready, '/', false)).toBe(false)
  })
  it('stays away once skipped, and from setup and settings', () => {
    expect(shouldShowSetup(notReady, '/', true)).toBe(false)
    expect(shouldShowSetup(notReady, '/setup', false)).toBe(false)
    expect(shouldShowSetup(notReady, '/settings', false)).toBe(false)
  })
})
