import { describe, expect, it } from 'vitest'
import type { Step } from './api'
import { agentOf, canSkip, inRepeat, runBase, runStrict, stepTree } from './steps'

const step = (id: number, step_id: string, extra: Partial<Step> = {}): Step => ({
  id,
  step_id,
  workflow: 'w',
  kind: 'shell',
  status: 'succeeded',
  attempts: 1,
  ...extra,
})

describe('stepTree', () => {
  const steps = [
    step(1, 'implement', { kind: 'agent' }),
    step(2, 'tests', { kind: 'uses' }),
    step(3, 'run_tests', { parent: 2, round: 1, status: 'failed' }),
    step(4, 'fix', { parent: 2, round: 1, kind: 'agent' }),
    step(5, 'run_tests', { parent: 2, round: 2 }),
    step(6, 'open_pr', { status: 'superseded' }),
    step(7, 'open_pr', { status: 'running' }),
  ]

  it('nests children under their parent, by round', () => {
    const tree = stepTree(steps)
    expect(tree.map((n) => n.step.id)).toEqual([1, 2, 7])
    const tests = tree[1]!
    expect(tests.rounds.map((r) => [r.round, r.children.map((c) => c.step.id)])).toEqual([
      [1, [3, 4]],
      [2, [5]],
    ])
  })

  it('hides steps replaced by a retry unless asked', () => {
    expect(stepTree(steps, true).map((n) => n.step.id)).toEqual([1, 2, 6, 7])
  })
})

describe('agentOf', () => {
  const definition = {
    workflows: {
      w: {
        steps: [
          { id: 'implement', agent: { agent: 'implementer' } },
          { id: 'fix', branch: [{ step: { id: 'fix.case1', agent: { agent: 'fixer' } } }] },
        ],
      },
    },
  }
  it('finds the agent of a step and of a branch case', () => {
    expect(agentOf(definition, step(1, 'implement', { kind: 'agent' }))).toBe('implementer')
    expect(agentOf(definition, step(2, 'fix.case1', { kind: 'agent' }))).toBe('fixer')
    expect(agentOf(definition, step(3, 'other'))).toBeUndefined()
  })
})

describe('runBase', () => {
  it('reads the base the prepare step recorded', () => {
    expect(runBase([step(1, 'ticket'), step(2, 'prepare', { kind: 'prepare', output: { base: 'dev' } })])).toBe('dev')
    expect(runBase([step(1, 'prepare', { kind: 'prepare', status: 'failed' })])).toBeUndefined()
    expect(runBase([step(1, 'ticket')])).toBeUndefined()
  })
})

describe('runStrict', () => {
  it('reads strict mode from the settings the run started with', () => {
    expect(runStrict({ settings: { strict: true } })).toBe(true)
    expect(runStrict({ settings: {} })).toBe(false)
    expect(runStrict(undefined)).toBe(false)
  })
})

describe('skipping a running step', () => {
  it('is for agent and shell steps, while they run', () => {
    expect(canSkip(step(1, 'a', { kind: 'agent', status: 'running' }))).toBe(true)
    expect(canSkip(step(1, 'a', { kind: 'shell', status: 'running' }))).toBe(true)
    expect(canSkip(step(1, 'a', { kind: 'agent', status: 'waiting' }))).toBe(false)
    expect(canSkip(step(1, 'a', { kind: 'branch', status: 'running' }))).toBe(false)
  })

  it('knows a step inside a repeat, not one inside a route', () => {
    const steps = [
      step(1, 'tests', { kind: 'uses' }),
      step(2, 'fix', { parent: 1, round: 2, kind: 'branch' }),
      step(3, 'fix.case1', { parent: 2, kind: 'agent' }),
      step(4, 'follow', { kind: 'route' }),
      step(5, 'follow.1', { parent: 4, round: 1, kind: 'route_case' }),
      step(6, 'once', { kind: 'uses' }),
      step(7, 'agent', { parent: 6, kind: 'agent' }),
    ]
    expect(steps.map((s) => inRepeat(s, steps))).toEqual([false, true, true, false, false, false, false])
    expect(inRepeat(undefined, steps)).toBe(false)
  })
})
