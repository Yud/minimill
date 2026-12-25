// Per-stage timeouts and the run tag. The timeouts start
// generous; tighten them once runs give real numbers.
import { randomBytes } from 'node:crypto'

export const timeouts = {
  start: 45_000,
  setup: 90_000,
  projects: 45_000,
  tracker: 120_000,
  run: 300_000,
  result: 60_000,
  /** CI's tests, then the Cloudflare preview upload. */
  preview: 300_000,
} as const

/** Put on everything a run creates in outside services, so cleanup finds it. */
export const runTag = `e2e-${new Date().toISOString().replace(/[-:]/g, '').slice(0, 15)}-${randomBytes(3).toString('hex')}`
export const runTagPattern = /\[e2e-\d{8}T\d{6}-[0-9a-f]{6}\]/

/** What's left from runs that crashed before cleaning up is deleted after a day. */
export const leftoverAge = 24 * 60 * 60 * 1000
