import { describe, expect, it } from 'vitest'
import type { WorkflowDef, WorkflowStep } from './api'
import { buildGraph, detailOf, stepChanges, stepKey } from './workflowGraph'

const pos = (line: number) => ({ File: '/p/.minimill/workflows/ship/workflow.yaml', Line: line, Column: 3 })
const step = (s: Partial<WorkflowStep> & Pick<WorkflowStep, 'id' | 'kind'>, line = 1): WorkflowStep => ({ pos: pos(line), ...s })

const ship: WorkflowDef = {
  name: 'ship',
  outcomes: { rejected: 'failed', nothing: 'succeeded' },
  source: { origin: 'project', path: '/p' },
  steps: [
    step(
      {
        id: 'ticket',
        kind: 'branch',
        branch: [
          { when: "vars.tracker == 'asana'", step: step({ id: 'ticket.case1', kind: 'action', action: { name: 'asana.task.get' } }) },
          { else: true, step: step({ id: 'ticket.case2', kind: 'action', action: { name: 'jira.issue.get' } }) },
        ],
      },
      5,
    ),
    step({ id: 'work', kind: 'agent', agent: { agent: 'implementer' } }, 12),
    step({ id: 'changed', kind: 'branch', branch: [{ when: 'not steps.work.output.changed', end: 'nothing' }] }, 16),
    step({ id: 'tests', kind: 'uses', uses: { workflow: 'test', repeat: { until: 'output.passed', max: 3 } } }, 20),
    step({ id: 'approve', kind: 'ask_human', ask_human: { message: 'Push?', choices: [{ name: 'push' }, { name: 'reject', end: 'rejected' }] } }, 24),
    step({ id: 'push', kind: 'action', action: { name: 'git.push' } }, 30),
  ],
}
const test: WorkflowDef = {
  name: 'test',
  source: { origin: 'builtin', path: 'built-in/workflows/test' },
  steps: [step({ id: 'run', kind: 'shell', shell: { command: 'make test' } })],
}
const all = { ship, test }

const edgesOf = (g: ReturnType<typeof buildGraph>) => g.edges.map((e) => `${e.source} -> ${e.target}${e.label ? ` [${e.label}]` : ''}`)

describe('workflow diagram', () => {
  it('draws steps in order, branches, choices and outcomes', () => {
    const g = buildGraph('ship', all)
    expect(edgesOf(g)).toEqual([
      'start -> s:ticket',
      "s:ticket -> s:ticket.case1 [vars.tracker == 'asana']",
      's:ticket -> s:ticket.case2 [else]',
      's:ticket.case1 -> s:work',
      's:ticket.case2 -> s:work',
      's:work -> s:changed',
      's:changed -> o:nothing [not steps.work.output.chang…]',
      's:changed -> s:tests [no match]',
      's:tests -> s:approve',
      's:approve -> o:rejected [reject]',
      's:approve -> s:push [push]',
      's:push -> o:',
    ])
    const byId = Object.fromEntries(g.nodes.map((n) => [n.id, n]))
    expect(byId['s:ticket.case1']).toMatchObject({ kind: 'case', label: 'case 1', detail: 'asana.task.get' })
    expect(byId['o:rejected']).toMatchObject({ kind: 'outcome', status: 'failed' })
    expect(byId['o:']).toMatchObject({ label: 'done', status: 'succeeded' })
    expect(byId['s:tests']).toMatchObject({ child: 'test', expanded: false, line: 20, detail: 'test, repeats until output.passed' })
  })

  it('marks the step the workspace is prepared before, and inside a child only if the parent prepares there', () => {
    const prepared = (g: ReturnType<typeof buildGraph>) => g.nodes.filter((n) => n.prepares).map((n) => n.id)
    expect(prepared(buildGraph('ship', { ship: { ...ship, prepares_at: 'work' }, test: { ...test, prepares_at: 'run' } }, { expanded: new Set(['s:tests']) }))).toEqual(['s:work'])
    const viaChild = { ship: { ...ship, prepares_at: 'tests' }, test: { ...test, prepares_at: 'run' } }
    expect(prepared(buildGraph('ship', viaChild, { expanded: new Set(['s:tests']) }))).toEqual(['s:tests', 's:tests/s:run'])
  })

  it('lays it out top to bottom', () => {
    const g = buildGraph('ship', all)
    const y = (id: string) => g.nodes.find((n) => n.id === id)!.y
    expect(y('start')).toBeLessThan(y('s:ticket'))
    expect(y('s:ticket')).toBeLessThan(y('s:work'))
    expect(y('s:approve')).toBeLessThan(y('s:push'))
    expect(g.nodes.every((n) => n.width > 0 && Number.isFinite(n.x))).toBe(true)
  })

  it('expands a child workflow in a box, with its repeat', () => {
    const g = buildGraph('ship', all, { expanded: new Set(['s:tests']) })
    const e = edgesOf(g)
    expect(e).toContain('s:tests -> s:tests/s:run')
    expect(e).toContain('s:tests/s:run -> s:tests/o:')
    expect(e).toContain('s:tests/o: -> s:tests [repeat]')
    expect(e).toContain('s:tests/o: -> s:approve')
    const box = g.nodes.find((n) => n.id === 's:tests:group')!
    const run = g.nodes.find((n) => n.id === 's:tests/s:run')!
    expect(run).toMatchObject({ group: 's:tests:group', line: undefined, label: 'run' })
    expect(run.x).toBeGreaterThanOrEqual(box.x)
    expect(run.y).toBeGreaterThanOrEqual(box.y)
    expect(g.nodes.find((n) => n.id === 's:tests/o:')!.label).toBe('end of test')
  })

  it("doesn't expand a workflow inside itself", () => {
    const loop: WorkflowDef = { name: 'loop', source: ship.source, steps: [step({ id: 'again', kind: 'uses', uses: { workflow: 'loop' } })] }
    const g = buildGraph('loop', { loop }, { expanded: new Set(['s:again']) })
    expect(g.nodes.some((n) => n.kind === 'group')).toBe(false)
  })

  it('marks steps on lines with errors, and draws nothing without the workflow', () => {
    const g = buildGraph('ship', all, { errorLines: new Set([12]) })
    expect(g.nodes.filter((n) => n.error).map((n) => n.id)).toEqual(['s:work'])
    expect(buildGraph('nope', all).nodes).toEqual([])
  })

  it('ends after a step with end:, and on a bare end step', () => {
    const w: WorkflowDef = {
      name: 'w',
      source: ship.source,
      outcomes: { done: 'succeeded' },
      steps: [step({ id: 'a', kind: 'shell', shell: { command: 'x' }, end: 'done' }), step({ id: '_end2', kind: 'end', end: 'done' })],
    }
    expect(edgesOf(buildGraph('w', { w }))).toEqual(['start -> s:a', 's:a -> o:done'])
    expect(detailOf(step({ id: 'm', kind: 'ask_human', ask_human: { message: 'A very long message that goes on and on and on' } }))).toMatch(/…$/)
  })

  it('draws a route step as one node the run goes on from once done', () => {
    const follow = step({
      id: 'follow',
      kind: 'route',
      route: { on: [{ event: 'code_host.pr.merged', run: 'merged' }, { every: '6h', run: 'check' }], done_when: ['merged'] },
    })
    const w: WorkflowDef = { name: 'w', source: ship.source, steps: [follow, step({ id: 'b', kind: 'shell', shell: { command: 'x' } })] }
    expect(edgesOf(buildGraph('w', { w }))).toEqual(['start -> s:follow', 's:follow -> s:b [merged]', 's:b -> o:'])
    expect(detailOf(follow)).toBe('runs merged, check; done when merged')
  })
})

describe('stepChanges', () => {
  // The proposal: work moves to another agent (and down a line), approve
  // goes, lint is added, and tests now uses a new child, lint-loop.
  const lintLoop: WorkflowDef = { name: 'lint-loop', source: { origin: 'project', path: '/p' }, steps: [step({ id: 'lint', kind: 'shell', shell: { command: 'make lint' } })] }
  const next: WorkflowDef = {
    ...ship,
    steps: ship.steps
      .filter((s) => s.id !== 'approve')
      .map((s) =>
        s.id === 'work'
          ? { ...s, pos: pos(13), agent: { agent: 'reviewer' } }
          : s.id === 'tests'
            ? { ...s, pos: pos(21), uses: { workflow: 'lint-loop' } }
            : { ...s, pos: pos((s.pos?.Line ?? 0) + 1) },
      )
      .concat(step({ id: 'lint', kind: 'shell', shell: { command: 'make lint' } }, 40)),
  }
  const ch = stepChanges('ship', all, { ship: next, 'lint-loop': lintLoop }, ['test'])

  it('marks added and changed steps, not ones that only moved', () => {
    expect(ch.steps.get(stepKey('ship', 'work'))).toBe('changed')
    expect(ch.steps.get(stepKey('ship', 'tests'))).toBe('changed')
    expect(ch.steps.get(stepKey('ship', 'lint'))).toBe('added')
    expect(ch.steps.has(stepKey('ship', 'push'))).toBe(false)
    expect(ch.steps.get(stepKey('lint-loop', 'lint'))).toBe('added')
  })
  it('lists removed steps and deleted children', () => {
    expect(ch.removed).toEqual(['approve'])
    expect(ch.deleted).toEqual(['test'])
    expect(ch.workflows.get('lint-loop')).toBe('added')
    expect(ch.workflows.get('ship')).toBe('changed')
  })
  it('puts the marks on the graph', () => {
    const g = buildGraph('ship', { ship: next, 'lint-loop': lintLoop }, { changes: ch })
    const n = (id: string) => g.nodes.find((x) => x.id === id)
    expect(n('s:work')?.change).toBe('changed')
    expect(n('s:lint')?.change).toBe('added')
    expect(n('s:push')?.change).toBeUndefined()
    expect(n('s:tests')?.childChange).toBe('added')
  })
})
