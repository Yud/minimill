// Testing a trigger: a dry run's
// checks in words, and which payload fields can be pretended changed.
import type { Check, CurrentTicket, JsonSchema, TestSource } from './api'

export const checkLabels: Record<Check['name'], string> = {
  on: 'On',
  config: 'Config',
  age: 'Age',
  if: 'If',
  work_item: 'Work item',
  repeat: 'Repeat',
  when: 'When',
  inputs: 'Inputs',
  start: 'Start',
}

/** A check's status as StatusBadge shows it: a status and its words. */
export function checkBadge(c: Check): { status: string; label: string } {
  switch (c.status) {
    case 'passed':
      return { status: 'succeeded', label: 'Passed' }
    case 'failed':
      return { status: 'failed', label: 'Failed' }
    default:
      return { status: 'not_reached', label: 'Not reached' }
  }
}

/** A value in a check, in one line: strings as they are, the rest as JSON. */
export function valueWords(v: unknown): string {
  if (v === undefined || v === null) return 'none'
  if (typeof v === 'string') return v
  return JSON.stringify(v)
}

/** A check's values as label and value rows, in the order they came. */
export function checkValues(c: Check): { label: string; value: string }[] {
  return Object.entries(c.values ?? {}).map(([k, v]) => ({ label: k, value: valueWords(v) }))
}

/** What the trigger would do with a ticket, in words. */
export function verdictWords(t: CurrentTicket): string {
  return t.runs ? 'Would start a run' : `Would skip: ${t.reason ?? 'a check failed'}`
}

/** Whether an event's payload says which fields changed: a "changed" event. */
export function hasChangedFields(schema?: JsonSchema): boolean {
  return !!schema?.properties?.changed_fields
}

/** The fields a "changed" event can report changed: every other payload field. */
export function changeableFields(schema?: JsonSchema): string[] {
  return Object.keys(schema?.properties ?? {}).filter((f) => f !== 'changed_fields')
}

/** The tickets a source fetched: they're stored under its scope. */
export function ticketsOf(s: TestSource, tickets: CurrentTicket[]): CurrentTicket[] {
  return tickets.filter((t) => t.event.scope === s.scope)
}
