import { flushPromises, mount } from '@vue/test-utils'
import { TooltipProvider } from 'reka-ui'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { h, type Component } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import HomeHistory from '../components/HomeHistory.vue'
import RunsView from './RunsView.vue'

vi.mock('../live', () => ({
  useLive: (load: () => Promise<number>) => {
    void load()
    return { error: undefined, reload: load }
  },
}))

const at = (i: number) => new Date(Date.UTC(2026, 11, 1, 0, 60 - i)).toISOString()
beforeEach(() => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      const n = [...Array(30).keys()]
      if (url.startsWith('/api/runs')) {
        return Response.json(n.map((i) => ({ id: `run-${i}`, project: 'app', workflow: 'w', status: 'succeeded', inputs: { n: `run-${i}` }, created_at: at(i) })))
      }
      if (url.startsWith('/api/inbox')) {
        return Response.json(n.map((i) => ({ id: 100 - i, run: `run-${i}`, kind: 'notice', title: `Note ${i}`, status: 'dismissed', created_at: at(i) })))
      }
      return Response.json([])
    }),
  )
})
afterEach(() => vi.unstubAllGlobals())

async function open(view: Component, path = '/') {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { template: '<div />' } }] })
  await router.push(path)
  const w = mount({ render: () => h(TooltipProvider, () => h(view)) }, { global: { plugins: [router] } })
  await flushPromises()
  return { w, router }
}

for (const [name, view, last] of [
  ['Runs', RunsView, 'run-29'],
  ['History', HomeHistory, 'Note 29'],
] as const) {
  it(`${name}: shows 25 a page, and the rest on the next`, async () => {
    const { w, router } = await open(view)
    expect(w.findAll('tbody tr')).toHaveLength(25)
    // Controls above and below the list.
    expect(w.findAll('.pager').map((p) => p.text())).toEqual([expect.stringContaining('1–25 of 30'), expect.stringContaining('1–25 of 30')])
    expect(w.text()).not.toContain(last)
    await w.find('[aria-label="Next page"]').trigger('click')
    await flushPromises()
    expect(w.findAll('tbody tr')).toHaveLength(5)
    expect(w.text()).toContain(last)
    expect(router.currentRoute.value.query.page).toBe('2')
  })

  it(`${name}: opens on the page in the address`, async () => {
    const { w } = await open(view, '/?page=2')
    expect(w.findAll('tbody tr')).toHaveLength(5)
  })
}

it('finds a run beyond the first page and keeps the search in the address', async () => {
  const { w, router } = await open(RunsView)
  await w.get('input[type="search"]').setValue('RUN-29')
  await flushPromises()
  expect(w.findAll('tbody tr')).toHaveLength(1)
  expect(w.get('tbody a').attributes('href')).toBe('/runs/run-29')
  expect(router.currentRoute.value.query.q).toBe('RUN-29')
})
