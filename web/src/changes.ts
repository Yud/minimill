// The changed files that wait to be accepted, per project (by id). Agents'
// show on the Agents page, all others on Workflows. The sidebar badges count
// the chosen project's; the switcher marks the others. Each page keeps its
// project's counts current as you accept.
import { ref } from 'vue'
import { api, type Change, type Project } from './api'

export type ChangePage = 'workflows' | 'agents'
type Counts = Record<ChangePage, number>

/** The changes a page shows. */
export function changesOn(page: ChangePage, changes: Change[]) {
  return changes.filter((c) => {
    if (c.kind === 'agent') return page === 'agents' && c.origin === 'project'
    return page === 'workflows' && (c.origin === 'project' || c.kind !== 'workflow')
  })
}

export const changeCounts = ref<Record<string, Counts>>({})

const count = (changes: Change[]): Counts => ({
  workflows: changesOn('workflows', changes).length,
  agents: changesOn('agents', changes).length,
})

/** Counts a project's changes, all of them as the API lists them. */
export function setChanges(project: string, changes: Change[]) {
  if (project) changeCounts.value = { ...changeCounts.value, [project]: count(changes) }
}

/** Looks at every usable project again. A project that fails keeps its last count. */
export async function refreshChangeCounts(projects: Project[]) {
  const next: Record<string, Counts> = {}
  await Promise.all(
    projects
      .filter((p) => !p.broken)
      .map(async (p) => {
        try {
          next[p.id] = count((await api.changes(p.id)).data)
        } catch {
          next[p.id] = changeCounts.value[p.id] ?? { workflows: 0, agents: 0 }
        }
      }),
  )
  changeCounts.value = next
}

/** Whether a project has changes waiting. */
export function hasChanges(counts: Record<string, Counts>, project: string): boolean {
  const c = counts[project]
  return !!c && c.workflows + c.agents > 0
}
