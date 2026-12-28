import type { SettingsDoc } from './api'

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
