import { flushPromises, mount } from '@vue/test-utils'
import { TooltipProvider } from 'reka-ui'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { h } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import StartRunView from './StartRunView.vue'

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (url === '/api/projects') return Response.json([{ id: 'prj_1', name: 'App', path: '/work/app' }])
    if (url.endsWith('/workflows')) return Response.json([
      {
        name: 'build-connector',
        startable: true,
        source: { origin: 'builtin' },
        inputs: [{
          name: 'interface', label: 'What kind of service is this?', description: 'Pick the closest.', type: 'enum', has_default: true, default: 'none', values: ['none', 'tracker'],
          options: { none: { label: 'None', description: 'Only its own events and actions' } },
        }],
        vars: [{ name: 'test_rounds', default: 4, description: 'How many times to retest' }, { name: 'go_checks', label: 'Times to check for Go', default: 5 }],
      },
      { name: 'shared-flow', startable: true, source: { origin: 'shared' } },
      {
        name: 'project-flow',
        startable: true,
        source: { origin: 'project' },
        inputs: [
          { name: 'level', type: 'enum', values: ['low', 'high'], has_default: true, default: 'low' },
          { name: 'mode', type: 'enum', values: ['fast', 'slow'] },
        ],
      },
    ])
    return Response.json([])
  }))
})

afterEach(() => vi.unstubAllGlobals())

async function open(query = '') {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:rest(.*)', component: StartRunView }] })
  await router.push(`/start?project=prj_1${query}`)
  const view = mount({ render: () => h(TooltipProvider, () => h(StartRunView)) }, {
    global: {
      plugins: [router],
      stubs: { SelectBox: { props: ['options'], template: '<div>{{ options.map(o => o.label).join(", ") }}</div>' } },
    },
  })
  await flushPromises()
  return view
}

it('only offers startable project workflows in the picker', async () => {
  const view = await open()
  expect(view.text()).toContain('project-flow')
  expect(view.text()).not.toContain('build-connector')
  expect(view.text()).not.toContain('shared-flow')
  view.unmount()
})

it('opens the built-in connector builder from its direct link', async () => {
  const view = await open('&workflow=build-connector')
  expect(view.text()).toContain('Build connector')
  expect(view.get('button[type="submit"]').attributes('disabled')).toBeUndefined()
  view.unmount()
})

it('shows described choices as radios and keeps the configured var value', async () => {
  const view = await open('&workflow=build-connector')
  const radios = view.get('[role="radiogroup"]').findAll('[role="radio"]')
  expect(radios.map((radio) => radio.text())).toEqual(['None Only its own events and actions', 'tracker'])
  expect(radios[0]!.attributes('aria-checked')).toBe('true')
  await radios[1]!.trigger('click')
  expect(radios[1]!.attributes('aria-checked')).toBe('true')
  expect(view.get('details').text()).toContain('How many times to retest')
  expect(view.get('details input').element).toHaveProperty('value', '4')
  view.unmount()
})

it('labels fields with their label, else their name in words', async () => {
  const view = await open('&workflow=build-connector')
  const labels = view.findAll('.field-label').map((l) => l.text())
  expect(labels).toEqual(['Workflow', 'What kind of service is this?', 'Test rounds', 'Times to check for Go'])
  expect(view.get('summary').text()).toBe('Advanced settings')
  // The question's description comes before its choices.
  const text = view.text()
  expect(text.indexOf('Pick the closest.')).toBeLessThan(text.indexOf('Only its own events and actions'))
  view.unmount()
})

it('offers a blank dropdown choice only for an optional enum without a default', async () => {
  const view = await open('&workflow=project-flow')
  expect(view.get('[aria-label="Level"]').text()).toBe('low, high')
  expect(view.get('[aria-label="Mode"]').text()).toBe('—, fast, slow')
  view.unmount()
})
