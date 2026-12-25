// Where a connector comes from, in words for the Connectors page:
// its type, which
// projects can use it, and whether a change waits for approval.
import type { ProjectConnector } from './api'

/** Built-in or Custom. */
export function typeWords(c: Pick<ProjectConnector, 'origin'>): string {
  return c.origin === 'builtin' ? 'Built-in' : 'Custom'
}

/** This project for a project's own connector, even when a copy was shared; else All projects. */
export function availabilityWords(c: Pick<ProjectConnector, 'origin'>): string {
  return c.origin === 'project' ? 'This project' : 'All projects'
}

/** A new or changed custom connector: it runs only once you approve it. */
export function waitsForApproval(c: Pick<ProjectConnector, 'state'> | undefined): boolean {
  return !!c?.state
}

/** The project's connectors by name: the API lists a shared project connector once. */
export function byName(list: ProjectConnector[]): Record<string, ProjectConnector> {
  return Object.fromEntries(list.map((c) => [c.name, c]))
}

/**
 * The connectors the project doesn't get: those Minimill can describe, and
 * custom ones it can't yet, such as one waiting for approval.
 */
export function availableConnectors(
  kinds: { name: string; label: string }[],
  custom: ProjectConnector[],
  enabled: string[],
): { name: string; label: string }[] {
  const out = kinds.filter((k) => !enabled.includes(k.name))
  for (const c of custom) {
    if (c.origin !== 'builtin' && !enabled.includes(c.name) && !out.some((k) => k.name === c.name)) out.push({ name: c.name, label: c.name })
  }
  return out
}

/** Whether a connector can be deleted: a custom one can, a built-in one can't. */
export function deletable(c: Pick<ProjectConnector, 'origin'> | undefined): boolean {
  return !!c && c.origin !== 'builtin'
}

/** What deleting a custom connector does, for its confirm dialog. */
export function deleteWords(c: Pick<ProjectConnector, 'origin' | 'also_global'>): string {
  if (c.origin === 'global') return "It's removed from all projects."
  if (c.also_global) return "It's removed from this project's checkout only. The copy shared with all projects then applies here."
  return "It's removed from this project's checkout. If you committed it, the deletion shows in git like any other change."
}

/**
 * A connector the project's settings configure that it can't find, such as
 * a deleted one. Nothing is known while the list hasn't loaded.
 */
export function notFound(origins: Record<string, ProjectConnector>, name: string): boolean {
  return Object.keys(origins).length > 0 && !origins[name]
}
