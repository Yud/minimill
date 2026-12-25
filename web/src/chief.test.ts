import { describe, expect, it } from 'vitest'
import type { ChiefMessage, Proposal } from './api'
import { activity, chiefProject,forgetNewChat, latestOpenWorkflow, newChatTopic, openInEditor, shownMessages, takeDraft } from './chief'

const projects = [
  { id: 'prj_shop', name: 'shop', path: '/s' },
  { id: 'prj_broken', name: 'broken', path: '/b', broken: 'gone' },
  { id: 'prj_api', name: 'api', path: '/a' },
]

describe('chiefProject', () => {
  it("prefers the page's project, then the remembered one, then the first that works", () => {
    expect(chiefProject('prj_api', 'prj_shop', projects)).toBe('prj_api')
    expect(chiefProject(undefined, 'prj_api', projects)).toBe('prj_api')
    expect(chiefProject('prj_broken', null, projects)).toBe('prj_shop')
    expect(chiefProject('gone', 'gone', projects)).toBe('prj_shop')
    expect(chiefProject(undefined, null, [])).toBe('')
  })
})

const wf = (diff: string, hash?: string): Proposal => ({
  kind: 'workflow',
  name: 'fix',
  summary: 's',
  diff,
  status: 'open',
  workflow: { origin: 'project', files: [{ path: 'workflow.yaml', content: 'name: fix\n' }], hash },
})

describe('openInEditor', () => {
  it('opens a changed workflow in its editor, and a new one as new, with the draft for the editor to take once', () => {
    expect(openInEditor('shop', wf('--- a/workflow.yaml\n+++ b/workflow.yaml\n', 'v1'))).toEqual({
      path: '/workflows/edit',
      query: { project: 'shop', name: 'fix' },
    })
    expect(takeDraft('workflow', 'api', 'fix')).toBeUndefined() // another project's editor
    expect(takeDraft('workflow', 'shop', 'fix')?.files[0]?.content).toBe('name: fix\n')
    expect(takeDraft('workflow', 'shop', 'fix')).toBeUndefined()

    // Customizing a built-in: no hash, but there's an old side.
    expect(openInEditor('shop', wf('--- a/workflow.yaml\n')).path).toBe('/workflows/edit')
    expect(openInEditor('shop', wf('--- /dev/null\n+++ b/workflow.yaml\n'))).toEqual({ path: '/workflows/new', query: { project: 'shop' } })
    expect(takeDraft('workflow', 'shop')?.name).toBe('fix')
  })

  it('opens agents and settings', () => {
    const agent: Proposal = {
      kind: 'agent',
      name: 'implementer',
      summary: 's',
      diff: '--- /dev/null\n',
      status: 'open',
      agent: { name: 'implementer', origin: 'project', instructions: 'Be terse.' },
    }
    expect(openInEditor('shop', agent).path).toBe('/agents/new')
    expect(takeDraft('workflow', 'shop')).toBeUndefined()
    expect(takeDraft('agent', 'shop')?.agent.instructions).toBe('Be terse.')
    expect(openInEditor('shop', { kind: 'settings', name: 'shop', summary: '', diff: '', status: 'open' })).toEqual({
      path: '/settings',
      query: { project: 'shop' },
    })
  })
})

const m = (role: ChiefMessage['role'], text = '', act = ''): ChiefMessage => ({ id: role + text, at: '', role, text, activity: act })

describe('activity', () => {
  it('says what the agent is doing until it writes', () => {
    expect(activity([m('user', 'hi'), m('assistant')], true)).toBe('Thinking')
    expect(activity([m('user', 'hi'), m('assistant', '', 'get_workflow')], true)).toBe('get_workflow')
    expect(activity([m('user', 'hi'), m('assistant', 'Reading')], true)).toBe('')
    expect(activity([m('user', 'hi'), m('assistant', 'x')], false)).toBe('')
  })
  it('hides empty answers', () => {
    expect(shownMessages([m('user', 'hi'), m('assistant'), m('proposal')]).map((x) => x.role)).toEqual(['user', 'proposal'])
  })
})

describe('newChatTopic', () => {
  const store = () => {
    const m = new Map<string, string>()
    return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), removeItem: (k: string) => void m.delete(k) }
  }
  it('keeps one per project and source until forgotten', () => {
    const s = store()
    const a = newChatTopic('shop', '', s)
    expect(a).toMatch(/^new:[a-z0-9]{12}$/)
    expect(newChatTopic('shop', '', s)).toBe(a)
    expect(newChatTopic('shop', 'fix', s)).not.toBe(a)
    forgetNewChat('shop', '', s)
    expect(newChatTopic('shop', '', s)).not.toBe(a)
  })
})

describe('latestOpenWorkflow', () => {
  const prop = (id: string, kind: 'workflow' | 'agent', status: 'open' | 'applied') =>
    ({ id, at: '', role: 'proposal', proposal: { kind, name: 'x', summary: '', diff: '', status } }) as const
  it('finds the newest open workflow proposal', () => {
    expect(latestOpenWorkflow([prop('1', 'workflow', 'open'), prop('2', 'workflow', 'applied'), prop('3', 'agent', 'open')])?.id).toBe('1')
    expect(latestOpenWorkflow([prop('1', 'workflow', 'applied')])).toBeUndefined()
  })
})
