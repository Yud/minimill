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
  const agents: object[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    if (url === '/api/projects') return Response.json([
      { id: 'z', name: 'Zebra' }, { id: 'app', name: 'Current project' }, { id: 'a', name: 'Apple' },
    ])
    if (url.endsWith('/agents')) return Response.json(agents)
    if (!init?.body) return Response.json([])
    const req: ImportRequest = JSON.parse(String(init.body))
    if (url.endsWith('/imports')) {
      applies.push(req)
      agents.splice(0, 1, { name: req.targets!['agent:reviewer'], used_by: [], source: { origin: 'project', path: 'agents' } })
      return Response.json({})
    }
    if (!req.name) return Response.json({ agents: req.source === 'builtin' ? [
      { name: 'developer', description: 'Makes changes', model: 'example-model', problems: [{ Message: 'Missing instructions' }] },
    ] : req.source === 'a' ? [{ name: 'reviewer' }] : [] })
    const target = req.targets?.[`agent:${req.name}`] ?? `${req.name}-current-project`
    if (target === 'My Agent') {
      return Response.json({ error: 'agent:reviewer: Use letters', problems: [{ Field: 'agent:reviewer', Message: 'Use letters' }] }, { status: 422 })
    }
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
        AlertDialogPortal: { template: '<slot />' },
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
    await w.get('.list .actions button').trigger('click')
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

    const confirm = () => w.get('.import-dialog .actions button:last-child')
    const saveAs = () => w.get<HTMLInputElement>('.import-dialog input')
    await w.get('.import-list button').trigger('click')
    await vi.waitFor(() => expect(saveAs().element.value).toBe('reviewer-current-project'))
    expect(confirm().text()).toBe('Import')
    await saveAs().setValue('reviewer')
    await vi.waitFor(() => expect(confirm().text()).toBe('Overwrite'))
    expect(w.get('.import-dialog').text()).toContain('Used by review, triage.')
    expect(applies).toHaveLength(0)
    await saveAs().setValue('My Agent')
    await vi.waitFor(() => expect(w.find('.import-dialog .field-error').exists()).toBe(true))
    expect(w.get('.import-dialog .field-error').text()).toBe('Use letters')
    expect(w.find('.import-dialog [role="alert"]').exists()).toBe(false)
    expect(confirm().attributes('disabled')).toBeDefined()
    await w.get('.import-dialog input').setValue('reviewer-copy')
    await vi.waitFor(() => expect(confirm().attributes('disabled')).toBeUndefined())
    expect(confirm().text()).toBe('Import')
    await confirm().trigger('click')
    await flushPromises()
    expect(applies[0]).toEqual({
      name: 'reviewer', kind: 'agent', source: 'a', project_names: true,
      targets: { 'agent:reviewer': 'reviewer-copy' }, source_hashes: { 'agent:reviewer': 'source-v1' },
    })
    expect(toasts.value.at(-1)?.text).toBe('Imported reviewer-copy')
    // Back on the project's own list, with the import closed.
    expect(w.find('.import-list').exists()).toBe(false)
    expect(w.findAll('.row-actions button').map((b) => b.attributes('aria-label')))
      .toEqual(['Edit reviewer-copy', 'Duplicate reviewer-copy', 'Delete reviewer-copy'])

    await w.findAll('button').find((b) => b.text() === 'Import agent')!.trigger('click')
    await vi.waitFor(() => expect(w.get('.import-list').text()).toContain('developer'))
    await w.get('select[aria-label="Source"]').setValue('a')
    await vi.waitFor(() => expect(w.get('.import-list').text()).toContain('reviewer'))
    await w.get('.import-list button').trigger('click')
    await vi.waitFor(() => expect(saveAs().element.value).toBe('reviewer-current-project'))
    await saveAs().setValue('reviewer')
    await vi.waitFor(() => expect(confirm().text()).toBe('Overwrite'))
    await confirm().trigger('click')
    await flushPromises()
    expect(applies[1]?.overwrite).toEqual({ 'agent:reviewer': 'taken' })
    expect(toasts.value.at(-1)?.text).toBe('Imported reviewer')

    await w.get('[aria-label="Delete reviewer"]').trigger('click')
    await vi.waitFor(() => expect(w.find('[role="alertdialog"]').exists()).toBe(true))
    expect(w.get('[role="alertdialog"]').text()).toBe('Are you sure you want to delete reviewer?CancelDelete')
  } finally {
    w.unmount()
  }
})

it("links to the workflows that use an agent, and says it can't be deleted", async () => {
  vi.stubGlobal('fetch', vi.fn(async (url: string) => Response.json(
    url === '/api/projects' ? [{ id: 'app', name: 'App' }]
      : url.endsWith('/agents') ? [{ name: 'dev', used_by: ['fix'], source: { origin: 'project', path: 'agents' } }] : [])))
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:rest(.*)', component: AgentsView }],
  })
  await router.push('/agents?project=app')
  const w = mount(AgentsView, { global: { plugins: [router], stubs: { AlertDialogPortal: { template: '<slot />' } } } })
  await flushPromises()
  await w.get('.used-by button').trigger('click')
  expect(w.get('.used-by a').attributes('href')).toBe('/workflows/edit?project=app&name=fix')
  await w.get('[aria-label="Delete dev"]').trigger('click')
  await vi.waitFor(() => expect(w.find('[role="alertdialog"]').exists()).toBe(true))
  expect(w.get('[role="alertdialog"]').text()).toBe("dev can't be deletedUsed by fix. Change that workflow first.Close")
  w.unmount()
})
