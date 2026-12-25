// When the GUI shows first-run setup: until Minimill is ready (a project,
// and a default runtime that can start), unless you skipped it in this
// browser session.
import type { Setup } from './api'

const key = 'minimill.setup-skipped'

export function skipSetup() {
  sessionStorage.setItem(key, '1')
}

export function setupSkipped(): boolean {
  return sessionStorage.getItem(key) === '1'
}

/** Whether to send you to /setup from path. */
export function shouldShowSetup(setup: Setup, path: string, skipped: boolean): boolean {
  return !setup.ready && !skipped && path !== '/setup' && path !== '/settings'
}
