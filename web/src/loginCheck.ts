// The login check of a project's connector: the Connected badge. It asks the
// vendor, so it takes a second or two. The ones that worked are remembered
// in this browser, so the badge shows at once while the check runs again.
// A failed one is never remembered: you may have fixed it since.
import { api, type TestResult } from './api'
import { runTest } from './settings'

const key = 'minimill.logins.ok'

type Store = Pick<Storage, 'getItem' | 'setItem'>

const id = (project: string, connector: string) => `${project}/${connector}`

/** The checks still running. */
const running = new Map<string, Promise<TestResult>>()

function read(store: Store): string[] {
  try {
    const v = JSON.parse(store.getItem(key) ?? '[]')
    return Array.isArray(v) ? v : []
  } catch {
    return []
  }
}

function remember(project: string, connector: string, ok: boolean, store: Store) {
  const rest = read(store).filter((x) => x !== id(project, connector))
  try {
    store.setItem(key, JSON.stringify(ok ? [...rest, id(project, connector)] : rest))
  } catch {
    // private mode: the badge waits for the check
  }
}

/** The last check, if it worked; undefined when it failed or there was none. */
export function lastLogin(project: string, connector: string, store: Store = localStorage): TestResult | undefined {
  return read(store).includes(id(project, connector)) ? { ok: true } : undefined
}

/** Forgets the last check: the connector's settings changed. */
export function forgetLogin(project: string, connector: string, store: Store = localStorage) {
  running.delete(id(project, connector))
  remember(project, connector, false, store)
}

/** Checks the login now, and remembers whether it worked. A check that's still running is shared. */
export function checkLogin(project: string, connector: string, store: Store = localStorage): Promise<TestResult> {
  const k = id(project, connector)
  const now = running.get(k)
  if (now) return now
  const check = runTest(() => api.testConnector(project, connector)).then((r) => {
    // Forgotten meanwhile: it checked the old settings.
    if (running.get(k) === check) {
      running.delete(k)
      remember(project, connector, r.ok, store)
    }
    return r
  })
  running.set(k, check)
  return check
}
