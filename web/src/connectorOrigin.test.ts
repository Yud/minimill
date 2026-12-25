import { describe, expect, it } from 'vitest'
import type { ProjectConnector } from './api'
import { availabilityWords, availableConnectors, byName, deletable, deleteWords, notFound, typeWords, waitsForApproval } from './connectorOrigin'

describe('connector origin', () => {
  it('says the type and who can use it', () => {
    expect([typeWords({ origin: 'builtin' }), availabilityWords({ origin: 'builtin' })]).toEqual(['Built-in', 'All projects'])
    expect([typeWords({ origin: 'global' }), availabilityWords({ origin: 'global' })]).toEqual(['Custom', 'All projects'])
    expect([typeWords({ origin: 'project' }), availabilityWords({ origin: 'project' })]).toEqual(['Custom', 'This project'])
  })

  it('keeps a shared project connector as This project', () => {
    expect(availabilityWords({ origin: 'project', also_global: true } as ProjectConnector)).toBe('This project')
  })

  it('waits for approval while a change is there', () => {
    expect(waitsForApproval({ state: 'new' })).toBe(true)
    expect(waitsForApproval({ state: 'modified' })).toBe(true)
    expect(waitsForApproval({})).toBe(false)
    expect(waitsForApproval(undefined)).toBe(false)
  })

  it('lists custom connectors the kinds lack as available', () => {
    const custom: ProjectConnector[] = [
      { name: 'hub', origin: 'builtin' },
      { name: 'tasks', origin: 'project', state: 'new' },
      { name: 'wiki', origin: 'global' },
      { name: 'chat', origin: 'global' },
    ]
    const kinds = [
      { name: 'hub', label: 'Hub' },
      { name: 'wiki', label: 'Wiki' },
    ]
    expect(availableConnectors(kinds, custom, ['chat'])).toEqual([
      { name: 'hub', label: 'Hub' },
      { name: 'wiki', label: 'Wiki' },
      { name: 'tasks', label: 'tasks' },
    ])
    expect(byName(custom).tasks?.origin).toBe('project')
  })

  it('deletes only a custom connector, saying what it removes', () => {
    expect([deletable({ origin: 'builtin' }), deletable({ origin: 'project' }), deletable({ origin: 'global' }), deletable(undefined)]).toEqual([false, true, true, false])
    expect(deleteWords({ origin: 'global' })).toContain('all projects')
    expect(deleteWords({ origin: 'project', also_global: true })).toContain('shared with all projects then applies')
    expect(deleteWords({ origin: 'project' })).toContain('git')
  })

  it('finds a configured connector missing once the list is loaded', () => {
    const origins = byName([{ name: 'github', origin: 'builtin' }])
    expect(notFound(origins, 'bucket')).toBe(true)
    expect(notFound(origins, 'github')).toBe(false)
    expect(notFound({}, 'bucket')).toBe(false)
  })
})
