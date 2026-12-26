// The run's steps as a tree: `uses` and `branch` steps hold their child
// steps, grouped by `repeat` round.
import type { Step } from './api'

export interface StepNode {
  step: Step
  /** Children by round: round 0 when the parent doesn't repeat. */
  rounds: { round: number; children: StepNode[] }[]
}

/**
 * stepLabel names a step for the run page. A route step's rows, one per
 * event or timer it handled, are named by what
 * woke them: "checks.completed on github:acme/app#4 → fix-ci", "every 6h →
 * check-pr", or the event and "not handled". A failed child run again from
 * its notice ends in "· retried".
 */
export function stepLabel(s: Step): string {
  if (s.kind !== 'route_case') return s.step_id
  const out = (s.output ?? {}) as { event?: Ev; timer?: string; workflow?: string; retry?: boolean }
  const ev = (e?: Ev) => (e?.type ? `${e.type}${e.resource ? ` on ${e.resource}` : ''}` : '')
  if (s.step_id.endsWith('.skipped')) return `${ev(out.event) || 'event'} · not handled`
  const what = out.timer ? `every ${out.timer}` : ev(out.event) || s.step_id
  const label = out.workflow ? `${what} → ${out.workflow}` : what
  return out.retry ? `${label} · retried` : label
}
type Ev = { type?: string; resource?: string }

/** Whether you can stop a step and go on without it: an agent or shell step, while it runs. */
export const canSkip = (s: Step) => s.status === 'running' && (s.kind === 'agent' || s.kind === 'shell')

/** Whether a step runs in a round of a repeat, itself or through its parents. */
export function inRepeat(s: Step | undefined, steps: Step[]): boolean {
  while (s) {
    const parent = steps.find((p) => p.id === s!.parent)
    if (parent?.kind === 'uses' && (s.round ?? 0) > 0) return true
    s = parent
  }
  return false
}

/** Whether a step's children are rounds of a repeat; a route step's are one row per event, not rounds. */
export const repeats = (n: StepNode) => n.step.kind !== 'route' && n.rounds.some((r) => r.round > 0)

export function stepTree(steps: Step[], showSuperseded = false): StepNode[] {
  const visible = steps.filter((s) => showSuperseded || s.status !== 'superseded')
  const nodes = new Map(visible.map((s) => [s.id, { step: s, rounds: [] } as StepNode]))
  const roots: StepNode[] = []
  // Rows come in the order they started, so children follow their parent.
  for (const s of visible) {
    const node = nodes.get(s.id)!
    const parent = s.parent ? nodes.get(s.parent) : undefined
    if (!parent) {
      roots.push(node)
      continue
    }
    const round = s.round ?? 0
    let group = parent.rounds.find((r) => r.round === round)
    if (!group) {
      group = { round, children: [] }
      parent.rounds.push(group)
    }
    group.children.push(node)
  }
  return roots
}


interface DefStep {
  id: string
  agent?: { agent: string }
  branch?: { step?: DefStep }[]
}

/**
 * The agent a run's step ran, from the definition the run was frozen with:
 * for a case of a branch (id "<branch>.case<N>"), the case's step.
 */
export function agentOf(definition: unknown, step: Step): string | undefined {
  const d = definition as { workflows?: Record<string, { steps?: DefStep[] }> } | undefined
  const steps = d?.workflows?.[step.workflow]?.steps ?? []
  const [id, kase] = step.step_id.split('.case')
  const s = steps.find((x) => x.id === id)
  if (!s) return undefined
  if (kase) return s.branch?.[Number(kase) - 1]?.step?.agent?.agent
  return s.agent?.agent
}

/**
 * runBase is the branch the run started from, as its prepare step recorded
 * it, or undefined before the
 * workspace is prepared.
 */
export function runBase(steps: Step[]): string | undefined {
  const prep = steps.find((s) => s.kind === 'prepare' && s.status === 'succeeded')
  const base = (prep?.output as { base?: unknown } | undefined)?.base
  return typeof base === 'string' && base ? base : undefined
}

/**
 * Whether the run started in strict mode: its frozen definition holds the
 * project's settings as they were when it started.
 */
export function runStrict(definition: unknown): boolean {
  const settings = (definition as { settings?: { strict?: unknown } } | undefined)?.settings
  return settings?.strict === true
}
