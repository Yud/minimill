import { describe, expect, it } from 'vitest'
import type { EventInfo, Trigger } from './api'
import {
  sameInputRuns,
  byLink,
  canTrigger,
  ticketWords,
  triggersOf,
  defaultInputs,
  everyWords,
  fieldsOf,
  folderWords,
  loginSource,
  forSave,
  paramsOf,
  fromExpression,
  inputField,
  newTrigger,
  fitWorkItem,
  quote,
  relative,
  toExpression,
  triggerWords,
  type Field,
} from './triggers'

const fields: Field[] = fieldsOf({
  type: 'object',
  properties: {
    key: { type: 'string', description: 'the key' },
    url: { type: 'string' },
    status: { type: 'string' },
    labels: { type: 'array', items: { type: 'string' } },
  },
})

describe('fieldsOf', () => {
  it('lists fields with their types', () => {
    expect(fields.map((f) => [f.name, f.type])).toEqual([
      ['key', 'string'],
      ['url', 'string'],
      ['status', 'string'],
      ['labels', 'list of string'],
    ])
    expect(fields[0]!.description).toBe('the key')
    expect(fieldsOf(undefined)).toEqual([])
  })
})

describe('filter rows', () => {
  it('write an expression', () => {
    expect(
      toExpression(
        [
          { field: 'labels', op: 'includes', value: 'agent-ready' },
          { field: 'status', op: 'is', value: 'To Do' },
          { field: 'status', op: 'is_not', value: "it's" },
          { field: 'key', op: 'contains', value: 'ACME' },
        ],
        fields,
      ),
    ).toBe(
      "'agent-ready' in event.payload.labels and event.payload.status == 'To Do' and event.payload.status != 'it\\'s' and 'ACME' in event.payload.key",
    )
  })

  it('fit the operator to the field', () => {
    expect(toExpression([{ field: 'labels', op: 'is', value: 'x' }], fields)).toBe("'x' in event.payload.labels")
    expect(toExpression([{ field: '', op: 'is', value: 'x' }], fields)).toBe('')
  })

  it('round-trip', () => {
    const rows = [
      { field: 'labels', op: 'includes' as const, value: 'a and b' },
      { field: 'status', op: 'is_not' as const, value: "it's \\ here" },
      { field: 'key', op: 'contains' as const, value: 'ACME' },
    ]
    expect(fromExpression(toExpression(rows, fields), fields)).toEqual(rows)
  })

  it("give up on what they can't show", () => {
    expect(fromExpression('', fields)).toEqual([])
    expect(fromExpression("event.payload.status == 'a' or event.payload.status == 'b'", fields)).toBeUndefined()
    expect(fromExpression("event.type == 'x'", fields)).toBeUndefined()
    expect(fromExpression('event.payload.labels | length > 0', fields)).toBeUndefined()
  })

  it('quote', () => {
    expect(quote("a'b\\c")).toBe("'a\\'b\\\\c'")
  })
})

describe('inputs', () => {
  it('reads a field template', () => {
    expect(inputField('{{ event.payload.url }}')).toBe('url')
    expect(inputField('{{event.payload.key}}')).toBe('key')
    expect(inputField('fixed')).toBeUndefined()
    expect(inputField('{{ event.payload.url }} x')).toBeUndefined()
  })

  it('defaults by name, and ticket to url', () => {
    expect(
      defaultInputs(
        [
          { name: 'ticket', type: 'string' },
          { name: 'key', type: 'string' },
          { name: 'base', type: 'string' },
        ],
        fields,
      ),
    ).toEqual({ ticket: '{{ event.payload.url }}', key: '{{ event.payload.key }}', base: '' })
  })
})

describe('triggers', () => {
  const t: Trigger = {
    ...newTrigger('asana.task.assigned'),
    project: 'sandbox',
    workflow: 'ticket-to-pr',
    workflow_id: 'wf_1',
    on: { event: 'asana.task.assigned', if: "'agent-ready' in event.payload.labels", with: { jql: '' } },
    inputs: { ticket: '{{ event.payload.url }}', other: '' },
    when: ' ',
    broken: 'x',
  }

  it('in words', () => {
    expect(triggerWords(t, 'task')).toBe("on sandbox · if 'agent-ready' in labels · If this workflow already ran for this task: Skip")
    expect(triggerWords({ ...t, repeat: 'always', on: { event: 'jira.issue.assigned' } })).toBe('on sandbox · If this workflow already ran for this ticket: Run again')
  })

  it('for saving', () => {
    expect(forSave(t)).toEqual({
      id: '',
      enabled: true,
      workflow: 'wf_1',
      project: 'sandbox',
      on: { event: 'asana.task.assigned', if: "'agent-ready' in event.payload.labels" },
      work_item: { create: true },
      inputs: { ticket: '{{ event.payload.url }}' },
      repeat: 'never',
    })
  })
  it('intervals', () => {
    expect(everyWords(30)).toBe('30 s')
    expect(everyWords(600)).toBe('10 min')
  })
})

describe('words', () => {
  it('relative times', () => {
    const now = Date.parse('2026-12-03T12:00:00Z')
    expect(relative('2026-12-03T11:59:20Z', now)).toBe('40 s ago')
    expect(relative('2026-12-03T12:05:00Z', now)).toBe('in 5 min')
    expect(relative(undefined, now)).toBe('')
  })


  it('folders', () => {
    expect(folderWords('/')).toBe('your settings (~/.minimill)')
    expect(folderWords('/Users/me/work/sandbox')).toBe('~/work/sandbox')
    expect(folderWords('/srv/x')).toBe('/srv/x')
  })

  it('where a login is set, when not in the project', () => {
    expect(loginSource('/Users/me/work/app', '/Users/me/work/app')).toBe('')
    expect(loginSource('/', '/Users/me/work/app')).toBe('set in your settings')
    expect(loginSource('/Users/me/work', '/Users/me/work/app')).toBe('set in a folder config in ~/work')
    expect(loginSource('/Users/me/work', undefined)).toBe('set in a folder config in ~/work')
  })
})

describe('trigger form helpers', () => {
  it('ticket words', () => {
    expect(ticketWords({ key: 'ACME-1', summary: 'Fix it' })).toBe('ACME-1 Fix it')
    expect(ticketWords({ key: 'ACME-1', summary: '' })).toBe('ACME-1')
    expect(ticketWords(undefined)).toBe('')
  })

  it('triggers of a workflow', () => {
    const base = newTrigger('jira.issue.assigned')
    const ts: Trigger[] = [
      { ...base, id: 'a', project: 'p', workflow: 'w', workflow_id: 'wf_1' },
      { ...base, id: 'b', project: 'p', workflow: 'w-old-name', workflow_id: 'wf_1' },
      { ...base, id: 'c', project: 'q', workflow: 'w', workflow_id: 'wf_1' },
      { ...base, id: 'd', project: 'p', workflow: 'w' },
    ]
    expect(triggersOf(ts, 'p', 'w', 'wf_1').map((t) => t.id)).toEqual(['a', 'b', 'd'])
    expect(triggersOf(ts, 'p', 'w').map((t) => t.id)).toEqual(['a', 'd'])
  })

  it('runs with the same input', () => {
    const runs = [
      { id: 'r2', inputs: { ticket: 'https://x/ACME-1', base: 'main' } },
      { id: 'r1', inputs: { ticket: 'https://x/ACME-2', base: 'main' } },
    ]
    expect(sameInputRuns(runs, { ticket: ' https://x/ACME-1 ', base: 'main' }).map((r) => r.id)).toEqual(['r2'])
    expect(sameInputRuns(runs, { base: 'main', ticket: 'https://x/ACME-3' })).toEqual([])
    expect(sameInputRuns(runs, { ticket: '', n: 3 })).toEqual([])
  })
})

describe('triggers on a PR', () => {
  it('find the work item by link, every time, with no key', () => {
    const t = newTrigger('github.checks.completed', 'pr')
    expect(byLink(t)).toBe(true)
    expect(t.repeat).toBe('always')
    const saved = forSave({ ...t, workflow: 'fix-ci', project: 'app' })
    expect(saved.work_item).toEqual({ match: 'links' })
    expect(byLink(newTrigger('jira.issue.assigned'))).toBe(false)
  })
  it('fit the work item rule to the event', () => {
    const ticket = { ...newTrigger('tracker.ticket.changed'), work_item: { match: 'links' } }
    expect(fitWorkItem(ticket, false)).toEqual({ create: true })
    expect(fitWorkItem({ ...ticket, work_item: { key: '{{ event.payload.id }}' } }, false)).toEqual({ key: '{{ event.payload.id }}' })
    expect(fitWorkItem(ticket, true)).toEqual({ match: 'links' })
    const key = '{{ event.payload.id }}'
    const linked = { ...ticket, work_item: { match: 'links', key } }
    expect(fitWorkItem(linked, false)).toEqual({ create: true, key })
    expect(forSave({ ...linked, work_item: fitWorkItem(linked, true) }).work_item).toEqual({ match: 'links', key })
  })
  it('can be added without a query', () => {
    expect(canTrigger({ resource: 'pr' })).toBe(true)
    expect(canTrigger({ query: 'issues.assigned' })).toBe(true)
    expect(canTrigger({})).toBe(false)
  })
})

describe('paramsOf', () => {
  const event: EventInfo = {
    type: 'github.branch.updated',
    interface: 'code_host.branch.updated',
    interface_input: { properties: { branch: {} } },
    query_input: { properties: { branch: {}, extra: {} } },
  }
  it("gives the interface event's parameters, or the connector's own", () => {
    expect(paramsOf('code_host.branch.updated', event)).toBe(event.interface_input)
    expect(paramsOf('github.branch.updated', event)).toBe(event.query_input)
  })
  it('gives none for an interface event that takes none', () => {
    expect(paramsOf('tracker.ticket.assigned', { type: 'jira.issue.assigned', query_input: { properties: { jql: {} } } })).toBeUndefined()
  })
})
