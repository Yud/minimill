// The workflow editor's diagram: a parsed
// workflow as nodes and edges, laid out top to bottom by dagre. Steps run
// in order; a branch runs its first matching case, or nothing; end: and
// ask_human choices can end the run with an outcome; a uses step runs a
// child workflow, shown inside a box when expanded.
import dagre from '@dagrejs/dagre'
import type { WorkflowDef, WorkflowStep } from './api'

export type NodeKind = 'start' | 'step' | 'case' | 'outcome' | 'group'

export interface GraphNode {
  id: string
  kind: NodeKind
  label: string
  /** What the step does, in a line: its agent, command, action, child workflow… */
  detail?: string
  stepKind?: WorkflowStep['kind']
  /** The workflow it belongs to. */
  workflow: string
  /** Its line in workflow.yaml, for steps of the workflow being edited. */
  line?: number
  error?: boolean
  /** For outcomes: the status it means. */
  status?: string
  /** For uses steps: the child workflow, and whether it's shown. */
  child?: string
  expanded?: boolean
  /** The group (a child workflow's box) it's drawn in. */
  group?: string
  /** In a proposal's preview: what the proposal does to this step. */
  change?: 'added' | 'changed'
  /** For uses steps in a preview: the child workflow is new or changed. */
  childChange?: 'added' | 'changed'
  /** The run's workspace is prepared just before this step, or inside it. */
  prepares?: boolean

  x: number
  y: number
  width: number
  height: number
}

export interface GraphEdge {
  id: string
  source: string
  target: string
  label?: string
  /** The label in full, shown on hover, when label is clipped. */
  full?: string
  loop?: boolean
}

export interface Graph {
  nodes: GraphNode[]
  edges: GraphEdge[]
}

export interface GraphOptions {
  /** uses steps shown expanded, by node id. */
  expanded?: Set<string>
  /** Lines of workflow.yaml with errors. */
  errorLines?: Set<number>
  /** A proposal's changes, to mark on its steps (stepChanges). */
  changes?: StepChanges
}

/** What a proposal does to the steps of each workflow it touches. */
export interface StepChanges {
  /** By stepKey(workflow, step id). */
  steps: Map<string, 'added' | 'changed'>
  /** Workflows that are new, or whose steps changed. */
  workflows: Map<string, 'added' | 'changed'>
  /** Steps gone, as "workflow: step" (the workflow being edited's steps by id alone). */
  removed: string[]
  /** Child workflows the proposal deletes. */
  deleted: string[]
}

export const stepKey = (workflow: string, id: string) => `${workflow}\u0000${id}`

// A step as compared: without where it is in the file.
function same(a: WorkflowStep, b: WorkflowStep): boolean {
  const json = (s: WorkflowStep) => JSON.stringify(s, (k, v: unknown) => (k === 'pos' ? undefined : v))
  return json(a) === json(b)
}

/**
 * stepChanges compares the workflows a proposal would leave (after) with
 * those there now (before), for root and the children after uses.
 * deleted are the children the proposal deletes.
 */
export function stepChanges(root: string, before: Record<string, WorkflowDef>, after: Record<string, WorkflowDef>, deleted: string[] = []): StepChanges {
  const out: StepChanges = { steps: new Map(), workflows: new Map(), removed: [], deleted }
  for (const [name, def] of Object.entries(after)) {
    const old = before[name]
    if (!old) {
      out.workflows.set(name, 'added')
      for (const s of def.steps) out.steps.set(stepKey(name, s.id), 'added')
      continue
    }
    const was = new Map(old.steps.map((s) => [s.id, s]))
    let touched = false
    for (const s of def.steps) {
      const o = was.get(s.id)
      if (!o) out.steps.set(stepKey(name, s.id), 'added')
      else if (!same(o, s)) out.steps.set(stepKey(name, s.id), 'changed')
      else continue
      touched = true
    }
    const now = new Set(def.steps.map((s) => s.id))
    for (const s of old.steps) {
      if (!now.has(s.id)) {
        out.removed.push(name === root ? s.id : `${name}: ${s.id}`)
        touched = true
      }
    }
    if (touched) out.workflows.set(name, 'changed')
  }
  return out
}

const size: Record<NodeKind, [number, number]> = {
  start: [90, 30],
  step: [210, 52],
  case: [190, 48],
  outcome: [130, 32],
  group: [0, 0],
}

const kindName: Record<string, string> = {
  agent: 'agent',
  shell: 'shell',
  action: 'action',
  ask_human: 'ask you',
  branch: 'branch',
  uses: 'workflow',
  route: 'waits for events',
  end: 'end',
}

function clip(s: string, n = 34): string {
  const one = s.replace(/\s+/g, ' ').trim()
  return one.length > n ? one.slice(0, n - 1) + '…' : one
}

/** What a step does, in a line. */
export function detailOf(s: WorkflowStep): string {
  switch (s.kind) {
    case 'agent':
      return s.agent ? s.agent.agent : ''
    case 'shell':
      return s.shell ? clip(s.shell.command) : ''
    case 'action':
      return s.action?.name ?? ''
    case 'ask_human':
      return s.ask_human ? clip(s.ask_human.message) : ''
    case 'uses': {
      const r = s.uses?.repeat
      return (s.uses?.workflow ?? '') + (r ? `, repeats until ${clip(r.until, 20)}` : '')
    }
    case 'branch':
      return `${s.branch?.length ?? 0} case${s.branch?.length === 1 ? '' : 's'}`
    case 'route': {
      const runs = [...new Set((s.route?.on ?? []).map((c) => c.run))]
      return clip(`runs ${runs.join(', ')}; done when ${(s.route?.done_when ?? []).join(' or ')}`, 48)
    }
  }
  return ''
}

/** An edge waiting for the next node. */
interface Pending {
  source: string
  label?: string
  /** The label in full, when label is clipped. */
  full?: string
}

const MAX_DEPTH = 4

/** Builds the diagram of workflow root, laid out. Children come from all. */
export function buildGraph(root: string, all: Record<string, WorkflowDef>, opts: GraphOptions = {}): Graph {
  const nodes = new Map<string, GraphNode>()
  const edges: GraphEdge[] = []
  const expanded = opts.expanded ?? new Set<string>()
  const errorLines = opts.errorLines ?? new Set<number>()

  const node = (n: Omit<GraphNode, 'x' | 'y' | 'width' | 'height'>): string => {
    if (!nodes.has(n.id)) nodes.set(n.id, { ...n, x: 0, y: 0, width: size[n.kind][0], height: size[n.kind][1] })
    return n.id
  }
  const edge = (source: string, target: string, label?: string, loop?: boolean, full?: string) =>
    edges.push({ id: `e${edges.length}`, source, target, label, loop, ...(full && full !== label ? { full } : {}) })
  const connect = (pending: Pending[], target: string) => pending.forEach((p) => edge(p.source, target, p.label, undefined, p.full))

  // One workflow's steps, under prefix; its ends and outcomes in terminals.
  // prepares: the workspace may not be prepared yet when def runs.
  function chain(def: WorkflowDef, prefix: string, group: string | undefined, incoming: Pending[], path: string[], prepares: boolean): string[] {
    const terminals: string[] = []
    const outcome = (name: string): string => {
      const id = node({ id: `${prefix}o:${name}`, kind: 'outcome', label: name, workflow: def.name, status: def.outcomes?.[name], group })
      if (!terminals.includes(id)) terminals.push(id)
      return id
    }
    const own = (s: WorkflowStep) => (def.name === root && prefix === '' ? s.pos?.Line : undefined)

    // One step (top level or a case's), from incoming; returns what continues.
    function one(s: WorkflowStep, kind: NodeKind, label: string, incoming: Pending[]): Pending[] {
      if (s.kind === 'end' || s.kind === '') {
        if (s.end) connect(incoming, outcome(s.end))
        return s.end ? [] : incoming
      }
      const line = own(s)
      const id = node({
        id: `${prefix}s:${s.id}`,
        kind,
        label,
        detail: detailOf(s),
        stepKind: s.kind,
        workflow: def.name,
        line,
        error: line !== undefined && errorLines.has(line),
        child: s.uses?.workflow,
        expanded: s.kind === 'uses' && expanded.has(`${prefix}s:${s.id}`),
        group,
        change: opts.changes?.steps.get(stepKey(def.name, s.id)),
        childChange: s.uses ? opts.changes?.workflows.get(s.uses.workflow) : undefined,
        prepares: kind === 'step' && prepares && def.prepares_at === s.id,
      })
      connect(incoming, id)
      let out: Pending[] = [{ source: id }]

      if (s.kind === 'ask_human') {
        const choices = s.ask_human?.choices ?? []
        for (const c of choices) if (c.end) edge(id, outcome(c.end), c.name)
        const go = choices.filter((c) => !c.end).map((c) => c.name)
        out = [{ source: id, label: go.length ? go.join(', ') : undefined }]
      }

      if (s.kind === 'route' && s.route) {
        // The run goes on once a child ends the route, you mark it done or
        // it times out; the steps after can check which.
        out = [{ source: id, label: clip(s.route.done_when.join(', '), 28), full: s.route.done_when.join(', ') }]
      }

      if (s.kind === 'branch') {
        out = []
        let hasElse = false
        ;(s.branch ?? []).forEach((c, i) => {
          hasElse ||= !!c.else
          const when = c.else ? 'else' : clip(c.when ?? '', 28)
          const from: Pending[] = [{ source: id, label: when, full: c.else ? undefined : (c.when ?? '').replace(/\s+/g, ' ').trim() }]
          if (!c.step) {
            if (c.end) connect(from, outcome(c.end))
            else out.push(...from)
            return
          }
          const caseLabel = c.name || `case ${i + 1}`
          const after = one({ ...c.step, id: c.step.id || `${s.id}.case${i + 1}` }, 'case', caseLabel, from)
          if (c.end) connect(after, outcome(c.end))
          else out.push(...after)
        })
        if (!hasElse) out.push({ source: id, label: 'no match' })
      }

      if (s.kind === 'uses' && s.uses) {
        const child = all[s.uses.workflow]
        const key = `${prefix}s:${s.id}`
        if (expanded.has(key) && child && !path.includes(child.name) && path.length < MAX_DEPTH) {
          const g = node({ id: `${key}:group`, kind: 'group', label: child.name, workflow: child.name, group })
          const ends = chain(child, `${key}/`, g, [{ source: id }], [...path, child.name], !!nodes.get(id)?.prepares)
          if (s.uses.repeat && ends.length) edge(ends[ends.length - 1]!, id, 'repeat', true)
          out = ends.map((e) => ({ source: e }))
        }
      }

      if (s.end) {
        connect(out, outcome(s.end))
        return []
      }
      return out
    }

    let pending = incoming
    for (const s of def.steps) pending = one(s, 'step', s.id.startsWith('_end') ? 'end' : s.id, pending)
    if (pending.length) {
      const id = node({ id: `${prefix}o:`, kind: 'outcome', label: prefix ? `end of ${def.name}` : 'done', workflow: def.name, status: 'succeeded', group })
      connect(pending, id)
      terminals.push(id)
    }
    return terminals
  }

  const def = all[root]
  if (!def) return { nodes: [], edges: [] }
  const start = node({ id: 'start', kind: 'start', label: 'start', workflow: root })
  chain(def, '', undefined, [{ source: start }], [root], true)
  return layout([...nodes.values()], edges)
}

/** Places nodes with dagre: top to bottom, child workflows in boxes. */
export function layout(nodes: GraphNode[], edges: GraphEdge[]): Graph {
  const g = new dagre.graphlib.Graph({ compound: true, multigraph: true })
  g.setGraph({ rankdir: 'TB', nodesep: 28, ranksep: 42, marginx: 16, marginy: 16 })
  g.setDefaultEdgeLabel(() => ({}))
  for (const n of nodes) {
    g.setNode(n.id, n.kind === 'group' ? { label: n.label, paddingTop: 28 } : { width: n.width, height: n.height })
  }
  for (const n of nodes) if (n.group) g.setParent(n.id, n.group)
  for (const e of edges) {
    if (e.loop) continue // drawn, but not laid out: it would turn the box upside down
    g.setEdge(e.source, e.target, e.label ? { label: e.label, width: e.label.length * 6.2 + 8, height: 16 } : {}, e.id)
  }
  dagre.layout(g)
  const placed = nodes.map((n) => {
    const p = g.node(n.id) as { x: number; y: number; width: number; height: number } | undefined
    return p ? { ...n, x: p.x - p.width / 2, y: p.y - p.height / 2, width: p.width, height: p.height } : n
  })
  // A group's label sits above its contents.
  for (const n of placed) {
    if (n.kind === 'group') {
      n.y -= 22
      n.height += 22
    }
  }
  return { nodes: placed, edges }
}

/** The kinds as shown on a node. */
export function kindLabel(k?: string): string {
  return k ? (kindName[k] ?? k) : ''
}

/** A graph's shape, to tell whether the view should fit it again. */
export function shape(g: Graph): string {
  return g.nodes
    .map((n) => n.id)
    .sort()
    .join('|')
}
