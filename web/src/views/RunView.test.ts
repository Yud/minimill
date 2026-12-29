import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { api, type RunDetail, type Step } from '../api'
import ChatStep from '../components/ChatStep.vue'
import HomeHistory from '../components/HomeHistory.vue'
import RunView from './RunView.vue'

vi.mock('../stream', () => ({
  events: () => ({ subscribe: () => () => {}, onNotice: () => () => {} }),
}))
vi.mock('../kinds', async (importOriginal) => {
  const { ref } = await import('vue')
  return { ...await importOriginal<typeof import('../kinds')>(), useKinds: () => ref() }
})

const step = (id: number, overrides: Partial<Step> = {}): Step => ({
  id, step_id: `step-${id}`, workflow: 'example', kind: 'agent', status: 'succeeded', attempts: 0, ...overrides,
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

it('shows object lists from agent output with readable field names', () => {
  const output = { summary: 'Review complete', observations: [{ file: 'app.go', line: 42, suggested_fix: 'Check the input' }] }
  const w = mount(ChatStep, { props: { node: { step: step(1, { output }), rounds: [] }, run: 'run1', items: [] } })
  expect(w.text()).toContain('Review complete')
  expect(w.get('.results').text()).toContain('Observations')
  expect(w.get('.results li').text()).toContain('Suggested fix: Check the input')
  expect(w.get('.results li').text()).toContain('Line: 42')
  w.unmount()
})

it('keeps the summary when agent output has no object lists', () => {
  const output = { summary: 'Review complete', approved: true, findings: [], tags: ['reviewed'] }
  const w = mount(ChatStep, { props: { node: { step: step(1, { output }), rounds: [] }, run: 'run1', items: [] } })
  expect(w.text()).toContain('Review complete')
  expect(w.find('.results').exists()).toBe(false)
  w.unmount()
})

it('opens and highlights a History notification inside a folded round', async () => {
  const detail: RunDetail = {
    run: { id: 'run1', project: 'example', workflow: 'example', status: 'succeeded' },
    steps: [
      step(1, { kind: 'uses' }),
      step(2, { parent: 1, round: 1 }),
      step(3, { parent: 1, round: 2 }),
    ],
    inbox: [{ id: 12, run: 'run1', step: 2, kind: 'notice', title: 'Review finished', status: 'dismissed' }],
  }
  detail.inbox.push({ id: 13, run: 'run1', kind: 'failed', title: 'Run failed', status: 'open' })
  const dismiss = vi.spyOn(api, 'dismiss')
  vi.spyOn(api, 'run').mockResolvedValue({ data: detail, lastEvent: 0 })
  vi.spyOn(api, 'runs').mockResolvedValue({ data: [detail.run], lastEvent: 0 })
  vi.spyOn(api, 'inbox').mockResolvedValue({ data: detail.inbox, lastEvent: 0 })
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    disconnect() {}
  })
  const scroll = vi.fn(function (this: Element) { return this.id })
  Object.defineProperty(Element.prototype, 'scrollIntoView', { configurable: true, value: scroll })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: HomeHistory },
      { path: '/runs/:id', component: RunView, props: true },
    ],
  })
  await router.push('/')
  const w = mount(RouterView, { global: { plugins: [router], stubs: { StepDetails: true } } })
  try {
    await flushPromises()
    await w.get('tbody button').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/runs/run1#inbox-12')
    expect(w.get('#step-2').element.closest('[data-state="open"]')).toBeTruthy()
    expect(w.get('#inbox-12').text()).toContain('Review finished')
    expect(w.get('#inbox-12').classes()).toContain('inbox-highlight')
    expect(scroll).toHaveReturnedWith('inbox-12')
    expect(dismiss).not.toHaveBeenCalled()
  } finally {
    w.unmount()
    Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
  }
})
