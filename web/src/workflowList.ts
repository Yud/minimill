// The Workflows page's list: which tab a workflow is in, the search box and
// what the page remembers between visits.
import type { WorkflowInfo } from './api'

export const errorsOf = (w: WorkflowInfo) => (w.problems ?? []).filter((p) => !p.Warning)
// A workflow never accepted isn't loaded yet: it's only its change.
export const isNew = (w: WorkflowInfo) => (w.changes ?? []).some((c) => c.kind === 'workflow' && c.name === w.name && c.state === 'new')

export type Tab = 'main' | 'children'

export interface ListView {
  tab: Tab
  search: string
  /** The page each tab is on, from 1. */
  pages: Record<Tab, number>
}

const key = 'minimill.workflows.view'

export function defaultView(): ListView {
  return { tab: 'main', search: '', pages: { main: 1, children: 1 } }
}

/** The view you left the page with, for this browser tab. */
export function loadView(store: Pick<Storage, 'getItem'> = sessionStorage): ListView {
  const v = defaultView()
  try {
    const saved = JSON.parse(store.getItem(key) ?? '{}') as Partial<ListView>
    if (saved.tab === 'main' || saved.tab === 'children') v.tab = saved.tab
    if (typeof saved.search === 'string') v.search = saved.search
    for (const t of ['main', 'children'] as const) {
      const n = saved.pages?.[t]
      if (Number.isInteger(n) && n! >= 1) v.pages[t] = n!
    }
  } catch {
    // A broken value: start over.
  }
  return v
}

export function saveView(v: ListView, store: Pick<Storage, 'setItem'> = sessionStorage) {
  store.setItem(key, JSON.stringify(v))
}

/**
 * The workflows a tab shows, by name. Workflows you start are in the first
 * tab, child workflows (they only run as a step of another) in the second.
 * A new one isn't loaded yet, so it's in the first until you accept it.
 */
export function tabItems(all: WorkflowInfo[], tab: Tab, isNew: (w: WorkflowInfo) => boolean, v: Pick<ListView, 'search'>, includeBuiltins = false) {
  const q = v.search.trim().toLowerCase()
  return all
    .filter((w) => (tab === 'main') === (w.startable || isNew(w)))
    .filter((w) => includeBuiltins || w.source.origin === 'project')
    .filter((w) => !q || w.name.toLowerCase().includes(q))
    .sort((a, b) => a.name.localeCompare(b.name))
}
