import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { ImportRequest } from '../api'
import { toasts } from '../toast'
import AgentsView from './AgentsView.vue'

afterEach(() => {
  vi.unstubAllGlobals()
  toasts.value = []
})

it('lists agents by source and only overwrites when confirmed', async () => {
  const applies: ImportRequest[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    if (url === '/api/projects') return Response.json([
      { id: 'z', name: 'Zebra' }, { id: 'app', name: 'Current project' }, { id: 'a', name: 'Apple' },
    ])
    if (!init?.body) return Response.json([])
    const req: ImportRequest = JSON.parse(String(init.body))
    if (url.endsWith('/imports')) {
      applies.push(req)
      return Response.json({})
    }
    if (!req.name) return Response.json({ agents: req.source === 'builtin' ? [
      { name: 'developer', description: 'Makes changes', model: 'example-model', problems: [{ Message: 'Missing instructions' }] },
    ] : req.source === 'a' ? [{ name: 'reviewer' }] : [] })
    const target = req.targets?.[`agent:${req.name}`]
    return Response.json({
      items: [{
        kind: 'agent', name: req.name, target, source_hash: 'source-v1',
        ...(target === 'reviewer' ? { clash_hash: 'taken', users: ['review', 'triage'] } : {}),
      }],
    })
  }))
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/agents', component: AgentsView }, { path: '/agents/new', component: { template: '<div />' } }],
  })
  await router.push('/agents?project=app')
  const w = mount(AgentsView, {
    global: {
      plugins: [router],
      stubs: {
        DialogPortal: { template: '<slot />' },
        SelectBox: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: `<select :value="modelValue" @change="$emit('update:modelValue', $event.target.value)">
            <option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option>
          </select>`,
        },
      },
    },
  })

  try {
    await flushPromises()
    expect(w.findAll('[role="tab"]').map((tab) => tab.text())).toEqual(['Agents', 'Import'])
    await w.get('.tabs-root .actions button').trigger('click')
    await vi.waitFor(() => expect(w.get('.import-list').text()).toContain('developer'))
    expect(w.findAll('option').map((o) => o.text())).toEqual(['Built-in', 'Apple', 'Zebra'])
    expect(w.get('.import-list').text()).toContain('Makes changes')
    expect(w.get('.import-list').text()).toContain('example-model')
    expect(w.get('.import-list').text()).toContain('Missing instructions')
    await w.get('select[aria-label="Source"]').setValue('z')
    await vi.waitFor(() => expect(w.text()).toContain('No agents available to import.'))
    await w.get('select[aria-label="Source"]').setValue('a')
    await vi.waitFor(() => expect(w.get('.import-list').text()).toContain('reviewer'))
    expect(w.get('.import-list').text()).not.toContain('developer')
    expect(router.currentRoute.value.query).toMatchObject({ tab: 'import', source: 'a' })

    const confirm = () => w.get('.dialog .actions button:last-child')
    await w.get('.import-list button').trigger('click')
    await vi.waitFor(() => expect(confirm().text()).toBe('Overwrite'))
    expect(w.get('.dialog').text()).toContain('Used by review, triage.')
    expect(applies).toHaveLength(0)
    await w.get('.dialog input').setValue('reviewer-copy')
    await vi.waitFor(() => expect(confirm().attributes('disabled')).toBeUndefined())
    expect(confirm().text()).toBe('Import')
    await confirm().trigger('click')
    await flushPromises()
    expect(applies[0]).toEqual({
      name: 'reviewer', kind: 'agent', source: 'a',
      targets: { 'agent:reviewer': 'reviewer-copy' }, source_hashes: { 'agent:reviewer': 'source-v1' },
    })
    expect(toasts.value.at(-1)?.text).toBe('Imported reviewer-copy')

    await w.get('.import-list button').trigger('click')
    await vi.waitFor(() => expect(confirm().text()).toBe('Overwrite'))
    await confirm().trigger('click')
    await flushPromises()
    expect(applies[1]?.overwrite).toEqual({ 'agent:reviewer': 'taken' })
    expect(toasts.value.at(-1)?.text).toBe('Imported reviewer')
    expect(router.currentRoute.value.query).toMatchObject({ tab: 'import', source: 'a' })
  } finally {
    w.unmount()
  }
})
