// The preview's live loop, against a fake API (node --test, from make ci).
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { runLive, type Live } from './live.ts'
import { readSeed, type API } from './seed.ts'

const live: Live = { agents: 4, answer_after: 3, pause: 1, max_runs: 2, lanes: [[{ project: 'app', workflow: 'task', answer: 'Yes' }]] }

/** A Minimill whose runs end as `end` says, after its question is answered. */
function fake(end: string, asks: boolean) {
  const calls: string[] = []
  const answered = new Set<string>()
  let runs = 0
  const api = (async (method: string, path: string, body?: unknown) => {
    if (method === 'POST') calls.push(`${path} ${JSON.stringify(body) ?? ''}`.trim())
    if (path === '/api/runs') return { id: String(++runs) }
    const answer = /^\/api\/inbox\/(\d+)\/answer$/.exec(path)
    if (answer) answered.add(answer[1]!)
    const inbox = /^\/api\/inbox\?run=(\d+)/.exec(path)
    if (inbox) {
      const open = asks && !answered.has(inbox[1]!)
      return open ? [{ id: Number(inbox[1]), kind: 'question', status: 'open' }] : end === 'failed' ? [{ id: 90, kind: 'failed', status: 'open' }] : []
    }
    const run = /^\/api\/runs\/(\d+)$/.exec(path)
    if (run) return { run: { status: asks && !answered.has(run[1]!) ? 'waiting' : end } }
  }) as API
  return { api, calls }
}

async function loop(f: ReturnType<typeof fake>) {
  const stop = new AbortController()
  const logs: string[] = []
  let slept = 0
  await runLive(live, f.api, {
    ids: { app: 'prj_1' },
    log: (s) => logs.push(s),
    signal: stop.signal,
    sleep: async (s) => void (slept += s),
    more: async () => stop.abort(),
  })
  assert.deepEqual(logs, [])
  return slept
}

test('answers a question left open, and stops at max_runs', async () => {
  const f = fake('succeeded', true)
  const slept = await loop(f)
  const start = '/api/runs {"project":"prj_1","workflow":"task"}'
  assert.deepEqual(f.calls, [start, '/api/inbox/1/answer {"choice":"Yes"}', start, '/api/inbox/2/answer {"choice":"Yes"}'])
  assert.ok(slept >= 2 * live.answer_after)
})

test("dismisses a lane's last failure before the next run", async () => {
  const f = fake('failed', false)
  await loop(f)
  assert.deepEqual(f.calls.map((c) => c.split(' ')[0]), ['/api/runs', '/api/inbox/90/dismiss', '/api/runs'])
})

test('the seed names projects and workflows that exist', () => {
  const seed = readSeed()
  const projects = seed.projects.map((p) => p.name)
  const workflows = seed.workflows!.map((w) => w.name)
  for (const r of seed.live!.lanes.flat()) {
    assert.ok(projects.includes(r.project), r.project)
    assert.ok(workflows.includes(r.workflow), r.workflow)
  }
})
