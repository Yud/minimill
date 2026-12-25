import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Trigger, TriggerDecision, TriggerTest as Test } from '../api'
import TriggerTest from './TriggerTest.vue'

const dryRun: Test = {
  sources: [
    { connector: 'linear', scope: 'linear@/work', event: 'linear.issue.changed', account: 'Sam Rivera (sam@example.com)', query: 'issues.assigned', asked_at: new Date().toISOString(), count: 1 },
    { connector: 'jira', scope: 'jira@/work', event: 'jira.issue.changed', query: 'issues.assigned', asked_at: new Date().toISOString(), count: 0, error: 'jira says 401' },
  ],
  tickets: [
    {
      event: { scope: 'linear@/work', id: 'e1', type: 'linear.issue.changed', resource: 'linear:ENG-1', payload: { key: 'ENG-1', summary: 'Add a sleep step', status: 'Todo', changed_fields: [] } },
      runs: false,
      reason: "if: didn't match",
      checks: [
        { name: 'config', status: 'passed' },
        { name: 'if', status: 'failed', reason: "if: didn't match", expr: "'status' in event.payload.changed_fields", values: { 'event.payload.changed_fields': [] } },
        { name: 'work_item', status: 'not_reached' },
      ],
    },
  ],
}
const recent: TriggerDecision[] = [
  { outcome: 'started', run: 'run_1', decided_at: new Date().toISOString(), event: dryRun.tickets[0]!.event, checks: [{ name: 'start', status: 'passed', run: 'run_1' }] },
]

let asked: { url: string; body?: unknown }[]
beforeEach(() => {
  asked = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      asked.push({ url, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      return Response.json(url.includes('/decisions') ? { decisions: recent } : dryRun)
    }),
  )
})
afterEach(() => {
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

const trigger: Trigger = { id: 'trg_todo', enabled: true, workflow: 'ticket-to-pr', project: 'prj_a', on: { event: 'tracker.ticket.changed' }, work_item: {} }
const schema = { properties: { key: {}, status: {}, changed_fields: {} } }

describe('TriggerTest', () => {
  it('shows what was fetched, every check and the recent events', async () => {
    const w = mount(TriggerTest, { props: { trigger, payloadSchema: schema }, global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } } })
    await flushPromises()
    const text = w.text()
    expect(text).toContain('Sam Rivera (sam@example.com)')
    expect(text).toContain('jira says 401')
    expect(text).toContain("Would skip: if: didn't match")
    expect(w.find('[data-check="if"]').text()).toContain('Failed')
    expect(w.find('[data-check="if"]').text()).toContain('event.payload.changed_fields: []')
    expect(w.find('[data-check="work_item"]').text()).toContain('Not reached')
    expect(text).toContain('Recent events')
    expect(text).toContain('run_1')
    expect(asked[0]!.body).toMatchObject({ trigger: { id: 'trg_todo' }, changed: [] })
  })

  it('pretends the fields you pick changed', async () => {
    const w = mount(TriggerTest, { props: { trigger: { ...trigger, id: '' }, payloadSchema: schema }, global: { stubs: { RouterLink: true } } })
    await flushPromises()
    expect(w.text()).not.toContain('Recent events')
    const status = w.findAll('button[role="checkbox"]')[1]!
    await status.trigger('click')
    await flushPromises()
    expect(asked.at(-1)!.body).toMatchObject({ changed: ['status'] })
  })
})
