import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { ImportRequest } from '../api'
import { toasts } from '../toast'
import WorkflowsView from './WorkflowsView.vue'

afterEach(() => {
  vi.unstubAllGlobals()
  toasts.value = []
})

it('browses one source at a time and reconfirms an import after a conflict', async () => {
  const applies: ImportRequest[] = []
  let description = 'Fix a ticket'
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    if (url === '/api/projects') return Response.json([
      { id: 'z', name: 'Zebra' }, { id: 'app', name: 'Current project' }, { id: 'a', name: 'Apple' },
    ])
    if (!init?.body) return Response.json([])
    const req: ImportRequest = JSON.parse(String(init.body))
    if (url.endsWith('/imports')) {
      applies.push(req)
      return applies.length === 1 ? Response.json({ error: 'Changed' }, { status: 409 }) : Response.json({})
    }
    const source = { origin: req.source === 'builtin' ? 'builtin' : 'project', path: 'workflows' }
    if (!req.name) return Response.json({ workflows: req.source === 'builtin' ? [
      { name: 'fix', description, startable: true, source, problems: [{ Message: 'Needs an agent' }] },
      { name: 'check', description: 'Check the result', startable: false, source },
    ] : [{ name: 'review', startable: true, source }] })
    return Response.json({
      files: [{ path: 'workflow.yaml', content: 'name: fix' }],
      problems: [{ Message: 'A dependency has a problem' }],
      items: [
        { kind: 'workflow', name: 'fix', target: req.targets?.['workflow:fix'] ?? 'fix-builtin',
          clash_hash: 'taken', source_hash: applies.length ? 'v2' : 'v1' },
        { kind: 'agent', name: 'dev', target: 'dev', source_hash: 'agent-v1' },
      ],
    })
  }))
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/workflows', component: WorkflowsView }],
  })
  await router.push('/workflows?project=app')
  const w = mount(WorkflowsView, {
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
    await w.get('.tabs-root .actions button').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toMatchObject({ tab: 'import', source: 'builtin' })
    expect(w.findAll('option').map((o) => o.text())).toEqual(['Built-in', 'Apple', 'Zebra'])
    await vi.waitFor(() => expect(w.get('.wf').text()).toContain('Fix a ticket'))
    expect(w.get('.wf').text()).toContain('Needs an agent')
    await w.get('input[type="search"]').setValue('missing')
    expect(w.text()).toContain('Nothing matches the search')
    await w.get('input[type="search"]').setValue('')

    const tabs = () => w.get('[aria-label="Workflows to import"]').findAll('[role="tab"]')
    await tabs()[1]!.trigger('keydown', { key: 'Enter' })
    await vi.waitFor(() => expect(w.get('.wf').text()).toContain('Check the result'))
    await tabs()[0]!.trigger('keydown', { key: 'Enter' })
    await vi.waitFor(() => expect(w.get('.wf').text()).toContain('Fix a ticket'))

    await w.get('select[aria-label="Source"]').setValue('a')
    await flushPromises()
    expect(router.currentRoute.value.query.source).toBe('a')
    await vi.waitFor(() => expect(w.get('.wf').text()).toContain('review'))
    router.back()
    await flushPromises()
    await vi.waitFor(() => expect(w.get('.wf').text()).toContain('fix'))

    await w.get('.wf button').trigger('click')
    await vi.waitFor(() => expect(w.get('.dialog input').element).toHaveProperty('value', 'fix-builtin'))
    expect(w.get('.dialog summary').text()).toBe('Also imports 1 agent')
    expect(w.get('.dialog').text()).toContain('A dependency has a problem')
    expect(w.find('.dialog pre').exists()).toBe(false)
    const confirm = () => w.get('.dialog .actions button:last-child')
    expect(confirm().text()).toBe('Import')

    // Coming back to the window updates the list, and keeps the dialog open.
    description = 'Changed in an editor'
    window.dispatchEvent(new Event('focus'))
    expect(w.text()).not.toContain('Loading…')
    await vi.waitFor(() => expect(w.get('.wf').text()).toContain('Changed in an editor'))
    expect(w.find('.dialog').exists()).toBe(true)

    await w.get('.dialog input').setValue('fix')
    await vi.waitFor(() => expect(w.get('.dialog').text()).toContain('already in this project'))
    expect(confirm().text()).toBe('Overwrite')
    await confirm().trigger('click')
    await vi.waitFor(() => expect(w.get('.dialog input').element).toHaveProperty('value', 'fix-builtin'))
    expect(w.get('[role="alert"]').text()).toContain('confirm again')
    expect(applies).toHaveLength(1)
    expect(applies[0]?.overwrite).toEqual({ 'workflow:fix': 'taken' })
    await confirm().trigger('click')
    await flushPromises()
    expect(applies[1]).toMatchObject({
      targets: { 'workflow:fix': 'fix-builtin', 'agent:dev': 'dev' },
      source_hashes: { 'workflow:fix': 'v2', 'agent:dev': 'agent-v1' },
    })
    expect(applies[1]?.overwrite).toBeUndefined()
    expect(router.currentRoute.value.query.tab).toBe('import')
    expect(toasts.value.at(-1)?.text).toBe('Imported fix-builtin')
  } finally {
    w.unmount()
  }
})

it('shows run totals and expands the workflows that use a child', async () => {
  const source = { origin: 'project', path: 'workflows' }
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (url === '/api/projects') return Response.json([{ id: 'app', name: 'App' }])
    if (url.endsWith('/workflows')) return Response.json([
      { name: 'fix', source, startable: true, runs: 8 },
      { name: 'check', source, startable: false, used_by: ['fix', 'review'] },
    ])
    return Response.json([])
  }))
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/workflows', component: WorkflowsView },
      { path: '/workflows/edit', component: { template: '<div />' } },
      { path: '/start', component: { template: '<div />' } },
    ],
  })
  await router.push('/workflows?project=app&tab=main')
  const w = mount(WorkflowsView, { global: { plugins: [router] } })

  try {
    await flushPromises()
    expect(w.get('.runs-header').text()).toContain('Total runs')
    expect(w.get('.wf [aria-label="View 8 runs for fix"]').text()).toBe('8')
    await router.push('/workflows?project=app&tab=children')
    await flushPromises()
    expect(w.text()).toContain('Child workflows run only as a step of another workflow.')
    const users = w.get('.used-by button')
    expect(users.text()).toContain('Used by 2 workflows')
    await users.trigger('click')
    expect(w.findAll('.used-by a').map((a) => a.text())).toEqual(['fix', 'review'])
    expect(router.currentRoute.value.path).toBe('/workflows')
  } finally {
    w.unmount()
  }
})
