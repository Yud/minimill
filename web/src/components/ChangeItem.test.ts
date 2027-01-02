import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Change } from '../api'
import ChangeItem from './ChangeItem.vue'

let calls: { method: string; url: string; body?: unknown }[]
beforeEach(() => {
  calls = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET'
      calls.push({ method, url, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      if (method === 'GET') {
        return Response.json({ patch: 'diff --git a/agents/dev.md b/agents/dev.md\n--- a/agents/dev.md\n+++ b/agents/dev.md\n@@ -1 +1 @@\n-old\n+new\n' })
      }
      return new Response(null, { status: 204 })
    }),
  )
})
afterEach(() => vi.unstubAllGlobals())

const change: Change = { kind: 'agent', name: 'dev', origin: 'shared', path: '/h/.minimill/agents/dev.md', state: 'modified', current: 'sha256:new', accepted: 'sha256:old' }
const flush = () => new Promise((r) => setTimeout(r))

describe('ChangeItem', () => {
  it('loads the diff when opened, and accepts the version you saw', async () => {
    const w = mount(ChangeItem, { props: { project: 'app', change } })
    expect(calls).toEqual([])
    expect(w.get('.trigger').text()).toBe('Agent dev changed')
    expect(w.text()).not.toContain(change.path)
    await w.find('.trigger').trigger('click')
    await flush()
    expect(calls[0]).toMatchObject({ method: 'GET', url: '/api/projects/app/changes/agent/dev/diff' })
    expect(w.html()).toContain('dev.md')
    await w.get('[aria-label="Accept dev"]').trigger('click')
    await flush()
    expect(calls[1]).toEqual({ method: 'POST', url: '/api/projects/app/accept', body: { kind: 'agent', name: 'dev', hash: 'sha256:new' } })
    expect(w.emitted('changed')).toHaveLength(1)
  })

  it('declines only once you confirm', async () => {
    const w = mount(ChangeItem, { props: { project: 'app', change }, global: { stubs: { AlertDialogPortal: { template: '<slot />' } } } })
    await w.get('[aria-label="Decline dev"]').trigger('click')
    await flush()
    expect(calls).toEqual([])
    expect(w.get('.dialog').text()).toContain('The version you accepted is put back')
    await w.get('.dialog .negative').trigger('click')
    await flush()
    expect(calls).toEqual([{ method: 'POST', url: '/api/projects/app/decline', body: { kind: 'agent', name: 'dev', hash: 'sha256:new' } }])
    expect(w.emitted('changed')).toHaveLength(1)
  })

  it("can't accept a version with problems", () => {
    const broken = { ...change, problems: [{ Field: 'runtime', Message: 'unknown runtime' }, { Message: 'just a warning', Warning: true }] }
    const w = mount(ChangeItem, { props: { project: 'app', change: broken } })
    expect(w.get('[aria-label="Accept dev"]').attributes('disabled')).toBeDefined()
    expect(w.get('[aria-label="Decline dev"]').attributes('disabled')).toBeUndefined()
    expect(w.text()).toContain('runtime: unknown runtime')
    expect(w.text()).toContain('1 warning')
  })
})
