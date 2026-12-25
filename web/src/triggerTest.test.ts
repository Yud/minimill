import { describe, expect, it } from 'vitest'
import type { CurrentTicket, TestSource } from './api'
import { changeableFields, checkBadge, checkValues, hasChangedFields, ticketsOf, valueWords, verdictWords } from './triggerTest'

const ticket = (scope: string, runs: boolean, reason?: string): CurrentTicket => ({
  event: { scope, id: 'e1', type: 'linear.issue.changed', resource: 'linear:ENG-1', payload: { key: 'ENG-1' } },
  runs,
  reason,
  checks: [],
})

describe('triggerTest', () => {
  it('shows a check as a badge', () => {
    expect(checkBadge({ name: 'if', status: 'passed' })).toEqual({ status: 'succeeded', label: 'Passed' })
    expect(checkBadge({ name: 'if', status: 'failed', reason: "if: didn't match" })).toEqual({ status: 'failed', label: 'Failed' })
    expect(checkBadge({ name: 'when', status: 'not_reached' })).toEqual({ status: 'not_reached', label: 'Not reached' })
  })

  it('lists the values a check used', () => {
    const rows = checkValues({
      name: 'if',
      status: 'failed',
      values: { 'event.payload.changed_fields': [], 'event.payload.status': 'Todo', 'event.payload.assignee': null },
    })
    expect(rows).toEqual([
      { label: 'event.payload.changed_fields', value: '[]' },
      { label: 'event.payload.status', value: 'Todo' },
      { label: 'event.payload.assignee', value: 'none' },
    ])
    expect(checkValues({ name: 'age', status: 'passed' })).toEqual([])
    expect(valueWords(3)).toBe('3')
  })

  it('says what the trigger would do', () => {
    expect(verdictWords(ticket('s', true))).toBe('Would start a run')
    expect(verdictWords(ticket('s', false, "if: didn't match"))).toBe("Would skip: if: didn't match")
  })

  it('offers the fields a changed event can report', () => {
    const schema = { properties: { key: {}, status: {}, changed_fields: {} } }
    expect(hasChangedFields(schema)).toBe(true)
    expect(changeableFields(schema)).toEqual(['key', 'status'])
    expect(hasChangedFields({ properties: { key: {} } })).toBe(false)
  })

  it("groups tickets by the source that fetched them", () => {
    const src: TestSource = { connector: 'linear', scope: 'linear@/work', event: 'linear.issue.changed', query: 'issues.assigned', asked_at: '', count: 1 }
    const ts = [ticket('linear@/work', true), ticket('jira@/work', true)]
    expect(ticketsOf(src, ts)).toHaveLength(1)
  })
})
