import { describe, expect, it } from 'vitest'
import type { Step } from './api'
import { railRows } from './rail'
import { stepLabel } from './steps'

const step = (id: number, step_id: string, extra: Partial<Step> = {}): Step => ({
  id,
  step_id,
  workflow: 'w',
  kind: 'shell',
  status: 'succeeded',
  attempts: 1,
  ...extra,
})

const steps = [
  step(1, 'prepare', { kind: 'prepare' }),
  step(2, 'implement', { kind: 'agent' }),
  step(3, 'tests', { kind: 'uses', status: 'running' }),
  step(4, 'run_tests', { parent: 3, round: 1, status: 'failed' }),
  step(5, 'fix', { parent: 3, round: 1, kind: 'agent' }),
  step(6, 'run_tests', { parent: 3, round: 2 }),
  step(7, 'fix', { parent: 3, round: 2, kind: 'agent', status: 'waiting' }),
]
const definition = {
  workflow: 'w',
  workflows: { w: { steps: [{ id: 'implement', kind: 'agent' }, { id: 'tests', kind: 'uses' }, { id: 'approve', kind: 'ask_human' }] } },
}
const keys = (rows: ReturnType<typeof railRows>) => rows.map((r) => `${r.key}@${r.depth}`)

describe('railRows', () => {
  it('collapses earlier rounds, opens the latest, and lists steps not reached', () => {
    const rows = railRows(steps, definition)
    expect(keys(rows)).toEqual(['s1@0', 's2@0', 's3@0', 'r3.1@1', 'r3.2@1', 's6@2', 's7@2', 'papprove@0'])
    expect(rows[3]).toMatchObject({ type: 'round', status: 'failed', collapsed: true, of: 2 })
    expect(rows[4]).toMatchObject({ status: 'waiting', collapsed: false })
  })

  it('opens and closes rounds on request', () => {
    const rows = railRows(steps, definition, { open: new Set(['r3.1']), closed: new Set(['r3.2']) })
    expect(keys(rows)).toEqual(['s1@0', 's2@0', 's3@0', 'r3.1@1', 's4@2', 's5@2', 'r3.2@1', 'papprove@0'])
  })
})

describe('a route step', () => {
  const route = [
    step(1, 'follow', { kind: 'route', status: 'waiting' }),
    step(2, 'follow.on1', {
      parent: 1,
      round: 1,
      kind: 'route_case',
      output: { workflow: 'fix-ci', event: { type: 'github.checks.completed', resource: 'github:acme/app#4' } },
    }),
    step(3, 'check', { parent: 2 }),
    step(4, 'follow.skipped', { parent: 1, round: 2, kind: 'route_case', status: 'skipped', output: { event: { type: 'github.checks.completed' } } }),
    step(5, 'follow.on3', { parent: 1, round: 3, kind: 'route_case', status: 'running', output: { workflow: 'check-pr', timer: '6h' } }),
  ]

  it('lists one row per event, not rounds', () => {
    const rows = railRows(route, undefined)
    expect(rows.map((r) => r.type)).toEqual(['step', 'step', 'step', 'step', 'step'])
    expect(rows.map((r) => r.depth)).toEqual([0, 1, 2, 1, 1])
  })

  it('names each row by what woke it', () => {
    expect(route.map(stepLabel)).toEqual([
      'follow',
      'github.checks.completed on github:acme/app#4 → fix-ci',
      'check',
      'github.checks.completed · not handled',
      'every 6h → check-pr',
    ])
  })

  it('says when a row ran a failed child again', () => {
    const again = step(6, 'follow.on1', { parent: 1, round: 4, kind: 'route_case', status: 'succeeded', output: { workflow: 'fix-ci', retry: true, event: { type: 'github.checks.completed' } } })
    expect(stepLabel(again)).toBe('github.checks.completed → fix-ci · retried')
  })
})
