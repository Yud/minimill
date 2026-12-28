import type { SettingsDoc, WorkflowDef } from './api'
import { childWorkflows } from './childWorkflows'
import { workflowAgents } from './workflowAgents'

/** The switch also applies to the workflows this one calls. */
export function workflowNotices(notices: Record<string, string> | undefined, root: string, workflows: Record<string, WorkflowDef>): string[] {
  if (!notices) return []
  const found = new Set<string>()
  const pending = new Set([root])
  for (const name of pending) {
    const def = workflows[name]
    for (const { agent } of workflowAgents(def)) {
      const notice = notices[agent]
      if (notice) found.add(notice)
    }
    for (const child of childWorkflows(def)) pending.add(child.workflow)
  }
  return [...found]
}

/** An existing strict setting can still be turned off without a sandbox. */
export function strictDisabled(on: boolean, unavailable?: string): boolean {
  return !!unavailable && !on
}

/** Whether a workflow runs in strict mode: the project's is on and the workflow isn't switched off. */
export function runsStrict(doc: SettingsDoc, id: string): boolean {
  return doc.strict === true && !(doc.strict_off ?? []).includes(id)
}

/** The settings with a workflow's strict switch set. Only workflows switched off are listed, so new ones are on. */
export function withStrict(doc: SettingsDoc, id: string, on: boolean): SettingsDoc {
  const off = (doc.strict_off ?? []).filter((x) => x !== id)
  if (!on) off.push(id)
  const out: SettingsDoc = { ...doc, strict_off: off }
  if (!off.length) delete out.strict_off
  return out
}
