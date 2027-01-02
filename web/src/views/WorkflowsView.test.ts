import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { ImportRequest, WorkflowChange } from '../api'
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
        { kind: 'workflow', name: 'fix', target: req.targets?.['workflow:fix'] ?? 'fix-current-project',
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
    expect(w.get('.browser').text()).toContain('Import workflow')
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
    await vi.waitFor(() => expect(w.get('.wf').text()).toContain('review'))
    await w.get('select[aria-label="Source"]').setValue('builtin')
    await flushPromises()
    await vi.waitFor(() => expect(w.get('.wf').text()).toContain('fix'))

    await w.get('.wf button').trigger('click')
    await vi.waitFor(() => expect(w.get('.import-dialog input').element).toHaveProperty('value', 'fix-current-project'))
    expect(w.get('.import-dialog summary').text()).toBe('Also imports 1 agent')
    expect(w.get('.import-dialog').text()).toContain('A dependency has a problem')
    expect(w.find('.import-dialog pre').exists()).toBe(false)
    const confirm = () => w.get('.import-dialog .actions button:last-child')
    expect(confirm().text()).toBe('Import')

    // Coming back to the window updates the list, and keeps the dialog open.
    description = 'Changed in an editor'
    window.dispatchEvent(new Event('focus'))
    expect(w.text()).not.toContain('Loading…')
    await vi.waitFor(() => expect(w.get('.wf').text()).toContain('Changed in an editor'))
    expect(w.find('.import-dialog').exists()).toBe(true)

    await w.get('.import-dialog input').setValue('fix')
    await vi.waitFor(() => expect(w.get('.import-dialog').text()).toContain('already in this project'))
    expect(confirm().text()).toBe('Overwrite')
    await confirm().trigger('click')
    await vi.waitFor(() => expect(w.get('.import-dialog input').element).toHaveProperty('value', 'fix-current-project'))
    expect(w.get('[role="alert"]').text()).toContain('confirm again')
    expect(applies).toHaveLength(1)
    expect(applies[0]?.overwrite).toEqual({ 'workflow:fix': 'taken' })
    await confirm().trigger('click')
    await flushPromises()
    expect(applies[1]).toMatchObject({
      targets: { 'workflow:fix': 'fix-current-project', 'agent:dev': 'dev' },
      source_hashes: { 'workflow:fix': 'v2', 'agent:dev': 'agent-v1' },
    })
    expect(applies[1]?.overwrite).toBeUndefined()
    // Back on the project's own list, with the import closed.
    expect(w.find('.browser').exists()).toBe(false)
    expect(router.currentRoute.value.query.tab).toBe('main')
    expect(toasts.value.at(-1)?.text).toBe('Imported fix-current-project')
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

it('imports a workflow, deletes it with or without its children, and imports it again', async () => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  const inProject = new Set<string>()
  const changes: WorkflowChange[][] = []
  const info = (name: string, origin: string) => ({
    name, startable: name === 'fix', source: { origin, path: `workflows/${name}` }, used_by: name === 'check' && inProject.has('fix') ? ['fix'] : [],
  })
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    if (url === '/api/projects') return Response.json([{ id: 'app', name: 'App' }])
    if (init?.method === 'DELETE') {
      inProject.delete('fix')
      return Response.json({})
    }
    if (url.endsWith('/imports')) {
      inProject.add('fix').add('check')
      return Response.json({})
    }
    if (url.endsWith('/workflow-changes')) {
      changes.push(JSON.parse(String(init!.body)).changes)
      for (const c of changes.at(-1)!) inProject.delete(c.name)
      return Response.json({ applied: [] })
    }
    if (init?.body) {
      const req: ImportRequest = JSON.parse(String(init.body))
      if (!req.name) return Response.json({ workflows: [info('fix', 'builtin'), info('check', 'builtin')] })
      return Response.json({ files: [], items: ['fix', 'check'].map((name) => (
        { kind: 'workflow', name, target: name, source_hash: 'v1', reuse: inProject.has(name) })) })
    }
    if (url.endsWith('/workflows')) return Response.json([...inProject].map((name) => info(name, 'project')))
    const name = url.match(/\/workflows\/(\w+)$/)?.[1]
    if (name) return Response.json({ ...info(name, 'project'), files: [], hash: `${name}-v1` })
    return Response.json([])
  }))
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/workflows', component: WorkflowsView },
      { path: '/:rest(.*)', component: { template: '<div />' } },
    ],
  })
  await router.push('/workflows?project=app&tab=main')
  const w = mount(WorkflowsView, {
    attachTo: document.body,
    global: { plugins: [router], stubs: { DialogPortal: { template: '<slot />' }, AlertDialogPortal: { template: '<slot />' } } },
  })
  const byText = (within: string, text: string) => w.findAll('button').find((b) => b.element.closest(within) && b.text() === text)!
  const importFix = async () => {
    await byText('.page', 'Import workflow').trigger('click')
    await vi.waitFor(() => expect(w.find('[aria-label="Import fix"]').exists()).toBe(true))
    await w.get('[aria-label="Import fix"]').trigger('click')
    await vi.waitFor(() => {
      expect(w.find('.import-dialog').exists()).toBe(true)
      expect(byText('.import-dialog', 'Import').attributes('disabled')).toBeUndefined()
    })
    await byText('.import-dialog', 'Import').trigger('click')
    await vi.waitFor(() => expect(w.find('[role="dialog"]').exists()).toBe(false))
    await vi.waitFor(() => expect(w.findAll('.row-actions .icon-only').map((b) => b.attributes('aria-label')))
      .toEqual(['Edit fix', 'Duplicate fix', 'Start fix', 'Delete fix']))
  }
  const askDelete = async () => {
    await w.get('[aria-label="Delete fix"]').trigger('click')
    await vi.waitFor(() => expect(w.find('[role="alertdialog"]').exists()).toBe(true))
  }
  const confirmed = async () => {
    await byText('[role="alertdialog"]', 'Delete').trigger('click')
    await vi.waitFor(() => expect(w.find('[role="alertdialog"]').exists()).toBe(false))
  }

  try {
    await flushPromises()
    await importFix()
    await askDelete()
    const dialog = w.get('[role="alertdialog"]')
    expect(dialog.text()).toContain('Are you sure you want to delete fix?')
    expect(dialog.findAll('[role="radio"]').map((r) => [r.text(), r.attributes('aria-checked')])).toEqual([
      ['Also delete 1 child workflow', 'true'], ['Keep child workflows', 'false'],
    ])
    expect(dialog.find('li').exists()).toBe(false)
    await dialog.get('[aria-label="Show the child workflows"]').trigger('click')
    expect(dialog.findAll('li').map((l) => l.text())).toEqual(['check'])
    await dialog.findAll('[role="radio"]')[1]!.trigger('click')
    await confirmed()
    expect(changes).toEqual([])
    expect([...inProject]).toEqual(['check'])

    await importFix()
    await askDelete()
    await confirmed()
    expect(changes).toEqual([[
      { name: 'fix', origin: 'project', hash: 'fix-v1', delete: true },
      { name: 'check', origin: 'project', hash: 'check-v1', delete: true },
    ]])
    expect(inProject.size).toBe(0)
  } finally {
    w.unmount()
  }
})
