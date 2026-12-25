// The step rail's rows: the step tree flattened, with a header for each `repeat` round,
// then the workflow's steps not reached yet.
import type { Step } from './api'
import { repeats, stepTree, type StepNode } from './steps'

export type RailRow =
  | { type: 'step'; key: string; depth: number; step: Step }
  | { type: 'round'; key: string; depth: number; parent: number; round: number; of: number; status: string; collapsed: boolean }
  | { type: 'pending'; key: string; depth: number; id: string; kind: string }

/** How a round went: failed if a step in it failed, running while one runs, else its last step's status. */
function roundStatus(children: StepNode[]): string {
  const all: Step[] = []
  const walk = (ns: StepNode[]) => ns.forEach((n) => (all.push(n.step), n.rounds.forEach((r) => walk(r.children))))
  walk(children)
  for (const s of ['waiting', 'running', 'retrying', 'failed']) if (all.some((x) => x.status === s)) return s
  return all[all.length - 1]?.status ?? 'pending'
}

/** The root workflow's steps in the frozen definition: id and kind. */
export function definedSteps(definition: unknown): { id: string; kind: string }[] {
  const d = definition as { workflow?: string; workflows?: Record<string, { steps?: { id: string; kind: string }[] }> } | undefined
  return d?.workflow ? (d.workflows?.[d.workflow]?.steps ?? []).map((s) => ({ id: s.id, kind: s.kind })) : []
}

/**
 * railRows lists the rail. Earlier rounds of a repeat are collapsed unless
 * their key is in `open`; the latest round is open unless its key is in
 * `closed`.
 */
export function railRows(
  steps: Step[],
  definition: unknown,
  opts: { showSuperseded?: boolean; open?: Set<string>; closed?: Set<string> } = {},
): RailRow[] {
  const rows: RailRow[] = []
  const add = (nodes: StepNode[], depth: number) => {
    for (const n of nodes) {
      rows.push({ type: 'step', key: `s${n.step.id}`, depth, step: n.step })
      const repeated = repeats(n)
      if (!repeated) {
        for (const r of n.rounds) add(r.children, depth + 1)
        continue
      }
      const last = Math.max(...n.rounds.map((r) => r.round))
      for (const r of n.rounds) {
        const key = `r${n.step.id}.${r.round}`
        const collapsed = r.round === last ? !!opts.closed?.has(key) : !opts.open?.has(key)
        rows.push({ type: 'round', key, depth: depth + 1, parent: n.step.id, round: r.round, of: last, status: roundStatus(r.children), collapsed })
        if (!collapsed) add(r.children, depth + 2)
      }
    }
  }
  const tree = stepTree(steps, opts.showSuperseded)
  add(tree, 0)
  const reached = new Set(tree.filter((n) => n.step.status !== 'superseded').map((n) => n.step.step_id.split('.case')[0]))
  for (const d of definedSteps(definition)) {
    if (!reached.has(d.id)) rows.push({ type: 'pending', key: `p${d.id}`, depth: 0, id: d.id, kind: d.kind })
  }
  return rows
}
