import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import type { ImportRequest } from '../api'
import ImportDialog from './ImportDialog.vue'

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it.each([undefined, 'fix'])('submits reviewed hashes and requires confirmation after a conflict (suggestion: %s)', async (suggestedName) => {
  vi.useFakeTimers()
  const requests: ImportRequest[] = []
  let applies = 0
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    const req: ImportRequest = JSON.parse(String(init?.body))
    requests.push(req)
    if (url.endsWith('/imports') && ++applies === 1) {
      return Response.json({ error: 'changed since you looked' }, { status: 409 })
    }
    if (!req.name) return Response.json({ names: ['fix'] })
    const reviewer = req.targets?.['agent:dev'] === 'reviewer'
    return Response.json({
      files: [{ path: 'workflow.yaml', content: applies ? 'name: fix\ndescription: Updated' : 'name: fix' }],
      items: [
        { kind: 'agent', name: 'dev', target: reviewer ? 'reviewer' : 'dev', reuse: false, source_hash: 'agent-v1',
          ...(reviewer ? { clash_hash: 'reviewed', users: ['triage'] } : {}) },
        { kind: 'workflow', name: 'fix', target: 'fix-builtin', reuse: false, source_hash: applies ? 'workflow-v2' : 'workflow-v1', clash_hash: 'original-name' },
      ],
    })
  }))
  const w = mount(ImportDialog, {
    props: { project: 'app', kind: 'workflow', projects: [], suggestedName },
    global: {
      stubs: {
        DialogPortal: { template: '<slot />' },
        SelectBox: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: `<select :value="modelValue" @change="$emit('update:modelValue', $event.target.value)">
            <option value=""></option>
            <option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option>
          </select>`,
        },
      },
    },
  })
  try {
    await w.get('button').trigger('click')
    await flushPromises()
    if (!suggestedName) await w.get('select[aria-label="workflow"]').setValue('fix')
    await vi.advanceTimersByTimeAsync(0)
    expect(w.get('pre').text()).toBe('name: fix')
    const [main, dependency] = w.findAll('input')
    expect(main!.element.value).toBe('fix-builtin')
    await dependency!.setValue('reviewer')
    expect(w.get('.actions button:last-child').attributes('disabled')).toBeDefined()
    await vi.advanceTimersByTimeAsync(250)
    expect(w.text()).toContain('Used by triage.')
    expect(w.get('.actions button:last-child').text()).toBe('Overwrite')
    await w.get('.actions button:last-child').trigger('click')
    await flushPromises()
    expect(requests.at(-1)).toMatchObject({
      source: 'builtin', name: 'fix',
      targets: { 'workflow:fix': 'fix-builtin', 'agent:dev': 'reviewer' },
      overwrite: { 'agent:dev': 'reviewed' },
      source_hashes: { 'agent:dev': 'agent-v1', 'workflow:fix': 'workflow-v1' },
    })
    expect(w.emitted('imported')).toBeUndefined()
    expect(w.get('.actions button:last-child').attributes('disabled')).toBeDefined()
    await vi.advanceTimersByTimeAsync(0)
    expect(w.get('pre').text()).toContain('description: Updated')
    expect(w.get('[role="alert"]').text()).toContain('confirm again')
    expect(applies).toBe(1)
    await w.get('.actions button:last-child').trigger('click')
    await flushPromises()
    expect(requests.at(-1)?.source_hashes).toEqual({ 'agent:dev': 'agent-v1', 'workflow:fix': 'workflow-v2' })
    expect(w.emitted('imported')).toHaveLength(1)
  } finally {
    w.unmount()
  }
})
