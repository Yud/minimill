import { describe, expect, it } from 'vitest'
import type { Origin, WorkflowInfo } from './api'
import { defaultView, loadView, saveView, tabItems } from './workflowList'

const wf = (name: string, origin: Origin, startable: boolean): WorkflowInfo => ({ name, startable, source: { origin, path: `/x/${name}` } })

const all = [
  wf('ticket-to-pr', 'builtin', true),
  wf('fix-ci', 'project', false),
  wf('deploy', 'shared', true),
  wf('address-review', 'builtin', false),
  wf('brand-new', 'project', false),
  wf('ship', 'project', true),
]
const isNew = (w: WorkflowInfo) => w.name === 'brand-new'
const names = (ws: WorkflowInfo[]) => ws.map((w) => w.name)

describe('tabItems', () => {
  it('puts startable and new workflows first, children second, each by name', () => {
    expect(names(tabItems(all, 'main', isNew, defaultView()))).toEqual(['brand-new', 'ship'])
    expect(names(tabItems(all, 'children', isNew, defaultView()))).toEqual(['fix-ci'])
  })
  it('searches names, ignoring case and spaces around', () => {
    expect(names(tabItems(all, 'main', isNew, { ...defaultView(), search: ' SHIP ' }))).toEqual(['ship'])
  })
})

describe('loadView and saveView', () => {
  const store = () => {
    const m = new Map<string, string>()
    return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) }
  }
  it('remembers the tab, search and pages', () => {
    const s = store()
    const v = { tab: 'children' as const, search: 'fix', pages: { main: 3, children: 2 } }
    saveView(v, s)
    expect(loadView(s)).toEqual(v)
  })
  it('ignores saved origin filters from older versions', () => {
    const s = store()
    s.setItem('minimill.workflows.view', '{"search":"fix","builtin":true,"project":false}')
    expect(loadView(s)).toEqual({ ...defaultView(), search: 'fix' })
  })
  it('starts from the defaults when nothing or something broken is saved', () => {
    expect(loadView(store())).toEqual(defaultView())
    const s = store()
    s.setItem('minimill.workflows.view', '{"tab":"nope","builtin":"no"')
    expect(loadView(s)).toEqual(defaultView())
  })
})
