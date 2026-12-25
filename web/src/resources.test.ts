import { describe, expect, it } from 'vitest'
import type { Resource, Step } from './api'
import { createdBy, uniqueResources } from './resources'

const pr: Resource = { ref: 'github:acme/app#7', title: 'PR #7', url: 'https://github.com/acme/app/pull/7', step: 3 }

describe('resources created', () => {
  it('names the step that made one', () => {
    const steps = [{ id: 3, step_id: 'pr' } as Step]
    expect(createdBy(pr, steps)).toBe('Created by step pr')
    expect(createdBy(pr)).toBe('Created by this run')
  })
  it('lists a work item’s resources once, by ref or by url', () => {
    const report: Resource = { title: 'Report', url: 'https://example.com/r', step: 4 }
    expect(uniqueResources([pr, { ...pr, run: 'r2', title: 'PR #7 again' }, report, { ...report }])).toEqual([pr, report])
    expect(uniqueResources()).toEqual([])
  })
})
