// The live loop of `make preview`: keeps runs going, so Home always has
// steps that change, a question, a failure and a queued run to look at.
// The runs are in e2e/seed/seed.yaml, under `live`.
import type { API } from './seed.ts'

export type LiveRun = {
  project: string
  workflow: string
  inputs?: Record<string, unknown>
  /** Runs on one work item go one at a time: a second one is queued. */
  work_item?: string
  /** The choice given to the run's question if you don't answer it first. */
  answer?: string
}

export type Live = {
  /** How many agents may run at once in the preview. */
  agents: number
  /** Seconds a question stays open before the loop answers it. */
  answer_after: number
  /** Seconds between a run's end and the next run in its lane. */
  pause: number
  /** The loop pauses after starting this many runs. */
  max_runs: number
  /** Each lane has one run at a time: it goes through its list, again and again. */
  lanes: LiveRun[][]
}

type Item = { id: number; kind: string; status: string }

export type LiveOptions = {
  /** Project ids by name. */
  ids: Record<string, string>
  log: (message: string) => void
  /** Ends the loop. */
  signal: AbortSignal
  /** Waits; a fake in tests. */
  sleep?: (seconds: number) => Promise<void>
  /** Called when max_runs is reached: the loop goes on when it resolves. */
  more: () => Promise<void>
}

const ended = ['succeeded', 'failed', 'aborted', 'cancelled']

/** Runs every lane until signal aborts. You can answer, cancel or dismiss anything meanwhile. */
export async function runLive(live: Live, api: API, o: LiveOptions): Promise<void> {
  const sleep = o.sleep ?? ((s) => pause(s, o.signal))
  let started = 0
  let waiting: Promise<void> | undefined

  /** Waits at the limit; the lanes share one wait. */
  async function allowed() {
    while (started >= live.max_runs && !o.signal.aborted) {
      waiting ??= o.more().then(() => {
        started = 0
        waiting = undefined
      })
      await waiting
    }
    started++
  }

  const openItems = (run: string) => api<Item[]>('GET', `/api/inbox?run=${run}&status=open`)

  async function follow(r: LiveRun, id: string) {
    for (let asked = 0; !o.signal.aborted; ) {
      const { run } = await api<{ run: { status: string } }>('GET', `/api/runs/${id}`)
      if (ended.includes(run.status)) return
      const question = r.answer && (await openItems(id)).find((i) => i.kind === 'question' || i.kind === 'decision')
      if (!question) asked = 0
      else if (asked++ >= live.answer_after) {
        // You may answer at the same moment: then this one is refused.
        await api('POST', `/api/inbox/${question.id}/answer`, { choice: r.answer }).catch(() => {})
        asked = 0
      }
      await sleep(1)
    }
  }

  async function lane(runs: LiveRun[], index: number) {
    await sleep(index * 5) // so the lanes don't change step together
    let last = ''
    for (let i = 0; !o.signal.aborted; i++) {
      const r = runs[i % runs.length]!
      try {
        await allowed()
        if (o.signal.aborted) return
        // The lane's last failure goes, or failures would fill Notifications.
        if (last) {
          for (const item of await openItems(last)) await api('POST', `/api/inbox/${item.id}/dismiss`).catch(() => {})
        }
        const { id } = await api<{ id: string }>('POST', '/api/runs', {
          project: o.ids[r.project], workflow: r.workflow, inputs: r.inputs, work_item: r.work_item,
        })
        last = id
        await follow(r, id)
      } catch (e) {
        if (o.signal.aborted) return
        o.log(`live loop: ${(e as Error).message}`)
      }
      await sleep(live.pause)
    }
  }

  await Promise.all(live.lanes.map(lane))
}

/** Waits, or returns at once when signal aborts. */
function pause(seconds: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) return resolve()
    const done = () => {
      clearTimeout(timer)
      signal.removeEventListener('abort', done)
      resolve()
    }
    const timer = setTimeout(done, seconds * 1000)
    signal.addEventListener('abort', done)
  })
}
