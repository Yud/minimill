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
  const button = (text: string) => w.findAll('button').find((b) => b.text() === text)!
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

it('opens the run with Open', async () => {
  const { router, button } = await home()
  await button('Open').trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.fullPath).toBe('/runs/r1#inbox-5')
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
