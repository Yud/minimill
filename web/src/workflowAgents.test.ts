import { describe, expect, it } from 'vitest'
import type { WorkflowStep } from './api'
import { workflowAgents } from './workflowAgents'

const step = (s: Partial<WorkflowStep> & Pick<WorkflowStep, 'id' | 'kind'>): WorkflowStep => ({ pos: { File: 'workflow.yaml', Line: 1, Column: 1 }, ...s })

describe('workflowAgents', () => {
  it('lists each agent once, with the steps that run it', () => {
    const got = workflowAgents({
      name: 'ship',
      source: { origin: 'project', path: '/p' },
      steps: [
        step({ id: 'work', kind: 'agent', agent: { agent: 'implementer', prompt_file: 'prompts/implement.md' } }),
        step({ id: 'tests', kind: 'shell', shell: { command: 'make test' } }),
        step({
          id: 'check',
          kind: 'branch',
          branch: [
            { name: 'risky', when: 'true', step: step({ id: 'check.case1', kind: 'agent', agent: { agent: 'reviewer' } }) },
            { else: true, step: step({ id: 'check.case2', kind: 'agent', agent: { agent: 'implementer' } }) },
          ],
        }),
      ],
    })
    expect(got).toEqual([
      { agent: 'implementer', calls: [{ step: 'work', prompt: 'prompts/implement.md' }, { step: 'check.case2', prompt: undefined }] },
      { agent: 'reviewer', calls: [{ step: 'risky', prompt: undefined }] },
    ])
  })

  it('is empty without a workflow', () => {
    expect(workflowAgents(undefined)).toEqual([])
  })
})
