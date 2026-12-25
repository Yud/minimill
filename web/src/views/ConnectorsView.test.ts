import { flushPromises, mount } from '@vue/test-utils'
import { TooltipProvider } from 'reka-ui'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { h } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import ConnectorsView from './ConnectorsView.vue'

// Made-up vendors. "vault" has reads and no events; "board" has an event.
const kind = (name: string, extra: object) => ({
  name, label: name, config: [], credential: { help: '' }, auth: ['token'], implements: [], nouns: {}, events: {}, operations: {}, ...extra,
})
const kinds = {
  connectors: [
    kind('vault', { reads: ['note.get', 'note.search'], actions: [] }),
    kind('board', { events: { 'board.card.moved': { resource: 'card' } }, reads: ['card.get'], actions: [] }),
  ],
  interfaces: [],
}

beforeEach(() => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      if (url === '/api/projects') return Response.json([{ id: 'prj_1', name: 'App', path: '/work/app' }])
      if (url === '/api/connector-kinds') return Response.json(kinds)
      if (url === '/api/connectors') {
        return Response.json({
          connectors: [
            { name: 'vault', scope: 'prj_1', projects: ['prj_1'], triggers: 0, events_last_day: 0 },
            { name: 'board', scope: 'prj_1', projects: ['prj_1'], triggers: 0, events_last_day: 0 },
          ],
        })
      }
      return Response.json({})
    }),
  )
})
afterEach(() => vi.unstubAllGlobals())

it('shows what agents can do with a connector that has no events, and no triggers or polling', async () => {
  const page = { template: '<div />' }
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:rest(.*)', component: page }] })
  await router.push('/connectors?project=prj_1')
  const w = mount({ render: () => h(TooltipProvider, () => h(ConnectorsView)) }, { global: { plugins: [router] } })
  await flushPromises()
  const rows = w.findAll('.conn')
  const vault = rows.find((r) => r.text().includes('vault'))!
  const board = rows.find((r) => r.text().includes('board'))!
  expect(vault.text()).toContain('Agents can: reads note.get, note.search')
  for (const word of ['trigger', 'Polling', 'Not polled', 'Events today']) expect(vault.text()).not.toContain(word)
  expect(board.text()).toContain('Not polled')
  expect(board.text()).toContain('0 triggers')
  expect(board.text()).not.toContain('Agents can')
})
