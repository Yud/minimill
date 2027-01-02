import { beforeEach, describe, expect, it, vi } from 'vitest'

const changes = vi.fn()
vi.mock('./api', () => ({ api: { changes: (id: string) => changes(id) } }))

import type { Change } from './api'
import { changeCounts, hasChanges, refreshChangeCounts, setChanges } from './changes'

const agent = { kind: 'agent', origin: 'project' } as Change
const projects = [
  { id: 'prj_a', name: 'a', path: '/w/a' },
  { id: 'prj_b', name: 'b', path: '/w/b' },
  { id: 'prj_c', name: 'c', path: '/w/c', broken: 'gone' },
]

beforeEach(() => {
  changeCounts.value = {}
  changes.mockReset()
})

describe('change counts', () => {
  it('counts each usable project on its own', async () => {
    changes.mockImplementation(async (id: string) => ({ data: id === 'prj_b' ? [agent, agent] : [] }))
    await refreshChangeCounts(projects)
    expect(hasChanges(changeCounts.value, 'prj_a')).toBe(false) // badge hidden
    expect(hasChanges(changeCounts.value, 'prj_b')).toBe(true) // switcher marks it
    expect(changes).not.toHaveBeenCalledWith('prj_c')
  })
  it('counts agents apart from everything else', async () => {
    changes.mockResolvedValue({ data: [
      { kind: 'workflow', origin: 'project' },
      { kind: 'agent', origin: 'project' },
      { kind: 'workflow', origin: 'shared' },
      { kind: 'agent', origin: 'shared' },
      { kind: 'connector', origin: 'shared' },
    ] })
    await refreshChangeCounts(projects)
    expect(changeCounts.value.prj_a).toEqual({ workflows: 2, agents: 1 })
  })
  it('drops the count when the last change is accepted', () => {
    setChanges('prj_a', [agent])
    expect(hasChanges(changeCounts.value, 'prj_a')).toBe(true)
    setChanges('prj_a', [])
    expect(hasChanges(changeCounts.value, 'prj_a')).toBe(false)
  })
  it('keeps the last count of a project that fails to load', async () => {
    setChanges('prj_a', [agent])
    changes.mockRejectedValue(new Error('x'))
    await refreshChangeCounts(projects)
    expect(changeCounts.value.prj_a).toEqual({ workflows: 0, agents: 1 })
  })
})
