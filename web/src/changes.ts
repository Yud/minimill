// How many changed files wait to be accepted, per project (by id). The
// sidebar badge shows the chosen project's; the switcher marks the others.
// The Workflows page keeps its project's count current as you accept.
import { ref } from 'vue'
import { api, type Change, type Project } from './api'

export function visibleChanges(changes: Change[]) {
  return changes.filter((c) => c.origin === 'project' || (c.kind !== 'workflow' && c.kind !== 'agent'))
}

export const changeCounts = ref<Record<string, number>>({})

export function setChangeCount(project: string, n: number) {
  if (project) changeCounts.value = { ...changeCounts.value, [project]: n }
}

/** Looks at every usable project again. A project that fails keeps its last count. */
export async function refreshChangeCounts(projects: Project[]) {
  const next: Record<string, number> = {}
  await Promise.all(
    projects
      .filter((p) => !p.broken)
      .map(async (p) => {
        try {
          next[p.id] = visibleChanges((await api.changes(p.id)).data).length
        } catch {
          next[p.id] = changeCounts.value[p.id] ?? 0
        }
      }),
  )
  changeCounts.value = next
}

/** Whether a project has changes waiting. */
export function hasChanges(counts: Record<string, number>, project: string): boolean {
  return (counts[project] ?? 0) > 0
}
