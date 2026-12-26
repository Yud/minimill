import { describe, expect, it } from 'vitest'
import type { Kinds, Step } from './api'
import { abilityWords, connectorLabel, connectorNoun, hasEvents, eventNoun, eventSource, implementers, servedWords, ticketSummary } from './kinds'

// Made-up vendors: the helpers go by what manifests say, never by names.
const kinds: Kinds = {
  connectors: [
    {
      name: 'tasks', label: 'Tasks', config: [], credential: { help: '' }, auth: ['token'], implements: ['tracker'],
      nouns: { task: { noun: 'task', plural: 'tasks' } },
      events: { 'tasks.task.assigned': { resource: 'task', interface: 'tracker.ticket.assigned' } },
      operations: { 'tracker.ticket.get': 'task.get' },
    },
    {
      name: 'hub', label: 'Hub', config: [], credential: { help: '' }, auth: ['token'], implements: ['code_host'],
      nouns: { mr: { noun: 'MR', plural: 'MRs' }, issue: { noun: 'issue', plural: 'issues' } },
      events: { 'hub.mr.merged': { resource: 'mr', interface: 'code_host.pr.merged' }, 'hub.branch.updated': { interface: 'code_host.branch.updated', no_key: true }, 'hub.mr.opened': { interface: 'code_host.pr.opened' } },
      operations: { 'code_host.pr.open': 'mr.open' },
    },
  ],
  interfaces: [
    { name: 'tracker', description: '', label: 'Tracker', question: '', noun: 'ticket', events: [] },
    { name: 'code_host', description: '', label: 'Code host', question: '', noun: 'PR', events: [] },
  ],
}

describe('kinds', () => {
  it('names connectors and their items from their manifests', () => {
    expect(connectorLabel(kinds, 'hub')).toBe('Hub')
    expect(connectorLabel(kinds, 'gone')).toBe('gone')
    expect(eventNoun(kinds, 'hub.mr.merged')).toBe('MR')
    expect(eventNoun(kinds, 'tasks.task.assigned')).toBe('task')
    expect(eventNoun(kinds, 'code_host.pr.merged')).toBe('PR')
    expect(eventNoun(kinds, 'tracker.ticket.assigned')).toBe('ticket')
    expect(eventNoun(kinds, 'hub.mr.opened')).toBe('PR')
    expect(eventNoun(kinds, 'code_host.pr.opened')).toBe('PR')
    expect(eventNoun(kinds, 'hub.branch.updated')).toBe('event')
    expect(eventNoun(kinds, 'code_host.branch.updated')).toBe('event')
    expect(eventNoun(undefined, 'tasks.task.assigned')).toBe('ticket')
    expect(connectorNoun(kinds, 'tasks')).toBe('task')
    expect(connectorNoun(kinds, 'hub')).toBe('ticket') // two kinds of item
    expect(eventSource(kinds, 'tracker.ticket.assigned')).toBe('any tracker')
    expect(eventSource(kinds, 'hub.mr.merged')).toBe('Hub')
    expect(implementers(kinds, 'code_host').map((k) => k.name)).toEqual(['hub'])
  })

  it("takes the ticket's summary from the step that read it", () => {
    const step = (id: number, output: unknown, more: Partial<Step> = {}) =>
      ({ id, step_id: 's', workflow: 'w', kind: 'action', status: 'succeeded', attempts: 1, output, ...more }) as Step
    const read = { key: '12', url: 'u', summary: 'Add --json' }
    expect(ticketSummary([step(1, { summary: 'not a ticket' }), step(2, read, { action: 'tracker.ticket.get', served_by: 'tasks.task.get' })], kinds)).toBe('Add --json')
    // A workflow written for one vendor: the operation implementing it.
    expect(ticketSummary([step(1, read, { action: 'tasks.task.get', served_by: 'tasks.task.get' })], kinds)).toBe('Add --json')
    expect(ticketSummary([step(1, read, { action: 'tracker.ticket.get', status: 'superseded' })], kinds)).toBeUndefined()
    expect(ticketSummary([step(1, read)], kinds)).toBeUndefined()
  })

  it('says what served an interface call', () => {
    const step = { id: 1, step_id: 'pr', workflow: 'w', kind: 'action', status: 'succeeded', attempts: 1 } as Step
    expect(servedWords(kinds, { ...step, action: 'code_host.pr.open', served_by: 'hub.mr.open' })).toBe('Hub: mr.open')
    expect(servedWords(kinds, { ...step, action: 'hub.mr.open', served_by: 'hub.mr.open' })).toBe('')
  })
})

describe('connectors without events', () => {
  const vault = { ...kinds.connectors[0]!, events: {}, reads: ['note.get'], actions: ['note.add'] }
  it('says whether a connector has events, and what agents can do with one that has none', () => {
    expect(hasEvents(kinds.connectors[0])).toBe(true)
    expect(hasEvents(vault)).toBe(false)
    expect(abilityWords(vault)).toBe('reads note.get · actions note.add')
    expect(abilityWords({ ...vault, actions: [] })).toBe('reads note.get')
    expect(abilityWords({ ...vault, reads: undefined, actions: undefined })).toBe('nothing yet')
  })
})
