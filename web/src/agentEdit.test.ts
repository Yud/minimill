import { describe, expect, it } from 'vitest'
import { affectsNote, agentEdit, externalMCPsHelp, groupOn, groupSummary, lowestLimit, partOn, setOff, toolGroups, wholeNumber, type AgentForm } from './agentEdit'
import type { AgentToolGroup } from './api'

const form: AgentForm = {
  origin: 'project',
  description: ' Reviews ',
  runtime: '',
  model: '',
  maxRunning: '',
  disableExternalMCPs: false,
  disableTools: [],
  instructions: 'Review it.',
}

describe('agentEdit', () => {
  it("keeps the agent's disabled tools when you edit it on the page", () => {
    const e = agentEdit({ ...form, disableTools: ['notion.write', 'minimill.ask_human'], instructions: 'Review it carefully.' }, 'h1')
    expect(e.disable_tools).toEqual(['notion.write', 'minimill.ask_human'])
    expect(e.instructions).toBe('Review it carefully.')
    expect(e.hash).toBe('h1')
    expect(e.description).toBe('Reviews')
  })
  it('leaves disable_tools out when everything is on', () => {
    expect(agentEdit(form).disable_tools).toBeUndefined()
  })
  it('saves disable_external_mcps only when on', () => {
    expect(agentEdit(form).disable_external_mcps).toBeUndefined()
    expect(agentEdit({ ...form, disableExternalMCPs: true }).disable_external_mcps).toBe(true)
  })
})

it('wholeNumber takes only whole numbers above 0', () => {
  expect(wholeNumber('3')).toBe(3)
  expect(wholeNumber('10')).toBe(10)
  expect(wholeNumber('')).toBe('')
  expect(['0', '-1', '1.5', '1e3', 'x', ' 2'].map(wholeNumber)).toEqual(Array(6).fill(undefined))
})

it('lowestLimit is the one that binds', () => {
  expect(lowestLimit([{ max: 4 }, { max: 1 }])).toBe(1)
  expect(lowestLimit([])).toBeUndefined()
  expect(lowestLimit(undefined)).toBeUndefined()
})

describe('externalMCPsHelp', () => {
  it('says what a runtime still loads', () => {
    expect(externalMCPsHelp('claude-code')).not.toContain('still loads')
    expect(externalMCPsHelp('grok')).toContain('~/.grok/config.toml')
    expect(externalMCPsHelp('codex')).toContain('~/.codex/config.toml')
  })
})

const groups: AgentToolGroup[] = [
  { id: 'minimill', label: 'Minimill', parts: [{ id: 'ask_human', label: 'Ask you a question', tools: ['ask_human'] }, { id: 'pause', label: 'Pause until something happens', tools: ['wait_for', 'list_events'] }] },
  { id: 'linear', label: 'Linear', tools: ['linear_ticket_get'] },
  { id: 'notion', label: 'Notion', parts: [{ id: 'read', label: 'Read', tools: ['notion_page_get'] }, { id: 'write', label: 'Write', tools: ['notion_page_update'] }] },
]

describe('tool switches', () => {
  const [mm, linear, notion] = groups as [AgentToolGroup, AgentToolGroup, AgentToolGroup]
  it('are all on by default', () => {
    expect(groups.every((g) => groupOn([], g))).toBe(true)
    expect(notion.parts!.every((p) => partOn([], notion, p))).toBe(true)
  })
  it('turn a connector off with its parts', () => {
    const off = setOff([], 'notion', true)
    expect(groupOn(off, notion)).toBe(false)
    expect(notion.parts!.some((p) => partOn(off, notion, p))).toBe(false)
    expect(groupOn(off, linear)).toBe(true)
  })
  it('turn only Write off', () => {
    const off = setOff([], 'notion.write', true)
    expect(groupOn(off, notion)).toBe(true)
    expect(partOn(off, notion, notion.parts![0]!)).toBe(true)
    expect(partOn(off, notion, notion.parts![1]!)).toBe(false)
  })
  it('turn a Minimill tool off', () => {
    const off = setOff([], 'minimill.ask_human', true)
    expect(partOn(off, mm, mm.parts![0]!)).toBe(false)
    expect(partOn(off, mm, mm.parts![1]!)).toBe(true)
  })
  it('sum up a closed row', () => {
    expect(groupSummary([], notion)).toBe('')
    expect(groupSummary(['notion.write'], notion)).toBe('1 of 2 on')
    expect(groupSummary(['notion', 'notion.write'], notion)).toBe('Off')
    expect(groupSummary([], linear)).toBe('')
  })
  it("keep a shared agent's choices for connectors this project lacks", () => {
    const off = setOff(['jira', 'jira.write'], 'notion.write', true)
    expect(off).toEqual(['jira', 'jira.write', 'notion.write'])
    expect(setOff(off, 'notion.write', false)).toEqual(['jira', 'jira.write'])
  })
})

describe('toolGroups', () => {
  it("leaves out Minimill's own tools for the chief of staff", () => {
    expect(toolGroups(groups, 'chief-of-staff').map((g) => g.id)).toEqual(['linear', 'notion'])
    expect(toolGroups(groups, 'reviewer')).toEqual(groups)
  })
})

describe('affectsNote', () => {
  it("says a project's agent changes only this project", () => {
    const note = affectsNote('project', 'shop')
    expect(note).toContain('only this project')
    expect(note).toContain('shop')
    expect(note).not.toContain('every project')
  })
  it('says a shared agent changes every project that uses it', () => {
    expect(affectsNote('shared', 'shop')).toContain('every project that uses this agent')
  })
})
