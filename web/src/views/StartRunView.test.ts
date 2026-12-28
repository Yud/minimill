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
      { name: 'build-connector', startable: true, source: { origin: 'builtin' } },
      { name: 'shared-flow', startable: true, source: { origin: 'shared' } },
      { name: 'project-flow', startable: true, source: { origin: 'project' } },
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
      stubs: { SelectBox: { props: ['options'], template: '<div>{{ options.map(o => o.value).join(", ") }}</div>' } },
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
