// The workflow editor's Agents tab: the agents this workflow's steps run.
import type { WorkflowDef, WorkflowStep } from './api'

/** One step that runs an agent. */
export interface AgentCall {
  step: string
  prompt?: string
}

/** An agent and the steps that run it. */
export interface StepAgent {
  agent: string
  calls: AgentCall[]
}

/** The agents def's steps run, branch cases included, in the order the steps first reach them. */
export function workflowAgents(def: WorkflowDef | undefined): StepAgent[] {
  const out = new Map<string, StepAgent>()
  const add = (s: WorkflowStep | undefined, step: string) => {
    if (s?.kind !== 'agent' || !s.agent?.agent) return
    const a = out.get(s.agent.agent) ?? { agent: s.agent.agent, calls: [] }
    a.calls.push({ step, prompt: s.agent.prompt_file })
    out.set(a.agent, a)
  }
  for (const s of def?.steps ?? []) {
    add(s, s.id)
    if (s.kind === 'branch') (s.branch ?? []).forEach((c, i) => add(c.step, c.name || c.step?.id || `${s.id}.case${i + 1}`))
  }
  return [...out.values()]
}
