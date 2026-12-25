// What the agent editor saves, its Tools section's switches, and the help
// text of its External MCPs switch. An external MCP is an MCP server
// Minimill doesn't provide.
import type { AgentEdit, AgentToolGroup, AgentToolPart } from './api'

/** The agent editor's fields, as the form holds them. */
export interface AgentForm {
  origin: 'project' | 'shared'
  description: string
  runtime: string
  model: string
  maxRunning: number | ''
  disableExternalMCPs: boolean
  /** The tools that are off: ids such as linear, notion.write, minimill.ask_human. */
  disableTools: string[]
  instructions: string
}

/** The edit to save. */
export function agentEdit(f: AgentForm, hash?: string): AgentEdit {
  return {
    origin: f.origin,
    description: f.description.trim() || undefined,
    runtime: f.runtime || undefined,
    model: f.model.trim() || undefined,
    max_running: f.maxRunning === '' ? undefined : Number(f.maxRunning),
    disable_tools: f.disableTools.length ? [...f.disableTools] : undefined,
    disable_external_mcps: f.disableExternalMCPs || undefined,
    instructions: f.instructions,
    hash,
  }
}

/** A whole number above 0 as typed, '' for an empty field, undefined for anything else. */
export function wholeNumber(text: string): number | '' | undefined {
  if (text === '') return ''
  return /^[1-9]\d{0,5}$/.test(text) ? Number(text) : undefined
}

/** The most agents that may run at once under every limit that applies; undefined when none is known. */
export function lowestLimit(limits: { max: number }[] | undefined): number | undefined {
  return limits?.length ? Math.min(...limits.map((l) => l.max)) : undefined
}

// Where a runtime still loads servers that Minimill can't turn off.
const notBlocked: Record<string, string> = {
  grok: '~/.grok/config.toml',
  cursor: '~/.grok/config.toml',
  codex: '~/.codex/config.toml',
}

/** The switch's help text, with what the agent's runtime still loads. */
export function externalMCPsHelp(runtime: string): string {
  const help = "Lets this agent use the MCP servers set up in its runtime, such as Claude Code. Minimill's own tools are not affected."
  const file = notBlocked[runtime]
  return file ? `${help} ${runtime} still loads the servers in ${file}.` : help
}

/** The id of the chief of staff's agent: its Minimill tools are its own, not the agent file's. */
export const chiefAgent = 'chief-of-staff'

/** The groups the Tools section shows: the chief of staff has no Minimill row. */
export function toolGroups(groups: AgentToolGroup[], agent: string): AgentToolGroup[] {
  return agent === chiefAgent ? groups.filter((g) => g.id !== 'minimill') : groups
}

/** Whether a group's row is on: nothing in disabled turns off all of it. */
export function groupOn(disabled: string[], g: AgentToolGroup): boolean {
  return !disabled.includes(g.id)
}

/** Whether a part is on. A part of a row that's off is off. */
export function partOn(disabled: string[], g: AgentToolGroup, p: AgentToolPart): boolean {
  return groupOn(disabled, g) && !disabled.includes(`${g.id}.${p.id}`)
}

/** What a group's row says when closed: Off, or how many of its parts are on when not all are. */
export function groupSummary(disabled: string[], g: AgentToolGroup): string {
  if (!groupOn(disabled, g)) return 'Off'
  const parts = g.parts ?? []
  const on = parts.filter((p) => partOn(disabled, g, p)).length
  return on < parts.length ? `${on} of ${parts.length} on` : ''
}

/**
 * The list after turning an entry on or off. Entries for connectors this
 * project doesn't have stay: an agent shared between projects keeps
 * their choices.
 */
export function setOff(disabled: string[], id: string, off: boolean): string[] {
  const rest = disabled.filter((d) => d !== id)
  return off ? [...rest, id] : rest
}

/** What the Tools section's info icon says: it limits tools, not what an agent can reach. */
export const toolsHelp =
  'This limits the tools Minimill offers the agent, not what it can reach: an agent may still reach a service through an external MCP or the shell. New tools follow their row.'

/** Tells, before saving, who a change to the agent affects. It follows where the agent is saved. */
export function affectsNote(origin: 'project' | 'shared', projectName: string): string {
  return origin === 'shared'
    ? 'Saved for every project: your changes to this page affect every project that uses this agent.'
    : `Saved in this project (${projectName}): your changes to this page affect only this project.`
}
