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

/** Answers the login checks, once released. */
let answer: (r: object) => void

beforeEach(() => {
  localStorage.clear()
  const tested = new Promise<object>((resolve) => (answer = resolve))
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
      if (url.endsWith('/test')) return Response.json(await tested)
      return Response.json({})
    }),
  )
})
afterEach(async () => {
  // A check still running is shared with the next visit: end it.
  answer({ ok: true })
  await flushPromises()
  vi.unstubAllGlobals()
})

async function open() {
  const page = { template: '<div />' }
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:rest(.*)', component: page }] })
  await router.push('/connectors?project=prj_1')
  const w = mount({ render: () => h(TooltipProvider, () => h(ConnectorsView)) }, { global: { plugins: [router] } })
  await flushPromises()
  return w
}

it('shows what agents can do with a connector that has no events, and no triggers or polling', async () => {
  const w = await open()
  const rows = w.findAll('.conn:not(.header)')
  const vault = rows.find((r) => r.text().includes('vault'))!
  const board = rows.find((r) => r.text().includes('board'))!
  expect(vault.text()).toContain('Agents can: reads note.get, note.search')
  for (const word of ['trigger', 'Polling', 'Not polled', 'Events today']) expect(vault.text()).not.toContain(word)
  expect(board.text()).toContain('Not polled')
  expect(board.text()).toContain('0 triggers')
  expect(board.text()).not.toContain('Agents can')
})

it('says it is checking a login until the first answer', async () => {
  const w = await open()
  expect(w.find('.conn:not(.header)').text()).toContain('Checking…')
  answer({ ok: true })
  await flushPromises()
  expect(w.find('.conn:not(.header)').text()).toContain('Connected')
  expect(w.text()).not.toContain('Checking…')
  w.unmount()
})

it('shows a login that worked last time at once, then what the new check says', async () => {
  localStorage.setItem('minimill.logins.ok', JSON.stringify(['prj_1/vault', 'prj_1/board']))
  const w = await open()
  expect(w.find('.conn:not(.header)').text()).toContain('Connected')
  answer({ ok: false, error: 'token expired' })
  await flushPromises()
  expect(w.find('.conn:not(.header)').text()).toContain("Can't log in")
  w.unmount()

  // A failure isn't remembered: the next visit checks again.
  const again = await open()
  expect(again.find('.conn:not(.header)').text()).not.toContain('Connected')
  again.unmount()
})
