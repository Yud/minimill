// The workflow editor's Child workflows tab: the workflows this one runs,
// and when. A uses step runs its child where it stands (after the step
// before it, or in a branch's case); a route step runs one for each
// matching event or timer while it waits.
import type { WorkflowDef, WorkflowStep } from './api'

/** One place the workflow runs a child. */
export interface ChildCall {
  /** The step that runs it: a uses step, a branch case's step, or a route step. */
  step: string
  kind: 'step' | 'case' | 'route'
  /** step: the step before it, or empty when it's the first. */
  after?: string
  /** case: the branch, and its condition (empty for else). */
  branch?: string
  when?: string
  /** route: the event, or how often, and its filter. */
  event?: string
  every?: string
  if?: string
  /** route: the outcomes that end the waiting. */
  doneWhen?: string[]
  /** uses: run again until this holds. */
  repeatUntil?: string
}

/** A child workflow and every place this workflow runs it. */
export interface Child {
  workflow: string
  calls: ChildCall[]
}

/** The children def runs, in the order its steps first reach them. */
export function childWorkflows(def: WorkflowDef | undefined): Child[] {
  const out = new Map<string, Child>()
  const add = (workflow: string, call: ChildCall) => {
    if (!workflow) return
    const c = out.get(workflow) ?? { workflow, calls: [] }
    c.calls.push(call)
    out.set(workflow, c)
  }
  const repeat = (s: WorkflowStep) => (s.uses?.repeat ? { repeatUntil: s.uses.repeat.until } : {})
  let before = ''
  for (const s of def?.steps ?? []) {
    if (s.kind === 'uses' && s.uses) add(s.uses.workflow, { step: s.id, kind: 'step', after: before, ...repeat(s) })
    if (s.kind === 'branch') {
      ;(s.branch ?? []).forEach((c, i) => {
        const inner = c.step
        if (inner?.kind !== 'uses' || !inner.uses) return
        add(inner.uses.workflow, { step: c.name || inner.id || `${s.id}.case${i + 1}`, kind: 'case', branch: s.id, when: c.else ? '' : (c.when ?? ''), ...repeat(inner) })
      })
    }
    if (s.kind === 'route' && s.route) {
      for (const c of s.route.on) {
        add(c.run, { step: s.id, kind: 'route', event: c.event, every: c.every, if: c.if, doneWhen: s.route.done_when })
      }
    }
    if (s.kind !== 'end') before = s.id
  }
  return [...out.values()]
}
