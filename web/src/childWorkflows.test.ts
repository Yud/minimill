import { describe, expect, it } from 'vitest'
import type { WorkflowDef, WorkflowStep } from './api'
import { childWorkflows } from './childWorkflows'

const step = (s: Partial<WorkflowStep> & Pick<WorkflowStep, 'id' | 'kind'>): WorkflowStep => ({ pos: { File: 'workflow.yaml', Line: 1, Column: 1 }, ...s })

const ship: WorkflowDef = {
  name: 'ship',
  source: { origin: 'project', path: '/p' },
  steps: [
    step({ id: 'work', kind: 'agent', agent: { agent: 'implementer' } }),
    step({ id: 'tests', kind: 'uses', uses: { workflow: 'test', repeat: { until: 'output.passed', max: 3 } } }),
    step({
      id: 'check',
      kind: 'branch',
      branch: [
        { name: 'risky', when: 'steps.work.output.risky', step: step({ id: 'check.case1', kind: 'uses', uses: { workflow: 'review' } }) },
        { when: 'false', end: 'nothing' },
        { else: true, step: step({ id: 'check.case3', kind: 'uses', uses: { workflow: 'test' } }) },
      ],
    }),
    step({
      id: 'follow',
      kind: 'route',
      route: {
        on: [
          { event: 'code_host.pr.checks_failed', run: 'fix-ci' },
          { event: 'code_host.pr.review', if: "event.payload.state == 'changes_requested'", run: 'address-review' },
          { every: '1h', run: 'check-pr' },
        ],
        done_when: ['merged', 'closed'],
      },
    }),
  ],
}

describe('child workflows', () => {
  it('lists each child once, with every place it runs, in step order', () => {
    const got = childWorkflows(ship)
    expect(got.map((c) => c.workflow)).toEqual(['test', 'review', 'fix-ci', 'address-review', 'check-pr'])
    expect(got[0]!.calls).toEqual([
      { step: 'tests', kind: 'step', after: 'work', repeatUntil: 'output.passed' },
      { step: 'check.case3', kind: 'case', branch: 'check', when: '' },
    ])
    expect(got[1]!.calls).toEqual([{ step: 'risky', kind: 'case', branch: 'check', when: 'steps.work.output.risky' }])
    expect(got[3]!.calls[0]).toMatchObject({ step: 'follow', kind: 'route', event: 'code_host.pr.review', if: "event.payload.state == 'changes_requested'", doneWhen: ['merged', 'closed'] })
    expect(got[4]!.calls[0]).toMatchObject({ kind: 'route', every: '1h' })
  })

  it('has none for a workflow without uses or route steps, or none parsed', () => {
    expect(childWorkflows({ ...ship, steps: [ship.steps[0]!] })).toEqual([])
    expect(childWorkflows(undefined)).toEqual([])
  })

  it('a first step runs after nothing', () => {
    expect(childWorkflows({ ...ship, steps: [ship.steps[1]!] })[0]!.calls[0]!.after).toBe('')
  })
})
