// The preview's seed (e2e/seed/seed.yaml): projects, settings, workflows
// and runs, applied to a running Minimill through its API.
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { parse } from 'yaml'
import { localApp } from './apps.ts'
import type { Live } from './live.ts'

export const seedDir = new URL('../seed/', import.meta.url).pathname

export type Seed = {
  env?: Record<string, string>
  projects: { name: string; app: string; files?: string }[]
  settings?: string
  builtinWorkflows?: string[]
  workflows?: { name: string; files: Record<string, string> }[]
  runs?: {
    name: string
    project: string
    workflow: string
    inputs?: Record<string, unknown>
    work_item?: string
    answer?: string
    expect: 'succeeded' | 'failed' | 'waiting' | 'waiting_for_events' | 'running'
  }[]
  /** The runs `make preview` keeps starting (live.ts). */
  live?: Live
}

export function readSeed(file = join(seedDir, 'seed.yaml')): Seed {
  return parse(readFileSync(file, 'utf8')) as Seed
}

export type API = <T>(method: string, path: string, body?: unknown) => Promise<T>

export function client(url: string, token: string): API {
  return async (method, path, body) => {
    const r = await fetch(url + path, {
      method,
      headers: { Authorization: `Bearer ${token}`, ...(body === undefined ? {} : { 'Content-Type': 'application/json' }) },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
    const text = await r.text()
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${text}`)
    return (text ? JSON.parse(text) : undefined) as never
  }
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

/** Calls check every half second until it returns a value, or fails after timeout. */
async function until<T>(what: string, timeout: number, check: () => Promise<T | undefined>): Promise<T> {
  const deadline = Date.now() + timeout
  for (;;) {
    const v = await check()
    if (v !== undefined) return v
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}`)
    await sleep(500)
  }
}

type Run = { status: string; error?: string }
type Item = { id: number; status: string }
const ended = ['succeeded', 'failed', 'aborted', 'cancelled']

/**
 * Applies seed to the Minimill at url: puts each project's checkout in
 * workDir and adds it, imports the settings, saves the workflows in each
 * project, then starts the runs one at a time and waits for each to reach
 * its expected state. log gets a line per thing done. Returns the
 * projects' ids by name.
 */
export async function loadSeed(seed: Seed, d: { url: string; token: string }, workDir: string, log: (s: string) => void): Promise<Record<string, string>> {
  const api = client(d.url, d.token)
  const ids: Record<string, string> = {}
  for (const p of seed.projects) {
    const dir = join(workDir, p.name)
    localApp(workDir, p.app, dir, p.files ? { from: join(seedDir, p.files), to: 'seed' } : undefined)
    const added = await api<{ id: string }>('POST', '/api/projects', { path: dir, name: p.name })
    ids[p.name] = added.id
    if (seed.settings) {
      // Adding a project may already write its settings: replace them.
      const { hash } = await api<{ hash: string }>('GET', `/api/projects/${added.id}/settings`)
      await api('POST', `/api/projects/${added.id}/settings/import`, { yaml: seed.settings, hash })
    }
    for (const name of seed.builtinWorkflows ?? []) {
      const request = { source: 'builtin', kind: 'workflow', name }
      const path = `/api/projects/${added.id}/imports`
      const { items } = await api<{ items: { kind: string; name: string; target: string; source_hash: string }[] }>(
        'POST', `${path}/preview`, request,
      )
      await api('POST', path, {
        ...request,
        targets: Object.fromEntries(items.map((item) => [`${item.kind}:${item.name}`, item.target])),
        source_hashes: Object.fromEntries(items.map((item) => [`${item.kind}:${item.name}`, item.source_hash])),
      })
    }
    for (const w of seed.workflows ?? []) {
      const files = Object.entries(w.files).map(([path, content]) => ({ path, content }))
      await api('PUT', `/api/projects/${added.id}/workflows/${w.name}`, { origin: 'project', files })
    }
    log(`project ${p.name}`)
  }
  for (const r of seed.runs ?? []) {
    const project = ids[r.project]
    if (!project) throw new Error(`run "${r.name}": no project ${r.project} in the seed`)
    const { id } = await api<{ id: string }>('POST', '/api/runs', { project, workflow: r.workflow, inputs: r.inputs, work_item: r.work_item })
    const openItem = () =>
      until(`run "${r.name}" to ask`, 60_000, async () => {
        const items = await api<Item[]>('GET', `/api/inbox?run=${id}&status=open`)
        if (items[0]) return items[0]
        const { run } = await api<{ run: Run }>('GET', `/api/runs/${id}`)
        if (ended.includes(run.status)) throw new Error(`run "${r.name}" ended ${run.status} before asking: ${run.error ?? ''}`)
      })
    if (r.answer) {
      const item = await openItem()
      await api('POST', `/api/inbox/${item.id}/answer`, { text: r.answer })
    }
    if (r.expect === 'waiting') {
      await openItem()
    } else if (r.expect === 'waiting_for_events') {
      await until(`run "${r.name}" to wait for events`, 60_000, async () => {
        const run = (await api<(Run & { id: string; route_wait?: unknown })[]>('GET', '/api/runs?limit=200')).find((x) => x.id === id)
        if (run && ended.includes(run.status)) throw new Error(`run "${r.name}" ended ${run.status} before waiting: ${run.error ?? ''}`)
        return run?.route_wait ? run : undefined
      })
    } else if (r.expect === 'running') {
      await until(`run "${r.name}" to start`, 60_000, async () => {
        const { run } = await api<{ run: Run }>('GET', `/api/runs/${id}`)
        if (ended.includes(run.status)) throw new Error(`run "${r.name}" already ended ${run.status}`)
        return run.status === 'running' ? run : undefined
      })
    } else {
      const run = await until(`run "${r.name}" to end`, 120_000, async () => {
        const { run } = await api<{ run: Run }>('GET', `/api/runs/${id}`)
        return ended.includes(run.status) ? run : undefined
      })
      if (run.status !== r.expect) throw new Error(`run "${r.name}" ended ${run.status}, not ${r.expect}: ${run.error ?? ''}`)
    }
    log(`run ${r.name}: ${id}`)
  }
  return ids
}
