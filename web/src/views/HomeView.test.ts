import { flushPromises, mount } from '@vue/test-utils'
import { TooltipProvider } from 'reka-ui'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { h } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import HomeView from './HomeView.vue'

vi.mock('../live', () => ({
  useLive: (load: () => Promise<number>) => {
    void load()
    return { error: undefined, reload: load }
  },
}))

let posted: string[]
beforeEach(() => {
  posted = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === 'POST') {
        posted.push(url)
        return new Response(null, { status: 204 })
      }
      if (url.startsWith('/api/inbox')) {
        return Response.json([{ id: 5, run: 'r1', kind: 'notice', title: 'Report ready', status: 'open', created_at: '2026-12-02T10:00:00Z' }])
      }
      return Response.json([])
    }),
  )
})
afterEach(() => vi.unstubAllGlobals())

async function home() {
  const page = { template: '<div />' }
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: page }, { path: '/:rest(.*)', component: page }] })
  await router.push('/')
  const w = mount({ render: () => h(TooltipProvider, () => h(HomeView)) }, { global: { plugins: [router] } })
  await flushPromises()
  const button = (text: string) => w.findAll('button').find((b) => b.text() === text || b.attributes('aria-label')?.startsWith(`${text}: `))!
  return { w, router, button }
}

it("does nothing when you click a notice's row", async () => {
  const { w, router } = await home()
  await w.find('.item').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.path).toBe('/')
  expect(posted).toEqual([])
  expect(w.text()).toContain('Report ready')
})

it('opens a question only from its Answer button', async () => {
  vi.stubGlobal('fetch', async (url: string) => Response.json(url.startsWith('/api/inbox')
    ? [{ id: 8, run: 'r2', kind: 'question', title: 'Reset the counter?', status: 'open' }]
    : []))
  const { w, router, button } = await home()
  const row = w.get('.item')
  expect(row.classes()).not.toContain('row-link')
  await row.trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/')
  await button('Answer').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/runs/r2#inbox-8')
})

it('opens the run from a notice', async () => {
  const { router, button } = await home()
  await button('Open run').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/runs/r1#inbox-5')
})

it("shows a notice's link in its row, and still opens the run", async () => {
  vi.stubGlobal('fetch', async (url: string) => Response.json(url.startsWith('/api/inbox')
    ? [{ id: 9, run: 'r1', kind: 'notice', title: 'Report ready', status: 'open', body: { link: 'https://example.com/report' } }]
    : []))
  const { w, router, button } = await home()
  const link = w.get('.card.you .item a')
  expect(link.text()).toBe('example.com/report')
  expect(link.attributes('href')).toBe('https://example.com/report')
  await button('Open run').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/runs/r1#inbox-9')
})

it('removes the notice with Dismiss, and stays on Home', async () => {
  const { w, router, button } = await home()
  await button('Dismiss').trigger('click')
  await flushPromises()
  expect(posted).toEqual(['/api/inbox/5/dismiss'])
  expect(w.text()).not.toContain('Report ready')
  expect(router.currentRoute.value.path).toBe('/')
})

it('folds the problems of a workflow an update broke', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) =>
      Response.json(
        url.startsWith('/api/workflow-notices')
          ? [{ project: 'app', id: 'wf_a', name: 'ship', problem: 'ship/workflow.yaml:3: no workflow kid\nship/workflow.yaml:5: no agent dev', created_at: '2026-12-02T10:00:00Z' }]
          : url.startsWith('/api/projects')
            ? [{ id: 'prj_a', name: 'app', path: '/work/app' }]
            : [],
      ),
    ),
  )
  const { w, router, button } = await home()
  expect(w.text()).toContain('ship no longer loads')
  expect(w.text()).not.toContain('no workflow kid')
  await button('2 problems').trigger('click')
  expect(w.text()).toContain('no workflow kid')
  await button('Ask Minimill to fix it').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.query).toEqual({ project: 'prj_a', name: 'ship' })
})

it('shows the runs done in the last 24 hours 25 at a time', async () => {
  const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()
  const runs = Array.from({ length: 30 }, (_, i) => ({ id: `r${i + 1}`, title: `Run ${i + 1}`, workflow: 'ship', project: 'prj_a', status: 'succeeded', created_at: ago(i + 2), ended_at: ago(i + 1) }))
  vi.stubGlobal('fetch', vi.fn(async (url: string) => Response.json(url.startsWith('/api/runs') ? runs : [])))
  const { w, router } = await home()
  expect(w.findAll('table.done tbody tr')).toHaveLength(25)
  expect(w.text()).toContain('1–25 of 30')
  await w.findAll('button').find((b) => b.attributes('aria-label') === 'Next page')!.trigger('click')
  await flushPromises()
  expect(w.findAll('table.done tbody tr')).toHaveLength(5)
  expect(router.currentRoute.value.query).toEqual({ page: '2' })
})

it('shows what a queued run waits for, and opens it only from Open run', async () => {
  vi.stubGlobal('fetch', async (url: string) => Response.json(url.startsWith('/api/runs')
    ? [{ id: 'r3', project: 'p1', workflow: 'fix-ci', status: 'queued', inputs: { title: 'Fix the title' }, waiting_for: { run: 'r2', workflow: 'ticket-to-pr', status: 'running' } }]
    : []))
  const { w, router } = await home()
  const row = w.get('.card.queued .item')
  expect(row.get('.badge').text()).toBe('Queued')
  expect(row.text()).toContain('Waits for ticket-to-pr (running) on the same work item')
  await row.trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.path).toBe('/')
  const open = row.get('a.queued-action')
  expect(open.attributes('aria-label')).toBe('Open run: Fix the title')
  await open.trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.path).toBe('/runs/r3')
})

it('shows a run waiting for events, with Continue anyway only for an agent\'s wait', async () => {
  const wait = { step: 4, work_item: '', events: [], since: '2026-12-02T10:00:00Z' }
  vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
    if (init?.method === 'POST') {
      posted.push(url)
      return new Response(null, { status: 204 })
    }
    return Response.json(url.startsWith('/api/runs')
      ? [
          { id: 'r4', project: 'p1', workflow: 'ticket-to-pr', status: 'waiting', inputs: { ticket: 'APP-1' }, route_wait: { ...wait, reason: 'Waiting for APP-2: Add a login page' } },
          { id: 'r5', project: 'p1', workflow: 'ticket-to-pr', status: 'waiting', inputs: { ticket: 'APP-3' }, route_wait: { ...wait, since: '2026-12-01T10:00:00Z', events: ['code_host.pr.merged'] } },
        ]
      : [])
  })
  const { w, router } = await home()
  const [agent, route] = w.findAll('.card.waiting .item')
  expect(agent!.text()).toContain('Waiting for APP-2: Add a login page')
  expect(route!.text()).toContain('Waits for: PR merged')
  expect(route!.find('button').exists()).toBe(false)
  const go = agent!.get('button')
  expect(go.attributes('aria-label')).toBe('Continue anyway: APP-1')
  await go.trigger('click')
  await flushPromises()
  expect(posted).toEqual(['/api/runs/r4/mark-done'])
  expect(router.currentRoute.value.path).toBe('/')
  await route!.get('a.waiting-action').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.path).toBe('/runs/r5')
})

it('counts a running run\'s elapsed time in seconds', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'], now: new Date('2026-12-02T10:00:05Z') })
  try {
    vi.stubGlobal('fetch', async (url: string) => Response.json(url.startsWith('/api/runs')
      ? [{ id: 'r6', project: 'p1', workflow: 'fix-ci', status: 'running', started_at: '2026-12-02T10:00:00Z' }]
      : []))
    const { w } = await home()
    expect(w.get('.card.live').text()).toContain('5s elapsed')
    vi.advanceTimersByTime(3000)
    await flushPromises()
    expect(w.get('.card.live').text()).toContain('8s elapsed')
    w.unmount()
  } finally {
    vi.useRealTimers()
  }
})
