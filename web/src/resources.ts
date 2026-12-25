// Resources a run created, such as the PR it opened.
import type { Resource, Step } from './api'

/** The tooltip on a resource created: the step that created it. */
export function createdBy(r: Resource, steps: Step[] = []): string {
  const s = steps.find((x) => x.id === r.step)
  return s ? `Created by step ${s.step_id}` : 'Created by this run'
}

/** A work item's resources, each once: several runs may record the same PR. */
export function uniqueResources(rs: Resource[] = []): Resource[] {
  const seen = new Set<string>()
  return rs.filter((r) => {
    const key = r.ref || r.url
    if (seen.has(key)) return false
    seen.add(key)
    return true
  })
}
